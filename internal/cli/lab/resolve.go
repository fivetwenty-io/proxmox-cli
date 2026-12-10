package lab

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/peppi"
)

// labNameCharsetRE is the strict charset a lab name must match before any
// mutating verb acts on it: lowercase letters and digits, with internal
// hyphens allowed, starting and ending on a letter or digit — the same
// "hostname rules: alphanumeric + hyphen" convention the multi-node lab plan
// (§3.2) documents for a nested cluster's own name, and a superset-safe
// bound for every existing lab name in the fleet (e.g. "wayneeseguin",
// "pve-cpi"). This matters beyond cosmetics: several mutating verbs
// (cluster init/join, qdevice add, sdn apply, nfs attach/detach, quota set)
// interpolate lab.Name — or values derived from it (the cluster name passed
// to `pvecm create`, dataset paths) — directly into a remote shell command
// line run as root over ssh, rather than through a typed API parameter a
// server-side decoder would reject on its own; a name containing a space or
// shell metacharacter would otherwise reach that command line unvalidated.
var labNameCharsetRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validateLabNameCharset returns an error when name does not match
// labNameCharsetRE.
func validateLabNameCharset(name string) error {
	if !labNameCharsetRE.MatchString(name) {
		return fmt.Errorf(
			"lab name %q contains characters outside the allowed charset (lowercase letters, "+
				"digits, and internal hyphens only; must start and end with a letter or digit), "+
				"refusing before it can reach any remote command line", name)
	}
	return nil
}

// labPoolCharsetRE is the charset a lab's ZFS base pool must match before any
// mutating verb acts on it. It is ZFS's own pool-name rule (a leading letter,
// then alphanumerics and the four permitted punctuation characters), so it
// rejects nothing a real pool could be named. The reason it is enforced here
// rather than left to zpool(8) is the same one labNameCharsetRE documents:
// zfsDatasetPath composes this value into `zfs set`/`zfs create` command lines
// that quota set, create, and nfs attach hand to ssh, which joins its trailing
// argv with spaces and evaluates the result in the remote root login shell.
var labPoolCharsetRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)

// validateLabPoolCharset returns an error when a lab's explicitly configured
// storage.pool does not match labPoolCharsetRE. An empty pool is valid: the
// caller falls back to zfsBasePool's "tank" default.
func validateLabPoolCharset(pool string) error {
	if pool == "" {
		return nil
	}
	if !labPoolCharsetRE.MatchString(pool) {
		return fmt.Errorf(
			"lab storage.pool %q contains characters outside the allowed charset (a leading "+
				"letter, then letters, digits, and _ . : - only), refusing before it can reach "+
				"any remote command line", pool)
	}
	return nil
}

// resolveLab loads the active config via cli.GetDeps(cmd), resolves every
// configured lab (inline cfg.Labs plus cfg.Include/cfg.LabsDir includes, see
// config.ResolveLabSet), and returns the one named name. Every read-only lab
// verb (list, status) calls this directly; every mutating verb calls
// resolveLabForMutate instead, which additionally peppi-guards the result.
//
// Another lab's misconfiguration never affects the result. A name that is
// itself misconfigured returns that lab's *config.LabConfigError, which
// names its source and every issue, so the operator sees exactly what to
// fix. The one exception is a lab whose only problem is a vnet ID it shares
// with another lab: labForVerb returns it when cmd's declared class allows
// that, with a warning.
func resolveLab(cmd *cobra.Command, name string) (*config.Lab, error) {
	set, err := resolveLabSet(cmd)
	if err != nil {
		return nil, err
	}
	return labForVerb(cmd, set, name)
}

// labForVerb returns the lab named name from set for the verb cmd. It
// matches labFromSet, except for a lab in set.Colliding, whose only problem
// is a vnet ID it shares with another lab. When cmd's class
// (labVerbClassOf) tolerates that, the lab is returned and a warning naming
// every lab that shares the ID, the ID, and the fix is queued to print after
// the command's own output. Any other class gets the lab's
// *config.LabConfigError, as for every misconfigured lab.
func labForVerb(cmd *cobra.Command, set *config.LabSet, name string) (*config.Lab, error) {
	if lab, ok := set.Colliding[name]; ok && labVerbClassOf(cmd).toleratesSharedVnetID() {
		if labErr := set.Errors[name]; labErr != nil {
			writeSharedVnetIDWarnings(labVerbNotes(cmd), labErr.VnetIDCollisions)
		}
		return lab, nil
	}
	return labFromSet(set, name, labVerbClassOf(cmd).toleratesSharedVnetID())
}

