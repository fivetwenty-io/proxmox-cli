package lab

import (
	"fmt"
	"io"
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
// Lab files whose content is unknown (set.Unparsed) cannot be counted here,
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
// lab file of unknown content means for an NFS export membership check.
const nfsMembershipConsequence = "the NFS export membership check cannot tell whether that lab shares this export"

// nfsDetachUnparsedOwnerError is the refusal `lab nfs detach` returns for an
// export owner while any lab file could not be parsed. Such a file might set
// storage.nfs_export to the owner, so detaching could strand a lab whose
// config pmx cannot read. The error names every such file.
func nfsDetachUnparsedOwnerError(name, owner string, unparsed []config.UnparsedLabFile) error {
	return fmt.Errorf(
		"lab %q: cannot detach: it owns the NFS export %s/labs/%s, and pmx cannot tell whether "+
			"another lab still uses that export because these lab files could not be parsed: %s; fix or "+
			"remove each file (`pmx lab config show <name>` prints its error), then detach again",
		name, nfsServerRootDataset, owner, unparsedEntryList(unparsed))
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
	nfsACLKeptOnAttach = "kept every existing entry in the rw ACL of %s"
	nfsACLKeptOnDetach = "left the rw ACL of %s as it was, instead of removing this lab's subnet,"
)

// noteNfsACLKept tells the operator on stderr, in one line, that the owner's
// rw ACL kept its existing entries, and why. The reasons are the lab files
// that could not be parsed (unparsed) and the misconfigured members whose
// subnet could not be resolved (skipped, from memberCIDRs). lead is
// nfsACLKeptOnAttach or nfsACLKeptOnDetach. It prints nothing when there is
// no reason.
func noteNfsACLKept(w io.Writer, owner, lead string, unparsed []config.UnparsedLabFile, skipped []string) {
	if len(unparsed) == 0 && len(skipped) == 0 {
		return
	}
	reasons := make([]string, 0, len(skipped)+1)
	if len(unparsed) > 0 {
		reasons = append(reasons, "these lab files could not be parsed and might belong to a lab that uses "+
			"this export: "+unparsedEntryList(unparsed))
	}
	reasons = append(reasons, skipped...)
	datasets := nfsServerDetachExportDataset(owner, "images") + " and " + nfsServerDetachExportDataset(owner, "backup")
	_, _ = fmt.Fprintf(w,
		"note: "+lead+" because %s; run `pmx lab config show <name>` to see each error\n",
		datasets, strings.Join(reasons, "; and "))
}
