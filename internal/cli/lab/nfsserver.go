package lab

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/exec"
)

// This file implements the SERVER-side half of `pmx lab nfs attach`: the ZFS
// dataset/export objects on the outer PVE node hosting tank/nfs (sm-0 today)
// that nfs.go's existing pvesm-add loop has always assumed already exist.
// Historically those objects were provisioned by hand-running
// scripts/60-nfs-service (lab repo), whose fixed 10-member NFS_LAB_MEMBERS
// array deliberately excludes az2-style/new-topology labs (RULE D-CLI: live
// provisioning goes through pmx; when a live step has no pmx coverage,
// extend pmx-cli, not the hand-run script). Every convention here mirrors
// that script's build_lab_rw_sharenfs/build_shared_iso_sharenfs/ensure_zfs_prop
// shapes exactly, verified live against sm-0, so a lab attached through pmx
// converges to identical dataset/export state as one built by the script.
//
// `nfs detach` deliberately does NOT undo any of this: removing a ZFS
// dataset or export is a data-loss operation this package never performs
// implicitly (see newNfsDetachCmd's Long text).

// nfsServerRootDataset is the ZFS dataset path backing nfsExportRoot's NFS
// export paths, derived from it (never hand-duplicated) so the two
// constants can never drift apart: nfsExportRoot is "/tank/nfs" (a
// filesystem/export path, leading slash), nfsServerRootDataset is
// "tank/nfs" (a ZFS dataset name, no leading slash — ZFS dataset names are
// pool/dataset paths, not filesystem paths).
var nfsServerRootDataset = strings.TrimPrefix(nfsExportRoot, "/")

// nfsServerLabRwSharenfsOpts are the fixed sharenfs options
// scripts/60-nfs-service's build_lab_rw_sharenfs applies to every lab's
// images/backup export, after the "rw=@<mgmt-/24>" ACL clause: no_root_squash
// (guest root needs real root on its own disk images/backups),
// no_subtree_check (the export root IS the dataset root, so subtree
// checking has nothing to protect and only adds latency/spurious denials),
// sec=sys (AUTH_SYS, this platform's only supported NFS auth mode).
const nfsServerLabRwSharenfsOpts = "no_root_squash,no_subtree_check,sec=sys"

// nfsLabRwSharenfs renders the rw sharenfs value for an export tree's
// images/backup datasets: "rw=@<cidr1>:@<cidr2>:...,no_root_squash,
// no_subtree_check,sec=sys", one "@cidr" token per entry of mgmtCIDRs (which
// callers must have already sorted — nfsExportOwner.memberCIDRs does — so the
// rendered value is deterministic regardless of map-iteration order). A
// single-entry mgmtCIDRs (today's non-alias shape: a lab is the sole member
// of its own export) renders byte-identical to this function's pre-alias
// form, matching scripts/60-nfs-service's build_lab_rw_sharenfs output for
// the same subnet.
func nfsLabRwSharenfs(mgmtCIDRs []string) string {
	tokens := make([]string, len(mgmtCIDRs))
	for i, c := range mgmtCIDRs {
		tokens[i] = "@" + c
	}
	return fmt.Sprintf("rw=%s,%s", strings.Join(tokens, ":"), nfsServerLabRwSharenfsOpts)
}

// nfsServerEnsurePlan is the resolved, host-independent description of the
// server-side phase runNfsAttach performs before its existing pvesm-add
// loop: every dataset path, the desired sharenfs values, and the resolved
// quota, all computed once per invocation so every step (both the --dry-run
// preview and the real ensure phase) reads off identical values.
type nfsServerEnsurePlan struct {
	labName          string   // the ATTACHING lab's own name — used only for the firewall/shared-iso steps, which stay per-attaching-lab regardless of export aliasing
	ownerName        string   // the export-OWNER lab's name (== labName when this lab owns its own export, today's shape)
	labDataset       string   // tank/nfs/labs/<ownerName> — the quota parent
	imagesDataset    string   // tank/nfs/labs/<ownerName>/images
	backupDataset    string   // tank/nfs/labs/<ownerName>/backup
	sharedIsoDataset string   // tank/nfs/shared/iso
	mgmtCIDR         string   // the ATTACHING lab's own mgmt /24, e.g. "10.254.0.0/24" — used for the firewall/shared-iso steps only
	rwMemberCIDRs    []string // sorted union of every export member's mgmt /24 (nfsExportOwner.memberCIDRs) — the rw sharenfs ACL's actual content
	quotaGB          int      // EffectiveNFSQuotaGB(owner lab)

	// keepLiveRwBecause holds each reason the live rw ACL entries must be
	// kept: some lab entry could not be parsed, or a misconfigured member's
	// subnet could not be resolved. Either lab might be a member of this
	// export, so its subnet might be in the live rw ACL, and the computed
	// member set cannot see it. While it is non-empty, the ensure phase
	// writes the union of the live rw= entries and rwMemberCIDRs, never
	// rwMemberCIDRs alone, so no entry is removed, and a refusal names
	// these reasons.
	keepLiveRwBecause []string

	// skippedMembers describes each misconfigured member left out of
	// rwMemberCIDRs because its subnet could not be resolved
	// (nfsExportOwner.memberCIDRs).
	skippedMembers []string
}