// deferredNotes returns a writer that collects stderr notes, and a func that
// writes them to cmd's stderr. Callers defer the func, so the notes follow
// the command's own output instead of preceding it.
func deferredNotes(cmd *cobra.Command) (io.Writer, func()) {
	var buf bytes.Buffer
	return &buf, func() { _, _ = io.Copy(cmd.ErrOrStderr(), &buf) }
}

// resolveLabSet loads the active config via cli.GetDeps(cmd) and resolves
// every configured lab into a *config.LabSet: the valid labs, the labs that
// parsed but are in error, and one detailed error per misconfigured lab. The
// only error it returns is one that is not about any single lab (a malformed
// include glob, or a group-readable config that sets
// default_user_password).
//
// Callers that reason about every OTHER lab too, such as NFS export
// membership or the capacity gate, read set.Parsed() and set.Shadowed so
// that a lab failing validation is still counted, and report set.Unparsed
// through noteUnparsedLabFiles (or refuse, when an unknown lab could be
// harmed).
func resolveLabSet(cmd *cobra.Command) (*config.LabSet, error) {
	deps := cli.GetDeps(cmd)

	set, err := config.ResolveLabSet(deps.Cfg, deps.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("resolve labs: %w", err)
	}
	return set, nil
}

// labFromSet returns the valid lab named name from set. A misconfigured
// name returns its *config.LabConfigError unwrapped, so the detailed,
// multi-line description reaches stderr as is. An unknown name lists the
// valid names and, separately, the misconfigured ones. When tolerant is true
// (the verb's class tolerates a shared vnet ID), the labs in set.Colliding
// count as available rather than misconfigured, since the verb can act on
// them.
func labFromSet(set *config.LabSet, name string, tolerant bool) (*config.Lab, error) {
	if labErr, bad := set.Errors[name]; bad {
		return nil, labErr
	}

	lab, ok := set.Valid[name]
	if !ok {
		available := set.Valid
		if tolerant && len(set.Colliding) > 0 {
			available = make(map[string]*config.Lab, len(set.Valid)+len(set.Colliding))
			maps.Copy(available, set.Valid)
			maps.Copy(available, set.Colliding)
		}
		msg := fmt.Sprintf("lab %q not found; available: %s", name, availableLabNames(available))
		if bad := misconfiguredLabNames(set, tolerant); bad != "" {
			msg += fmt.Sprintf("; misconfigured, and not usable until fixed: %s "+
				"(run `pmx lab list` to see each error)", bad)
		}
		// An entry that could not be parsed may be the lab asked for, under
		// a name pmx could not read, so its full error follows.
		var b strings.Builder
		b.WriteString(msg)
		for _, u := range set.Unparsed {
			if labErr, ok := set.Errors[u.Name]; ok {
				b.WriteString("\n")
				b.WriteString(labErr.Error())
			}
		}
		return nil, errors.New(b.String())
	}

	return lab, nil
}

// misconfiguredLabNames returns the sorted, comma-joined names of every lab
// in error in set, or "" when there are none. When skipColliding is true, a
// lab in set.Colliding is left out.
func misconfiguredLabNames(set *config.LabSet, skipColliding bool) string {
	var names []string
	for _, e := range set.SortedErrors() {
		if _, colliding := set.Colliding[e.Name]; skipColliding && colliding {
			continue
		}
		names = append(names, e.Name)
	}
	return strings.Join(names, ", ")
}

// writeLabConfigErrors writes every per-lab error in set to w in lab-name
// order, one detailed block per lab. Verbs that act on every lab (lab list)
// call it after their own output, so the healthy labs render first and the
// command still succeeds. A lab whose only problem is a shared vnet ID is
// skipped here, because lab list shows it and writeSharedVnetIDWarnings
// reports the collision instead.
func writeLabConfigErrors(w io.Writer, set *config.LabSet) {
	for _, labErr := range set.SortedErrors() {
		if _, colliding := set.Colliding[labErr.Name]; colliding {
			continue
		}
		_, _ = fmt.Fprintln(w, labErr.Error())
	}
}

