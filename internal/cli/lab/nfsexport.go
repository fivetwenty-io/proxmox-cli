package lab

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// This file resolves the NFS export-ownership alias feature: a lab's
// storage.nfs_export field may name ANOTHER lab whose ZFS export tree
// (tank/nfs/labs/<owner>/{images,backup}) this lab mounts instead of owning
// its own, so two (or more) clusters can mimic a client environment where
// one export is shared to every member. nfs.go's attach/detach/status verbs
// call resolveNfsExportOwner to find the owner and the full member set
// before touching any server-side state.

// nfsExportOwner is the resolved NFS export ownership for one lab: the
// export-owner lab (itself, when it sets no alias or aliases its own name),
// and every lab across the loaded config — including the owner — whose
// effective export resolves to that same owner, sorted by name for
// deterministic ACL ordering (nfsExportOwner.memberCIDRs).
type nfsExportOwner struct {
	owner   *config.Lab
	members []*config.Lab

	// misconfigured names every lab that is in error in the resolved lab
	// set (a lab that fails validation, or a duplicated name). It is nil when
	// the ownership was resolved from a plain map, which holds valid labs
	// only.
	misconfigured map[string]*config.LabConfigError

	// unreadableOwner is the owner's lab entry when it could not be parsed
	// and the ownership was resolved for nfs detach or nfs status of a
	// member (resolveNfsExportOwnerForMember). owner is then a stand-in that
	// carries only the name storage.nfs_export gives, and it is never asked
	// for a subnet. It is nil otherwise.
	unreadableOwner *config.UnparsedLabFile
}

// requireHealthyOwner refuses a verb that creates, sizes, or shares the
// export from the owner's config (nfs attach, and scale's NFS step) when the
// owner is misconfigured. Detach and status stay allowed, because they never
// act on the owner's config.
func (eo *nfsExportOwner) requireHealthyOwner(lab *config.Lab) error {
	labErr, bad := eo.misconfigured[eo.owner.Name]
	if !bad {
		return nil
	}
	return fmt.Errorf(
		"lab %q: its NFS export owner %q is misconfigured, so pmx will not create, size, or share "+
			"%s/labs/%s from that config; fix the owner first. Its error is:\n%w",
		lab.Name, eo.owner.Name, nfsServerRootDataset, eo.owner.Name, labErr)
}

// memberCIDRs resolves each member to its own mgmt /24 (labMgmtCIDR), sorted
// lexicographically. Sorting makes the resulting nfsLabRwSharenfs value
// deterministic, so two labs attaching in either order converge on the same
// rw= list instead of churning the live sharenfs property. A misconfigured
// member whose subnet cannot be resolved is skipped rather than failing the
// verb. Each skipped member is described in skipped, with
// the reason, so the caller can keep the live ACL and say why. A valid
// member whose subnet cannot be resolved is still a hard error.
func (eo *nfsExportOwner) memberCIDRs(members []*config.Lab) (cidrs, skipped []string, err error) {
	cidrs = make([]string, 0, len(members))
	for _, m := range members {
		if eo.unreadableOwner != nil && m == eo.owner {
			// The stand-in owner has no network to read. The caller keeps the
			// live ACL whenever an entry is unreadable, so leaving it out
			// drops nothing.
			continue
		}
		c, cerr := labMgmtCIDR(m.Network)
		if cerr != nil {
			if _, bad := eo.misconfigured[m.Name]; bad {
				skipped = append(skipped, fmt.Sprintf("misconfigured member lab %q has no usable mgmt subnet (%v)", m.Name, cerr))
				continue
			}
			return nil, nil, fmt.Errorf("resolve lab %q's mgmt /24 for NFS export ACLs: %w", m.Name, cerr)
		}
		cidrs = append(cidrs, c)
	}
	sort.Strings(cidrs)
	return cidrs, skipped, nil
}

// resolveNfsExportOwner resolves lab's NFS export ownership against labs
// (every configured lab that parsed — every OTHER lab must be visible too,
// since a sibling lab may alias the same owner; the lab verbs reach this
// through resolveNfsExportOwnerInSet). Three rules
// are enforced here, matching LabStorage.NFSExport's contract:
//
//  1. lab.Storage.NFSExport naming lab's own name (or being empty) is a
//     no-op: lab owns its own export tree, exactly as before this feature
//     existed.
//  2. lab.Storage.NFSExport naming a lab absent from labs is a hard error —
//     there is no dataset to alias.
//  3. The resolved owner must not itself set storage.nfs_export to a THIRD
//     lab (a chained alias): the owner must be the "root" of its own
//     export tree, so every member's server-side ensure phase converges on
//     one single dataset path.
//
// members always includes the owner itself (an owner is trivially a member
// of its own export), sorted by name so memberCIDRs' resulting rw=
// list is byte-identical regardless of which member's attach/detach
// triggered the recompute or map-iteration order.
func resolveNfsExportOwner(labs map[string]*config.Lab, lab *config.Lab) (*nfsExportOwner, error) {
	return resolveNfsExportOwnerWith(labs, nil, lab)
}