// Reasons nfsServerEnsurePlan.keepLiveRwBecause can hold.
const (
	nfsKeepLiveUnparsed   = "a lab entry cannot be parsed"
	nfsKeepLiveUnresolved = "a misconfigured member's subnet cannot be resolved"
)

// keepsLiveRwEntries reports whether the rw ACL rewrite must keep the live
// entries.
func (p nfsServerEnsurePlan) keepsLiveRwEntries() bool {
	return len(p.keepLiveRwBecause) > 0
}

// keepLiveRwReason joins every reason the live rw ACL entries are kept, or
// returns "" when they are not.
func (p nfsServerEnsurePlan) keepLiveRwReason() string {
	return strings.Join(p.keepLiveRwBecause, " and ")
}

// buildNfsServerEnsurePlan resolves lab's server-side ensure plan against
// eo, the already-resolved NFS export ownership (resolveNfsExportOwner):
// every dataset path and the quota are derived from eo.owner (which equals
// lab itself in today's non-alias shape), while the rw ACL is the union of
// every lab in eo.members. Failure modes: an unresolvable mgmt /24 for lab
// itself, or for any member whose CIDR feeds the union ACL (labMgmtCIDR) —
// every other field is a pure string/int derivation from already-validated
// data.
func buildNfsServerEnsurePlan(lab *config.Lab, eo *nfsExportOwner) (nfsServerEnsurePlan, error) {
	mgmtCIDR, err := labMgmtCIDR(lab.Network)
	if err != nil {
		return nfsServerEnsurePlan{}, fmt.Errorf("resolve lab %q's mgmt /24 for NFS export ACLs: %w", lab.Name, err)
	}

	rwMemberCIDRs, skipped, err := eo.memberCIDRs(eo.members)
	if err != nil {
		return nfsServerEnsurePlan{}, err
	}

	owner := eo.owner
	var keepLive []string
	if len(skipped) > 0 {
		// A skipped member's subnet may well be in the live ACL, so the
		// rewrite must keep the live entries.
		keepLive = append(keepLive, nfsKeepLiveUnresolved)
	}
	return nfsServerEnsurePlan{
		labName:           lab.Name,
		ownerName:         owner.Name,
		labDataset:        fmt.Sprintf("%s/labs/%s", nfsServerRootDataset, owner.Name),
		imagesDataset:     fmt.Sprintf("%s/labs/%s/images", nfsServerRootDataset, owner.Name),
		backupDataset:     fmt.Sprintf("%s/labs/%s/backup", nfsServerRootDataset, owner.Name),
		sharedIsoDataset:  fmt.Sprintf("%s/shared/iso", nfsServerRootDataset),
		mgmtCIDR:          mgmtCIDR,
		rwMemberCIDRs:     rwMemberCIDRs,
		quotaGB:           config.EffectiveNFSQuotaGB(owner),
		skippedMembers:    skipped,
		keepLiveRwBecause: keepLive,
	}, nil
}