// noteUnparsedLabFiles writes one stderr note per lab entry in set whose
// content could not be parsed at all. Such an entry's lab is unknown to every
// cross-lab check, so the note names the entry (unparsedEntry), says what the
// check could not see (consequence), and points at the command that prints
// the error.
func noteUnparsedLabFiles(w io.Writer, set *config.LabSet, consequence string) {
	for _, u := range set.Unparsed {
		_, _ = fmt.Fprintf(w,
			"note: left out %s because it could not be parsed, so %s; "+
				"run `pmx lab config show %s` to see the error\n",
			unparsedEntry(u), consequence, u.Name)
	}
}

// availableLabNames returns the sorted, comma-joined names of labs, for use
// in the "lab not found" error's helpful listing. It returns "(none
// configured)" when labs is empty, since "available: " with nothing after it
// reads like a truncated message rather than an empty set.
func availableLabNames(labs map[string]*config.Lab) string {
	if len(labs) == 0 {
		return "(none configured)"
	}

	names := make([]string, 0, len(labs))
	for name := range labs {
		names = append(names, name)
	}
	sort.Strings(names)

	return strings.Join(names, ", ")
}

// resolveLabForMutate resolves the named lab exactly as resolveLab does,
// charset-checks the two config values that reach a remote root shell
// unquoted (the lab name and its ZFS base pool), then builds a peppi.Target
// from every identifier the lab's resolved definition exposes (vnet ID,
// access pool, storage ID, DNS zone, and VM name) and calls peppi.Guard
// before returning. Every mutating verb
// (create, destroy, net apply, access grant, quota set, start, stop) must
// call this instead of resolveLab, so no mutating code path can reach the
// PVE API or a shell-out without first clearing the guard. VMID is passed as
// 0 here since the lab's VM ID is not known at config-resolution time; call
// sites that have since resolved a VMID (e.g. destroy, after a list lookup)
// must call peppi.Guard themselves a second time with that VMID before
// mutating.
func resolveLabForMutate(cmd *cobra.Command, name string) (*config.Lab, error) {
	lab, err := resolveLab(cmd, name)
	if err != nil {
		return nil, err
	}

	if err := validateLabNameCharset(lab.Name); err != nil {
		return nil, err
	}

	if err := validateLabPoolCharset(lab.Storage.Pool); err != nil {
		return nil, err
	}

	target := peppi.Target{
		VMID: 0,
		Names: []string{
			lab.Network.VnetID,
			labPoolID(lab),
			storageID(lab),
			lab.DNS.Zone,
			lab.Name,
		},
	}

	if err := peppi.Guard(target); err != nil {
		return nil, err
	}

	return lab, nil
}

// zfsBasePool returns the base ZFS pool name a lab's storage identifiers are
// derived from: lab.Storage.Pool verbatim when the operator set it (e.g.
// "tank", or a non-default pool such as "othertank"), else "tank" (the
// schema's documented default). This is purely the base pool name, never a
// full PVE storage-ID or dataset path; storageID and zfsDatasetPath both
// build on top of it, so every lab verb derives the same storage-ID and
// dataset path from the same base pool.
func zfsBasePool(lab *config.Lab) string {
	if lab.Storage.Pool != "" {
		return lab.Storage.Pool
	}
	return "tank"
}

// storageID returns the PVE storage.cfg identifier a lab's disks are
// expected to live on: "<base>-lab-<name>", where base is zfsBasePool(lab).
func storageID(lab *config.Lab) string {
	return fmt.Sprintf("%s-lab-%s", zfsBasePool(lab), lab.Name)
}

// zfsDatasetPath returns the raw ZFS dataset path backing a lab's storage:
// "<base>/labs/<name>", where base is zfsBasePool(lab). This is distinct
// from storageID's PVE storage.cfg identifier: it is the dataset path the
// zfspool storage definition points at, and the same path `quota set`
// targets directly over ssh, so both must derive from the same base pool.
func zfsDatasetPath(lab *config.Lab) string {
	return fmt.Sprintf("%s/labs/%s", zfsBasePool(lab), lab.Name)
}