// resolveNfsExportOwnerInSet resolves lab's NFS export ownership against
// every lab in set that parsed, valid or not, so that a member whose config
// fails validation still counts as depending on its owner's export. Shadowed
// definitions of a duplicated name count as members too. A storage.nfs_export
// that names a misconfigured lab which did not parse reports that lab's
// detailed error, since pmx cannot tell whether it owns an export at all.
// Lab entries whose content is unknown (set.Unparsed) cannot be counted here,
// so callers note or refuse them.
func resolveNfsExportOwnerInSet(set *config.LabSet, lab *config.Lab) (*nfsExportOwner, error) {
	labs := set.Parsed()
	if lab != nil {
		ownerName := config.EffectiveNFSExport(lab)
		if _, parsed := labs[ownerName]; !parsed && ownerName != lab.Name {
			if labErr, bad := set.Errors[ownerName]; bad {
				return nil, fmt.Errorf(
					"lab %q: storage.nfs_export names lab %q, which is misconfigured:\n%w",
					lab.Name, ownerName, labErr)
			}
		}
	}
	eo, err := resolveNfsExportOwnerWith(labs, set.Shadowed, lab)
	if err != nil {
		return nil, err
	}
	eo.misconfigured = set.Errors
	return eo, nil
}

// resolveNfsExportOwnerForMember resolves lab's NFS export ownership for the
// verbs that never act on the owner's config, nfs detach and nfs status. It
// matches resolveNfsExportOwnerInSet, except when storage.nfs_export names a
// lab whose entry could not be parsed at all. The owner is then built from
// the name in storage.nfs_export alone, the members are the labs that parsed
// and alias that name, and unreadableOwner records the entry so the caller
// can say so. nfs attach and scale keep resolveNfsExportOwnerInSet, which
// refuses such an owner, since they create, size, and share the export from
// its config.
func resolveNfsExportOwnerForMember(set *config.LabSet, lab *config.Lab) (*nfsExportOwner, error) {
	if lab == nil {
		return nil, fmt.Errorf("resolve NFS export owner: lab is nil")
	}
	ownerName := config.EffectiveNFSExport(lab)
	labs := set.Parsed()
	if _, parsed := labs[ownerName]; parsed || ownerName == lab.Name {
		return resolveNfsExportOwnerInSet(set, lab)
	}
	idx := slices.IndexFunc(set.Unparsed, func(u config.UnparsedLabFile) bool { return u.Name == ownerName })
	if idx < 0 {
		return resolveNfsExportOwnerInSet(set, lab)
	}
	unreadable := set.Unparsed[idx]

	labs[ownerName] = &config.Lab{Name: ownerName}
	eo, err := resolveNfsExportOwnerWith(labs, set.Shadowed, lab)
	if err != nil {
		return nil, err
	}
	eo.misconfigured = set.Errors
	eo.unreadableOwner = &unreadable
	return eo, nil
}

// noteNfsOwnerUnreadable tells the operator on stderr that eo's owner could
// not be parsed, so the owner and member rows nfs status prints come from
// storage.nfs_export and the labs pmx could read. It prints nothing when the
// owner was read.
func noteNfsOwnerUnreadable(w io.Writer, eo *nfsExportOwner) {
	if eo.unreadableOwner == nil {
		return
	}
	_, _ = fmt.Fprintf(w,
		"note: this lab's NFS export owner %q could not be parsed (%s), so the owner comes from "+
			"storage.nfs_export and the members are only the labs pmx could read; run "+
			"`pmx lab config show %s` to see the error\n",
		eo.owner.Name, eo.unreadableOwner.Describe(), eo.unreadableOwner.Name)
}

// resolveNfsExportOwnerWith is resolveNfsExportOwner with extra member
// candidates that labs cannot key, because they share a name with an entry
// already in it (the later definitions of a duplicated lab name).
func resolveNfsExportOwnerWith(
	labs map[string]*config.Lab, extra []*config.Lab, lab *config.Lab,
) (*nfsExportOwner, error) {
	if lab == nil {
		return nil, fmt.Errorf("resolve NFS export owner: lab is nil")
	}

	ownerName := config.EffectiveNFSExport(lab)

	owner := lab
	if ownerName != lab.Name {
		o, ok := labs[ownerName]
		if !ok {
			return nil, fmt.Errorf(
				"lab %q: storage.nfs_export %q names a lab that does not exist in the loaded config; "+
					"available: %s", lab.Name, ownerName, availableLabNames(labs))
		}
		owner = o
	}

	if ownerAlias := config.EffectiveNFSExport(owner); ownerAlias != owner.Name {
		return nil, fmt.Errorf(
			"lab %q: storage.nfs_export owner %q is itself aliased to %q's export; chained nfs_export "+
				"aliases are not supported; point storage.nfs_export directly at %q's ultimate owner instead",
			lab.Name, owner.Name, ownerAlias, ownerAlias)
	}

	var members []*config.Lab
	for _, candidate := range labs {
		if config.EffectiveNFSExport(candidate) == owner.Name {
			members = append(members, candidate)
		}
	}
	for _, candidate := range extra {
		if config.EffectiveNFSExport(candidate) == owner.Name {
			members = append(members, candidate)
		}
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].Name < members[j].Name })

	return &nfsExportOwner{owner: owner, members: members}, nil
}