// nfsServerDryRunSteps renders plan's server-side phase as STEP/STATUS
// preview rows, computable entirely from plan (no ssh, no probing which
// objects already exist) — matching the existing pvesm-add preview's own
// "would run" contract (nfsAddCommand under --dry-run). The shared-iso step
// is the one exception whose eventual literal command cannot be known ahead
// of time (it depends on the export's live ro= list, only readable over
// ssh); its row states the ensured OUTCOME instead of a literal command.
func nfsServerDryRunSteps(plan nfsServerEnsurePlan) [][]string {
	rw := nfsLabRwSharenfs(plan.rwMemberCIDRs)
	shareRow := func(dataset string) []string {
		if plan.keepsLiveRwEntries() {
			// The written value depends on the live rw= list, which only an
			// ssh read can see, so the row states the ensured outcome.
			return []string{
				fmt.Sprintf("ensure %s's sharenfs rw= list includes %s, keeping every existing entry",
					dataset, nfsRwTokens(plan.rwMemberCIDRs)),
				"would run (if missing)",
			}
		}
		return []string{fmt.Sprintf("zfs set sharenfs=%s %s", rw, dataset), "would run (if different)"}
	}
	return [][]string{
		{fmt.Sprintf("zfs create -p -o recordsize=128K %s", plan.imagesDataset), "would run (if missing)"},
		{fmt.Sprintf("zfs create -p -o recordsize=1M %s", plan.backupDataset), "would run (if missing)"},
		{fmt.Sprintf("zfs set quota=%dG %s", plan.quotaGB, plan.labDataset), "would run (if different)"},
		shareRow(plan.imagesDataset),
		shareRow(plan.backupDataset),
		{fmt.Sprintf("ensure %s's sharenfs ro= list includes @%s", plan.sharedIsoDataset, plan.mgmtCIDR), "would run (if missing)"},
	}
}

// nfsRwTokens renders cidrs as the "@a:@b" token list an rw= clause holds.
func nfsRwTokens(cidrs []string) string {
	tokens := make([]string, len(cidrs))
	for i, c := range cidrs {
		tokens[i] = "@" + c
	}
	return strings.Join(tokens, ":")
}

// nfsLabRwSharenfsRE matches an images/backup dataset's rw sharenfs value,
// "rw=<colon-separated list>[,<options>]". Only the list is read, since the
// options are always rewritten to nfsServerLabRwSharenfsOpts.
var nfsLabRwSharenfsRE = regexp.MustCompile(`^rw=([^,]*)(,.*)?$`)

// nfsLabRwSharenfsKeepingLive returns the rw sharenfs value holding every
// entry of live's rw= list plus "@cidr" for each of cidrs, sorted and with
// duplicates dropped, so writing it never removes an entry. A live value of
// "", "off", or "-" holds no entries, so the result is cidrs alone. Any other
// value that is not an rw= list is an error, because pmx cannot tell which
// subnets it grants and must not guess.
func nfsLabRwSharenfsKeepingLive(live string, cidrs []string) (string, error) {
	seen := make(map[string]bool)
	var tokens []string
	add := func(token string) {
		if token != "" && !seen[token] {
			seen[token] = true
			tokens = append(tokens, token)
		}
	}
	switch live {
	case "", "off", "-":
	default:
		// Only the exact shape this phase writes is understood. Any other
		// tail, such as a second ro= clause or different options, would be
		// dropped by the rewrite, so it refuses instead.
		m := nfsLabRwSharenfsRE.FindStringSubmatch(live)
		if m == nil || m[2] != ","+nfsServerLabRwSharenfsOpts || strings.Contains(m[1], "=") {
			return "", fmt.Errorf("live sharenfs value %q is not exactly the \"rw=@subnet[:@subnet...],%s\" "+
				"shape pmx writes", live, nfsServerLabRwSharenfsOpts)
		}
		for t := range strings.SplitSeq(m[1], ":") {
			add(t)
		}
	}
	for _, c := range cidrs {
		add("@" + c)
	}
	sort.Strings(tokens)
	return fmt.Sprintf("rw=%s,%s", strings.Join(tokens, ":"), nfsServerLabRwSharenfsOpts), nil
}