// labPoolID returns the PVE resource pool a lab's VM is expected to be a
// member of: lab.Access.Pool verbatim when the operator set it explicitly,
// else the conventional "lab-<name>" derived from the lab's name. Every
// mutating lab verb that resolves the lab's pool (create, destroy, access
// grant, start, stop) calls this same helper, so a lab that omits
// access.pool resolves to the identical pool everywhere.
func labPoolID(lab *config.Lab) string {
	if lab.Access.Pool != "" {
		return lab.Access.Pool
	}
	return fmt.Sprintf("lab-%s", lab.Name)
}

// maxLabNodeIndex is the highest valid node index (topology.nodes maxes out
// at config.MaxTopologyNodes, indexes 0..4).
const maxLabNodeIndex = config.MaxTopologyNodes - 1

// labNodeVMName returns the VM name for node index i (0-based, 0..4) of a
// lab named name: "lab-<name>-<i>" (multi-node lab plan §3.2). i is not
// range-checked here — callers loop i over 0..config.EffectiveTopologyNodes(...)-1,
// which is already bounded to [0, maxLabNodeIndex] by ValidateTopology at
// config-load time.
func labNodeVMName(name string, i int) string {
	return fmt.Sprintf("lab-%s-%d", name, i)
}

// labQdeviceVMName returns the QDevice tie-breaker VM name for a lab named
// name: "lab-<name>-q" (multi-node lab plan §3.2).
func labQdeviceVMName(name string) string {
	return fmt.Sprintf("lab-%s-q", name)
}

// legacyLabVMName returns the pre-multi-node VM name convention for a lab
// named name: "lab-<name>", with no node-index suffix. lifecycle.go's
// findLabVMs treats a live VM with this exact name, found in the lab's pool,
// as node 0 for back-compat with labs created before topology.nodes existed
// (multi-node lab plan §3.2, decision D3's safety-net case).
func legacyLabVMName(name string) string {
	return fmt.Sprintf("lab-%s", name)
}

// labNodeMgmtIP returns the management IP address for node index i (0-based)
// of a lab's mgmt /24: the subnet's network address plus 10+i (".10"-".14"
// for i in 0..4). i must be in [0, maxLabNodeIndex]; any other value is a
// caller error, not a config error, since every call site loops i over an
// already-validated topology's node range. This is a one-line wrapper around
// the vnet-generalized labVnetNodeIP, called against the lab's resolved
// primary mgmt CIDR (labMgmtCIDR) — byte-identical output to before this
// helper was generalized.
func labNodeMgmtIP(n config.LabNetwork, i int) (string, error) {
	cidr, err := labMgmtCIDR(n)
	if err != nil {
		return "", err
	}
	return labVnetNodeIP(cidr, i)
}

// labQdeviceMgmtIP returns the QDevice VM's management IP address: the lab's
// mgmt /24 base plus ".15" (multi-node lab plan §3.3).
func labQdeviceMgmtIP(n config.LabNetwork) (string, error) {
	cidr, err := labMgmtCIDR(n)
	if err != nil {
		return "", err
	}
	return labVnetOffsetIP(cidr, 15)
}

// labMgmtOffsetIP returns the IPv4 address at offset (the last octet) within
// a lab's mgmt /24, derived from labMgmtCIDR(n). Kept as a thin wrapper
// (rather than removed outright) since nfs.go's NFS-gateway addressing
// (offset 1, not a node index) still calls it directly.
func labMgmtOffsetIP(n config.LabNetwork, offset int) (string, error) {
	cidr, err := labMgmtCIDR(n)
	if err != nil {
		return "", err
	}
	return labVnetOffsetIP(cidr, offset)
}