// nfsExportMemberNames returns members' names in order (members is already
// sorted by resolveNfsExportOwner, so this needs no sorting of its own) —
// used to render `nfs status`'s member list and detach's owner-refusal
// error.
func nfsExportMemberNames(members []*config.Lab) []string {
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.Name
	}
	return names
}

// nfsExportMembersExcluding returns members with every entry named name
// removed, preserving every other entry's relative order. Only a shadowed
// definition of a duplicated name can repeat a name, and a duplicated name
// is misconfigured, so it is never the lab being detached.
func nfsExportMembersExcluding(members []*config.Lab, name string) []*config.Lab {
	out := make([]*config.Lab, 0, len(members))
	for _, m := range members {
		if m.Name != name {
			out = append(out, m)
		}
	}
	return out
}

// nfsMembershipConsequence is what noteUnparsedLabFiles tells the operator a
// lab entry of unknown content means for an NFS export membership check.
const nfsMembershipConsequence = "the NFS export membership check cannot tell whether that lab shares this export"

// warnNfsOwnerDetachUnparsed warns on stderr that lab name, which owns the
// NFS export of the same name, is detaching while some lab entries could not
// be parsed. An owner detach changes nothing on the server, so it proceeds,
// but one of those entries might be a member of the export, so the export's
// datasets must stay until each entry is fixed. The warning names every such
// entry.
func warnNfsOwnerDetachUnparsed(w io.Writer, name string, unparsed []config.UnparsedLabFile) {
	if len(unparsed) == 0 {
		return
	}
	export := fmt.Sprintf("%s/labs/%s", nfsServerRootDataset, name)
	_, _ = fmt.Fprintf(w,
		"warning: lab %q owns the NFS export %s, and these lab entries could not be parsed, so pmx "+
			"cannot tell whether one of them still uses that export: %s; detach removes only this lab's "+
			"storage entries, so do not destroy %s until each entry is fixed (`pmx lab config show <name>` "+
			"prints its error)\n",
		name, export, unparsedEntryList(unparsed), export)
}

// unparsedEntryList renders each unparsable lab entry, comma-separated, the
// way unparsedEntry describes it.
func unparsedEntryList(unparsed []config.UnparsedLabFile) string {
	entries := make([]string, len(unparsed))
	for i, u := range unparsed {
		entries[i] = unparsedEntry(u)
	}
	return strings.Join(entries, ", ")
}

// unparsedEntry describes one unparsable lab entry where the operator finds
// it (config.UnparsedLabFile.Describe), followed by the name `pmx lab config
// show` takes for it. An inline entry is filed under its key, so the name is
// left off when it repeats the key.
func unparsedEntry(u config.UnparsedLabFile) string {
	if u.Inline && u.Name == u.Key {
		return u.Describe()
	}
	return fmt.Sprintf("%s (lab %q)", u.Describe(), u.Name)
}

// nfsACLKeptOnAttach and nfsACLKeptOnDetach are the lead clauses of the
// note noteNfsACLKept prints. Each %s is the owner's images and backup
// dataset pair.
const (
	nfsACLKeptOnAttach = "pmx keeps every existing entry in the rw ACL of %s when it writes it,"
	nfsACLKeptOnDetach = "pmx leaves the rw ACL of %s as it is, rather than removing this lab's subnet from it,"
)

// noteNfsACLKept tells the operator on stderr, in one line, that pmx keeps
// the owner's rw ACL entries, and why. The wording holds whether or not the
// write then happens (a dry run, or a declined prompt). The reasons are the
// lab entries that could not be parsed (unparsed) and the misconfigured
// members whose subnet could not be resolved (skipped, from memberCIDRs). lead is
// nfsACLKeptOnAttach or nfsACLKeptOnDetach. It prints nothing when there is
// no reason.
func noteNfsACLKept(w io.Writer, owner, lead string, unparsed []config.UnparsedLabFile, skipped []string) {
	if len(unparsed) == 0 && len(skipped) == 0 {
		return
	}
	reasons := make([]string, 0, len(skipped)+1)
	if len(unparsed) > 0 {
		reasons = append(reasons, "these lab entries could not be parsed and might belong to a lab that uses "+
			"this export: "+unparsedEntryList(unparsed))
	}
	reasons = append(reasons, skipped...)
	datasets := nfsServerDetachExportDataset(owner, "images") + " and " + nfsServerDetachExportDataset(owner, "backup")
	_, _ = fmt.Fprintf(w,
		"note: "+lead+" because %s; run `pmx lab config show <name>` to see each error\n",
		datasets, strings.Join(reasons, "; and "))
}