// nfsEnsureLabRwSharenfs ensures dataset's rw sharenfs ACL. With an empty
// keepLiveBecause it writes exactly cidrs, through nfsZfsEnsureProp.
// Otherwise it first reads the live value and writes its union with cidrs
// (nfsLabRwSharenfsKeepingLive). keepLiveBecause says why the live entries
// must stay, and a live value that cannot be read or understood refuses the
// rewrite with that reason rather than risk dropping an entry. It returns
// whether a write happened and the value the dataset now holds.
func nfsEnsureLabRwSharenfs(
	deps *cli.Deps, host, dataset string, cidrs []string, keepLiveBecause string,
) (changed bool, value string, err error) {
	if keepLiveBecause == "" {
		want := nfsLabRwSharenfs(cidrs)
		changed, err = nfsZfsEnsureProp(deps, host, dataset, "sharenfs", want)
		return changed, want, err
	}

	current, gerr := nfsZfsGetProp(deps, host, dataset, "sharenfs")
	if gerr != nil {
		return false, "", fmt.Errorf(
			"refusing to rewrite the rw ACL, because pmx must keep its live entries while %s, "+
				"and it could not read them: %w", keepLiveBecause, gerr)
	}
	want, uerr := nfsLabRwSharenfsKeepingLive(current, cidrs)
	if uerr != nil {
		return false, "", fmt.Errorf(
			"refusing to rewrite the rw ACL, because pmx must keep its live entries while %s, "+
				"and it cannot read them: %w; fix that lab's config, or set the ACL by hand", keepLiveBecause, uerr)
	}
	if current == want {
		return false, want, nil
	}
	if serr := nfsZfsSetProp(deps, host, dataset, "sharenfs", want); serr != nil {
		return false, "", serr
	}
	return true, want, nil
}

// --- generic ssh-borne zfs primitives --------------------------------------
//
// Every helper below shells out via deps.Runner using createDatasetSSHFlags/
// createDatasetSSHArgs (create.go) — the identical ssh connection/argv
// convention buildCreatePlan's own dataset-ensure step uses, so both call
// sites resolve the exact same user/port/identity against the exact same
// resolved node host. Unlike create.go's dataset helpers, every error path
// here is wrapped with exec.NewCapturedError: this file's ssh calls always
// capture stdout/stderr into in-memory buffers (never pass them through to
// the real terminal), so the top-level error handler (internal/cli.Execute)
// must be told explicitly to print the wrapped diagnostic rather than assume
// (as it does for a pass-through *exec.ExitError) that the child already
// displayed it — the same contract guestssh.go's runGuestSSH follows.

// nfsZfsDatasetEnsureExists probes whether dataset exists on host via
// createZfsDatasetExists (create.go's own three-outcome exit-code contract:
// exit 0 exists, ssh transport failure aborts loudly, any other nonzero
// exit means the remote host was reached and zfs itself reported absence),
// creating it with "-o recordsize=<recordsize>" when absent. Returns
// whether a create actually ran, so callers can render an accurate
// "created"/"already exists" status row.
func nfsZfsDatasetEnsureExists(deps *cli.Deps, host, dataset, recordsize string) (created bool, err error) {
	exists, perr := createZfsDatasetExists(deps, host, dataset)
	if perr != nil {
		return false, exec.NewCapturedError(perr)
	}
	if exists {
		return false, nil
	}

	f := createDatasetSSHFlags(deps)
	args := []string{"zfs", "create", "-p"}
	if recordsize != "" {
		args = append(args, "-o", fmt.Sprintf("recordsize=%s", recordsize))
	}
	args = append(args, dataset)
	argv := createDatasetSSHArgs(f, host, args)

	var stdout, stderr bytes.Buffer
	if cerr := deps.Runner.Run("ssh", argv, nil, nil, &stdout, &stderr); cerr != nil {
		wrapped := fmt.Errorf(
			"create zfs dataset %q via ssh %s@%s (exit %d): %w (stderr: %s)",
			dataset, f.User, host, exec.ExitCodeOf(cerr), cerr, strings.TrimSpace(stderr.String()))
		return false, exec.NewCapturedError(wrapped)
	}
	return true, nil
}