// labMgmtCIDR resolves a lab's mgmt subnet to an IPv4 CIDR string (e.g.
// "10.10.1.0/24"): n.Mgmt.Subnet verbatim when it is set (after validating
// it parses as an IPv4 CIDR), else n.Mgmt.HostIP masked to /24 and
// re-expressed as a CIDR (today's convention: HostIP is always node 0's own
// ".10" address, so masking it to /24 yields the same network base an
// explicit Subnet would state). Both fields empty, or set but unparsable, is
// an error: node/QDevice IP derivation has no other source of truth for the
// mgmt subnet's base address.
func labMgmtCIDR(n config.LabNetwork) (string, error) {
	if n.Mgmt.Subnet != "" {
		_, parsed, err := net.ParseCIDR(n.Mgmt.Subnet)
		if err != nil {
			return "", fmt.Errorf("network.mgmt.subnet %q is invalid: %w", n.Mgmt.Subnet, err)
		}
		if parsed.IP.To4() == nil {
			return "", fmt.Errorf("network.mgmt.subnet %q is not an IPv4 subnet", n.Mgmt.Subnet)
		}
		// parsed.String() re-expresses through the masked network base
		// (host bits zeroed), not n.Mgmt.Subnet verbatim: a subnet authored
		// with host bits set (e.g. "10.254.0.5/24") must still agree with
		// the node/QDevice IP derivation below, which always masks to the
		// network base — otherwise the NFS export ACL (nfsLabRwSharenfs)
		// diverges from the actual node subnet.
		return parsed.String(), nil
	}

	if n.Mgmt.HostIP != "" {
		ip := net.ParseIP(n.Mgmt.HostIP)
		if ip == nil {
			return "", fmt.Errorf("network.mgmt.host_ip %q is not a valid IP address", n.Mgmt.HostIP)
		}
		v4 := ip.To4()
		if v4 == nil {
			return "", fmt.Errorf("network.mgmt.host_ip %q is not a valid IPv4 address", n.Mgmt.HostIP)
		}
		base := v4.Mask(net.CIDRMask(24, 32))
		return fmt.Sprintf("%s/24", base.String()), nil
	}

	return "", fmt.Errorf(
		"lab network has neither mgmt.subnet nor mgmt.host_ip set; cannot derive a node management IP")
}

// labVnetBaseIP parses cidr (e.g. "10.254.32.0/24") and returns its IPv4
// network address (all-zero host bits). cidr must be a valid IPv4 CIDR;
// anything else is an error.
func labVnetBaseIP(cidr string) (net.IP, error) {
	_, parsed, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("cidr %q is invalid: %w", cidr, err)
	}
	v4 := parsed.IP.To4()
	if v4 == nil {
		return nil, fmt.Errorf("cidr %q is not an IPv4 subnet", cidr)
	}
	return v4, nil
}

// labVnetOffsetIP returns the IPv4 address at offset (the last octet) within
// the subnet described by cidr: the network address (labVnetBaseIP) plus
// offset. This is the vnet-agnostic form the old mgmt-only offset helper was
// generalized into, usable against any LabVnet.CIDR, not only a lab's mgmt
// subnet.
func labVnetOffsetIP(cidr string, offset int) (string, error) {
	if offset < 0 || offset > 255 {
		return "", fmt.Errorf("IP offset %d is out of range [0, 255]", offset)
	}

	base, err := labVnetBaseIP(cidr)
	if err != nil {
		return "", err
	}

	ip := make(net.IP, len(base))
	copy(ip, base)
	ip[len(ip)-1] = byte(offset)
	return ip.String(), nil
}

// labVnetNodeIP returns node index i's (0-based) address within an arbitrary
// vnet subnet cidr: the network address plus 10+i (".10"-".14" for i in
// 0..4) — the same offset rule labNodeMgmtIP has always applied to a lab's
// mgmt subnet, generalized here to any LabVnet.CIDR (e.g. a storage vnet's
// own per-node addressing, multi-AZ topology plan §2/§4). i must be in [0,
// maxLabNodeIndex]; any other value is a caller error, not a config error,
// mirroring labNodeMgmtIP's own contract.
func labVnetNodeIP(cidr string, i int) (string, error) {
	if i < 0 || i > maxLabNodeIndex {
		return "", fmt.Errorf("node index %d is out of range [0, %d]", i, maxLabNodeIndex)
	}
	return labVnetOffsetIP(cidr, 10+i)
}