// nfsZfsGetProp runs "zfs get -H -o value <prop> <dataset>" over ssh via
// deps.Runner and returns the trimmed value. Called only against a dataset
// this phase has already confirmed exists (or just created), so unlike a
// dataset-existence probe, ANY nonzero exit here — ssh transport failure or
// the remote "zfs get" itself failing — is treated as an error: there is no
// valid "absent" reading for a property read to fall back to.
func nfsZfsGetProp(deps *cli.Deps, host, dataset, prop string) (string, error) {
	f := createDatasetSSHFlags(deps)
	argv := createDatasetSSHArgs(f, host, []string{"zfs", "get", "-H", "-o", "value", prop, dataset})

	var stdout, stderr bytes.Buffer
	if err := deps.Runner.Run("ssh", argv, nil, nil, &stdout, &stderr); err != nil {
		wrapped := fmt.Errorf(
			"read zfs property %q of %q via ssh %s@%s (exit %d): %w (stderr: %s)",
			prop, dataset, f.User, host, exec.ExitCodeOf(err), err, strings.TrimSpace(stderr.String()))
		return "", exec.NewCapturedError(wrapped)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// nfsZfsSetProp runs "zfs set <prop>=<value> <dataset>" over ssh via
// deps.Runner.
func nfsZfsSetProp(deps *cli.Deps, host, dataset, prop, value string) error {
	f := createDatasetSSHFlags(deps)
	argv := createDatasetSSHArgs(f, host, []string{"zfs", "set", fmt.Sprintf("%s=%s", prop, value), dataset})

	var stdout, stderr bytes.Buffer
	if err := deps.Runner.Run("ssh", argv, nil, nil, &stdout, &stderr); err != nil {
		wrapped := fmt.Errorf(
			"set zfs property %s=%s on %q via ssh %s@%s (exit %d): %w (stderr: %s)",
			prop, value, dataset, f.User, host, exec.ExitCodeOf(err), err, strings.TrimSpace(stderr.String()))
		return exec.NewCapturedError(wrapped)
	}
	return nil
}

// nfsZfsEnsureProp reads dataset's current prop value and, only when it
// differs from want, sets it — the same read-then-skip-or-set idempotency
// convention scripts/60-nfs-service's own ensure_zfs_prop uses, which this
// phase supersedes for labs that script's fixed member list never covers.
// Returns whether a mutation actually occurred, so callers can render an
// accurate "set"/"already correct" status row.
func nfsZfsEnsureProp(deps *cli.Deps, host, dataset, prop, want string) (changed bool, err error) {
	current, gerr := nfsZfsGetProp(deps, host, dataset, prop)
	if gerr != nil {
		return false, gerr
	}
	if current == want {
		return false, nil
	}
	if serr := nfsZfsSetProp(deps, host, dataset, prop, want); serr != nil {
		return false, serr
	}
	return true, nil
}

// --- shared/iso ro= subnet-list parsing ------------------------------------

// nfsSharedIsoSharenfsRE matches the shared/iso dataset's sharenfs value
// shape this phase understands: "ro=<colon-separated @subnet list>[,<rest>]",
// where <rest> (typically ",sec=sys" — scripts/60-nfs-service's
// build_shared_iso_sharenfs) is captured but never interpreted, only
// preserved byte-for-byte on append (nfsSharedIsoAppendSubnet): this phase
// must never synthesize a fresh sharenfs value from nothing (see
// nfsSharedIsoContainsSubnet's doc comment) since it cannot know every OTHER
// lab's subnet, only insert this lab's into whatever list already exists.
var nfsSharedIsoSharenfsRE = regexp.MustCompile(`^ro=([^,]*)(,.*)?$`)

// errNFSSharedIsoUnrecognizedShape is returned by nfsSharedIsoContainsSubnet/
// nfsSharedIsoAppendSubnet when current does not match nfsSharedIsoSharenfsRE
// (e.g. sharenfs is "off"/"-", or has been hand-edited into some other
// shape) — the caller must refuse loudly rather than guess, per the shared
// ISO dataset's ensure-step contract (see nfsServerEnsure).
var errNFSSharedIsoUnrecognizedShape = fmt.Errorf(
	"sharenfs value is not a recognized \"ro=@subnet[:@subnet...][,...]\" shape")

// nfsSharedIsoContainsSubnet reports whether current (the shared/iso
// dataset's live sharenfs value) already lists "@mgmtCIDR" in its ro=
// colon-separated subnet list. err is non-nil only when current does not
// match the expected "ro=..." shape at all (errNFSSharedIsoUnrecognizedShape) —
// this phase never falls back to constructing a value from scratch, since
// it has no knowledge of every other lab's subnet already present in a
// hand-or-script-built list.
func nfsSharedIsoContainsSubnet(current, mgmtCIDR string) (bool, error) {
	m := nfsSharedIsoSharenfsRE.FindStringSubmatch(current)
	if m == nil {
		return false, errNFSSharedIsoUnrecognizedShape
	}
	token := "@" + mgmtCIDR
	for t := range strings.SplitSeq(m[1], ":") {
		if t == token {
			return true, nil
		}
	}
	return false, nil
}

// nfsSharedIsoAppendSubnet returns current with "@mgmtCIDR" appended to the
// end of its ro= subnet list, preserving every existing token's order and
// the ",<rest>" suffix (typically ",sec=sys") byte-for-byte. Callers must
// have already confirmed (nfsSharedIsoContainsSubnet) the subnet is not
// already present; this function does not itself de-duplicate.
func nfsSharedIsoAppendSubnet(current, mgmtCIDR string) (string, error) {
	m := nfsSharedIsoSharenfsRE.FindStringSubmatch(current)
	if m == nil {
		return "", errNFSSharedIsoUnrecognizedShape
	}
	list, rest := m[1], m[2]
	token := "@" + mgmtCIDR
	if list == "" {
		list = token
	} else {
		list = list + ":" + token
	}
	return "ro=" + list + rest, nil
}

// --- top-level server-side ensure phase ------------------------------------

// nfsServerEnsure performs plan's full server-side phase against host over
// ssh, in order: create the images/backup datasets if missing (recordsize
// 128K/1M respectively — scripts/60-nfs-service's own per-export
// recordsize), ensure the lab's quota-parent dataset carries the resolved
// `quota` (never `refquota` — see plan.quotaGB's doc comment), ensure both
// images/backup carry the lab-scoped rw sharenfs value (merged with the live
// entries when plan.keepsLiveRwEntries reports so), then ensure the
// cluster-wide shared/iso export's ro= subnet list includes this lab's mgmt
// /24 (never removing or reordering any OTHER lab's entry). Returns one
// STEP/STATUS row per sub-step, in this same order, for the caller to render
// ahead of the existing pvesm-add rows. A non-nil error aborts the whole
// phase immediately (including the pvesm-add loop the caller has not yet
// reached) — this phase performs no dataset/export DELETION on any error
// path, so a partial run is always safe to retry.
func nfsServerEnsure(deps *cli.Deps, host string, plan nfsServerEnsurePlan) ([][]string, error) {
	rows := make([][]string, 0, 6)

	imagesCreated, err := nfsZfsDatasetEnsureExists(deps, host, plan.imagesDataset, "128K")
	if err != nil {
		return nil, fmt.Errorf("ensure zfs dataset %q: %w", plan.imagesDataset, err)
	}
	rows = append(rows, []string{plan.imagesDataset, nfsServerDatasetStatus(imagesCreated)})

	backupCreated, err := nfsZfsDatasetEnsureExists(deps, host, plan.backupDataset, "1M")
	if err != nil {
		return nil, fmt.Errorf("ensure zfs dataset %q: %w", plan.backupDataset, err)
	}
	rows = append(rows, []string{plan.backupDataset, nfsServerDatasetStatus(backupCreated)})

	quotaValue := fmt.Sprintf("%dG", plan.quotaGB)
	quotaChanged, err := nfsZfsEnsureProp(deps, host, plan.labDataset, "quota", quotaValue)
	if err != nil {
		return nil, fmt.Errorf("ensure quota=%s on %q: %w", quotaValue, plan.labDataset, err)
	}
	rows = append(rows, []string{plan.labDataset + " quota", nfsServerPropStatus(quotaChanged, quotaValue)})

	for _, dataset := range []string{plan.imagesDataset, plan.backupDataset} {
		changed, rw, serr := nfsEnsureLabRwSharenfs(deps, host, dataset, plan.rwMemberCIDRs, plan.keepLiveRwReason())
		if serr != nil {
			return nil, fmt.Errorf("ensure sharenfs on %q: %w", dataset, serr)
		}
		rows = append(rows, []string{dataset + " sharenfs", nfsServerPropStatus(changed, rw)})
	}

	isoRow, err := nfsServerEnsureSharedIso(deps, host, plan)
	if err != nil {
		return nil, err
	}
	rows = append(rows, isoRow)

	return rows, nil
}

// nfsServerEnsureSharedIso ensures the cluster-wide shared/iso export's
// sharenfs ro= subnet list includes plan.mgmtCIDR. A sharenfs value that is
// unset, "off"/"-", or does not match the recognized "ro=..." shape is a
// loud, non-mutating failure naming scripts/60-nfs-service (lab repo) as the
// remediation — this phase can only ever ensure MEMBERSHIP in an existing
// list; it has no way to reconstruct every other lab's subnet a fresh value
// would need.
func nfsServerEnsureSharedIso(deps *cli.Deps, host string, plan nfsServerEnsurePlan) ([]string, error) {
	current, err := nfsZfsGetProp(deps, host, plan.sharedIsoDataset, "sharenfs")
	if err != nil {
		return nil, fmt.Errorf("read sharenfs on %q: %w", plan.sharedIsoDataset, err)
	}

	if current == "" || current == "off" || current == "-" {
		return nil, fmt.Errorf(
			"shared ISO export %q has no sharenfs configured (value %q); this pmx step only ensures "+
				"lab-subnet MEMBERSHIP in an already-built ro= list, it never constructs one from scratch "+
				"(it cannot know every other lab's subnet); run scripts/60-nfs-service (lab repo) 'shared' "+
				"group first, then retry `pmx lab nfs attach`",
			plan.sharedIsoDataset, current)
	}

	contains, cerr := nfsSharedIsoContainsSubnet(current, plan.mgmtCIDR)
	if cerr != nil {
		return nil, fmt.Errorf(
			"shared ISO export %q's sharenfs value %q is not a recognized shape (%w); run "+
				"scripts/60-nfs-service (lab repo) 'shared' group to rebuild it, then retry `pmx lab nfs attach`",
			plan.sharedIsoDataset, current, cerr)
	}
	if contains {
		return []string{plan.sharedIsoDataset + " sharenfs", "skip (already includes @" + plan.mgmtCIDR + ")"}, nil
	}

	newValue, aerr := nfsSharedIsoAppendSubnet(current, plan.mgmtCIDR)
	if aerr != nil {
		return nil, fmt.Errorf(
			"shared ISO export %q's sharenfs value %q is not a recognized shape (%w); run "+
				"scripts/60-nfs-service (lab repo) 'shared' group to rebuild it, then retry `pmx lab nfs attach`",
			plan.sharedIsoDataset, current, aerr)
	}
	if serr := nfsZfsSetProp(deps, host, plan.sharedIsoDataset, "sharenfs", newValue); serr != nil {
		return nil, fmt.Errorf("append @%s to sharenfs ro= list on %q: %w", plan.mgmtCIDR, plan.sharedIsoDataset, serr)
	}
	return []string{plan.sharedIsoDataset + " sharenfs", "appended @" + plan.mgmtCIDR}, nil
}

// nfsServerDatasetStatus renders a dataset-ensure sub-step's status cell.
func nfsServerDatasetStatus(created bool) string {
	if created {
		return "created"
	}
	return "skip (already exists)"
}

// nfsServerPropStatus renders a property-ensure sub-step's status cell.
func nfsServerPropStatus(changed bool, value string) string {
	if changed {
		return fmt.Sprintf("set (%s)", value)
	}
	return fmt.Sprintf("skip (already %s)", value)
}

// nfsServerDetachExportDataset renders ownerName's images or backup dataset
// path — the same "tank/nfs/labs/<owner>/<kind>" shape buildNfsServerEnsurePlan
// derives, computed directly from ownerName since detach's ACL-recompute step
// has no full nfsServerEnsurePlan of its own (it never touches the dataset
// or quota, only the sharenfs property).
func nfsServerDetachExportDataset(ownerName, kind string) string {
	return fmt.Sprintf("%s/labs/%s/%s", nfsServerRootDataset, ownerName, kind)
}

// nfsServerDetachRecomputeACL narrows ownerName's images/backup rw sharenfs
// ACL to remainingCIDRs (sorted — callers pass nfsExportOwner.memberCIDRs' own
// output) over ssh against host, via the same read-then-skip-or-set
// idempotency nfsZfsEnsureProp uses for attach. Called only when a NON-owner
// member of a still-multi-member shared export detaches (see runNfsDetach):
// the owner's dataset and quota are never touched here — only the sharenfs
// property, narrowed to exclude the detaching lab's own subnet. Returns one
// STEP/STATUS row per dataset (images, then backup), in that order.
func nfsServerDetachRecomputeACL(deps *cli.Deps, host, ownerName string, remainingCIDRs []string) ([][]string, error) {
	rw := nfsLabRwSharenfs(remainingCIDRs)

	rows := make([][]string, 0, 2)
	for _, kind := range []string{"images", "backup"} {
		dataset := nfsServerDetachExportDataset(ownerName, kind)
		changed, err := nfsZfsEnsureProp(deps, host, dataset, "sharenfs", rw)
		if err != nil {
			return nil, fmt.Errorf("recompute rw ACL on %q: %w", dataset, err)
		}
		rows = append(rows, []string{dataset + " sharenfs", nfsServerPropStatus(changed, rw)})
	}
	return rows, nil
}
