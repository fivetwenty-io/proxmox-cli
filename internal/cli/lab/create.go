package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/cluster"
	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/clusterstorage"
	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/nodes"
	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/pools"
	pve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/client"
	pveerrors "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/errors"
	"github.com/fivetwenty-io/proxmox-cli/internal/apiclient"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/exec"
	"github.com/fivetwenty-io/proxmox-cli/internal/exitcode"
	"github.com/fivetwenty-io/proxmox-cli/internal/nodeaddr"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/peppi"
	"github.com/fivetwenty-io/proxmox-cli/internal/sshcmd"
)

// createSubnetType is the fixed "type" value the PVE API requires when
// creating an SDN subnet.
const createSubnetType = "subnet"

// qdeviceVCPU, qdeviceMemoryGB, and qdeviceDiskGB are the fixed QDevice VM
// spec (multi-node lab plan §4.3, §6.4): a tiny witness VM, never resized by
// lab config, topology.node_overrides, or CLI sizing flags — those all
// apply to node VMs only.
const (
	qdeviceVCPU     = 1
	qdeviceMemoryGB = 1
	qdeviceDiskGB   = 8
)

// The capacity gate (createCapacityGate) applies these thresholds to two
// SEPARATE ratios, because a thin-provisioned pool has two different things
// worth measuring and only one of them is a reason to stop.
//
// Fill is how full the pool ACTUALLY is: bytes really written, against pool
// size. That is what breaks a host, so it is what refuses (absent --force)
// above createCapacityFillRefuseRatio, and warns above
// createCapacityFillWarnRatio.
//
// Commitment is the sum of every configured lab's declared refquota plus
// the NFS reserve, against pool size. On a thin-provisioned pool this is
// EXPECTED to exceed 100%: over-subscription is the entire point of thin
// provisioning, and quotas are ceilings almost no lab reaches. So crossing
// createCapacityCommitWarnRatio warns and never refuses. Refusing on
// commitment (as this gate once did) makes the gate fire hardest on exactly
// the healthy, mostly-empty pools thin provisioning is meant to produce:
// the fleet's pool sat at 8% full while the gate refused every create.
const (
	createCapacityFillWarnRatio   = 0.75
	createCapacityFillRefuseRatio = 0.85
	createCapacityCommitWarnRatio = 1.0
)

// createStorageEntry is the subset of a /cluster/storage element this command
// needs to decide whether a storage definition already exists.
type createStorageEntry struct {
	Storage string `json:"storage"`
}

// createPoolEntry is the subset of a /pools element this command needs to
// decide whether a resource pool already exists.
type createPoolEntry struct {
	Poolid string `json:"poolid"`
}

// createQemuEntry is the subset of a /nodes/{node}/qemu element this command
// needs to find an already-existing lab VM by name.
type createQemuEntry struct {
	VMID pve.PVEInt `json:"vmid"`
	Name string     `json:"name"`
}

// createPoolMember is the decoded shape of one entry from
// pools.GetPoolsResponse.Members that buildCreatePlan's per-node/QDevice VM
// lookup needs: enough to classify which node/QDevice role (if any) each
// pool member already fills, by its live name (lifecycle.go's
// classifyLabVMName). destroy.go uses the cluster-wide listLiveVMs/
// findLabVMs pair instead of this pool-scoped GetPools lookup, since it
// needs each VM's live power state too (to decide whether to stop it
// before deleting); this type stays pool-scoped because buildCreatePlan
// only ever needs identity, not live state, for its existing-VM lookup.
type createPoolMember struct {
	ID   string     `json:"id"`
	Type string     `json:"type"`
	Node string     `json:"node"`
	Name string     `json:"name"`
	VMID pve.PVEInt `json:"vmid"`
}

// createOverrides holds the parsed --vcpu/--memory-*/--data-disk-gb/--os-disk-gb/
// --vxlan-tag/--cidr/--pool/--clone-from/--nodes/--qdevice/--qdevice-clone-from/
// --osd-disks/--osd-disk-gb flag values for `pmx lab create`. Values are only
// applied to the effective lab copy when cmd.Flags().Changed reports the
// corresponding flag was actually passed (flag-over-config precedence).
type createOverrides struct {
	vcpu             int
	memMaxGB         int
	memMinGB         int
	dataDiskGB       int
	osDiskGB         int
	vxlanTag         int
	cidr             string
	pool             string
	cloneFrom        string
	nodes            int
	qdevice          string
	qdeviceCloneFrom string
	osdDisks         int
	osdDiskGB        int
}

// createStep is one entry in the ordered plan `pmx lab create` builds before
// mutating anything. desc is the human-readable description rendered in both
// --dry-run preview and normal output; skip/skipReason record an idempotency
// check already performed against live state; apply performs the mutation and
// is nil for a skipped step or when building a --dry-run-only plan.
type createStep struct {
	desc       string
	skip       bool
	skipReason string
	apply      func(ctx context.Context) error
}

// createNodePlan records one create target's (a node index or the QDevice)
// resolved naming/VMID state, accumulated by buildCreatePlan's per-target
// loop and read by renderCreatePlan to compose the final summary message.
type createNodePlan struct {
	label     string // "0".."4" or "q"
	vmName    string
	vmid      int64
	vmidKnown bool
	node      string // the PVE host node this VM lives, or will live, on
}

// createPlan is the fully-resolved, ordered set of operations `pmx lab create`
// will perform (or preview): the shared zone/vnet/subnet/storage/pool steps,
// plus one VM step (and, when --start is set, one start step) per configured
// node and, when the lab's topology calls for one, the QDevice.
type createPlan struct {
	steps           []createStep
	labName         string
	node            string
	storageID       string
	nodePlans       []createNodePlan
	agentNote       string
	capacityWarning string
	contextNote     string
}

// newCreateCmd builds `pmx lab create <name>`.
func newCreateCmd() *cobra.Command {
	var (
		dryRun         bool
		force          bool
		node           string
		start          bool
		noContext      bool
		requireContext bool
		ov             createOverrides
	)

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a lab's SDN network, storage, and node (and QDevice) VMs",
		Long: "Create a lab, ensuring each piece of it in order and skipping anything " +
			"already in place:\n\n" +
			"  1. the lab's config-resolved SDN zone (zone \"labs\", type\n" +
			"     \"simple\" by default, per decision D4)\n" +
			"  2. the lab's own vnet and its subnets: IPv4, and (unless\n" +
			"     `network.ipv6: false`) an IPv6 subnet from the lab's IPv6\n" +
			"     block: network.cidr6 when set, else a stable ULA /48 derived\n" +
			"     from network.cidr, so labs are dual-stack by default\n" +
			"  3. its derived lab storage (tank-lab-wayne, for lab wayne)\n" +
			"  4. its resource pool\n" +
			"  5. one VM per configured topology.nodes index, plus a QDevice VM\n" +
			"     when the lab's topology calls for a tie-breaker, each at its\n" +
			"     resolved compute spec, plus any storage.osd_disks raw disks\n" +
			"     (scsi2..) each node VM needs for nested Ceph OSDs\n\n" +
			"Every step queries live state first, so re-running create against a " +
			"partially-built lab is safe.\n\n" +
			"With --start, create also starts each VM (one that is already running is skipped, so " +
			"re-running it is safe), waits for its guest agent and for ssh to answer on node 0, " +
			"and registers the lab-<name> context. A node that is still booting is retried until " +
			"one deadline runs out, shared by the agent wait of every VM and the ssh wait, not " +
			"restarted for each. The deadline is the global --wait-timeout, or five minutes when " +
			"--wait-timeout is 0, and it starts with the first wait. If the " +
			"context still cannot be registered, create prints the table and exits non-zero (exit " +
			"3 when the node never answered), and `pmx lab context sync <name>` retries it.\n\n" +
			"Pass --clone-from to clone each node VM from an existing VM instead of creating " +
			"blank disks, and --qdevice-clone-from to clone the QDevice VM. --clone-from " +
			"assumes the source VM lives on the same node as the new lab VMs; the platform is " +
			"single-node today, so this always holds.\n\n" +
			"Before any node or QDevice VM is added, a capacity gate checks the shared " +
			"pool twice. It warns when the pool is over 75% full and refuses over 85% full " +
			"unless --force is passed, measured on bytes actually written. Separately it " +
			"warns (never refuses) when every configured lab's ZFS refquota plus the NFS " +
			"reserve together exceed the pool's size, since a thin-provisioned pool is " +
			"over-subscribed by design.\n\n" +
			"This does not run `pmx lab net apply`: the vnet and subnet definitions stay " +
			"staged, not yet live, until that command (or `pmx pve sdn apply`) commits them.\n\n" +
			"Every other lab verb (destroy, start, stop, list, status) finds the lab's VMs by " +
			"membership in the effective resource pool, not by name. A --pool override here " +
			"must match the lab's configured access.pool, or the config must be updated to " +
			"match, or those verbs will report no VM found even though create succeeded.",
		Example: `  pmx lab create wayne --node sm-0
  pmx lab create wayne --node sm-0 --start
  pmx lab create wayne --node sm-0 --dry-run
  pmx lab create wayne --node sm-0 --vcpu 24 --memory-max-gb 128
  pmx lab create pve-cpi --node sm-0 --nodes 3
  pmx lab create wayne --node sm-0 --nodes 2 --qdevice auto
  pmx lab create pve-cpi --node sm-0 --osd-disks 2 --osd-disk-gb 100`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			deps := cli.GetDeps(cmd)

			lab, err := resolveLabForMutate(cmd, name)
			if err != nil {
				return err
			}

			fl := cmd.Flags()
			eff := applyCreateOverrides(fl, lab, ov)

			// The config loader keeps an empty vnet ID for a lab whose name
			// derives none, so one bad lab does not take the whole config down.
			// The vnet is created here, so refuse before creating anything.
			if err := labVnetIDRefusal(name, eff.Network.VnetID); err != nil {
				return err
			}

			// A lab created from an incoherent address plan comes up broken —
			// guests and node unable to reach each other on their shared vnet —
			// so refuse before creating anything.
			if issues := labNetworkPlanIssues(eff.Network); len(issues) > 0 {
				return fmt.Errorf("lab %q network plan is incoherent:\n  %s",
					name, strings.Join(issues, "\n  "))
			}

			// --nodes/--qdevice can move the lab's topology to a state config-load
			// validation never saw; re-validate the effective topology the same
			// way, so a flag combination that would never be accepted in config
			// (e.g. --nodes 7, or --qdevice auto against an odd --nodes) is
			// refused before creating anything either.
			if issues := config.ValidateTopology(name, eff.Topology); len(issues) > 0 {
				return fmt.Errorf("lab %q topology is invalid:\n  %s", name, strings.Join(issues, "\n  "))
			}

			// --osd-disks/--osd-disk-gb can likewise move storage.osd_disks to a
			// state config-load validation never saw (e.g. --osd-disks with no
			// size anywhere); re-validate the effective storage the same way.
			if issues := config.ValidateStorage(name, eff.Storage); len(issues) > 0 {
				return fmt.Errorf("lab %q storage is invalid:\n  %s", name, strings.Join(issues, "\n  "))
			}
			if issues := config.ValidateNodeOverrideStorage(name, eff); len(issues) > 0 {
				return fmt.Errorf("lab %q storage is invalid:\n  %s", name, strings.Join(issues, "\n  "))
			}

			// Flag overrides (in particular --pool) can change an identifier
			// after the initial resolveLabForMutate guard already passed
			// against the pre-override config; guard the effective values too
			// so a flag cannot route the command at a protected peppi
			// resource that the base config did not name.
			effTarget := peppi.Target{
				Names: []string{eff.Network.VnetID, labPoolID(eff), storageID(eff), eff.DNS.Zone, eff.Name},
			}
			if err := peppi.Guard(effTarget); err != nil {
				return err
			}

			targetNode := deps.Node
			if fl.Changed("node") {
				targetNode = node
			}
			if targetNode == "" {
				return fmt.Errorf("no node specified: use --node, set PMX_NODE, or configure a default node")
			}

			// Notes about lab files the plan could not count print after the
			// command's own output.
			notes, flushNotes := deferredNotes(cmd)
			defer flushNotes()
			plan, err := buildCreatePlan(
				cmd.Context(), deps, eff, targetNode, ov.cloneFrom, ov.qdeviceCloneFrom, start, dryRun, force,
				createDatasetCheck{verb: "lab create"}, notes)
			if err != nil {
				return err
			}

			if dryRun {
				return renderCreatePlan(cmd, deps, plan, true)
			}

			// Every boot wait of this run, one agent wait per started VM and
			// the ssh wait of the context step, shares one deadline, so a lab
			// of several VMs that never boot costs one bound, not one each.
			if start {
				cmd.SetContext(withBootBudget(cmd.Context(), labBootWaitBound(deps)))
			}

			for _, step := range plan.steps {
				if step.skip || step.apply == nil {
					continue
				}
				if err := step.apply(cmd.Context()); err != nil {
					return fmt.Errorf("%s: %w", step.desc, err)
				}
			}

			var ctxErr error
			plan.contextNote, ctxErr = runCreateContextHook(cmd, deps, eff, name, start, noContext)
			if rerr := renderCreatePlan(cmd, deps, plan, false); rerr != nil {
				return rerr
			}
			return createContextErr(name, ctxErr)
		},
	}

	f := cmd.Flags()
	f.BoolVar(&dryRun, "dry-run", false, "preview the ordered plan without mutating anything")
	f.BoolVar(&force, "force", false, "override the capacity gate's 85% actual-pool-fill refusal threshold")
	f.StringVar(&node, "node", "", "node to create the lab's VMs on (defaults to --node/PMX_NODE/config default)")
	f.BoolVar(&start, "start", false,
		"start every created VM (one already running is skipped), wait for its guest agent and for ssh, "+
			"and register the lab-<name> context; all the waits together share one deadline, the "+
			"global --wait-timeout, or 5 minutes when it is 0")
	f.BoolVar(&noContext, "no-context", false, "skip auto-registering the lab-<name> pmx context after --start")
	registerRequireContextFlag(f, &requireContext)
	f.IntVar(&ov.vcpu, "vcpu", 0, "override compute.vcpu (base sizing for every node before per-node overrides)")
	f.IntVar(&ov.memMaxGB, "memory-max-gb", 0, "override compute.memory.max_gb")
	f.IntVar(&ov.memMinGB, "memory-min-gb", 0, "override compute.memory.min_gb")
	f.IntVar(&ov.dataDiskGB, "data-disk-gb", 0, "override storage.data_disk_gb")
	f.IntVar(&ov.osDiskGB, "os-disk-gb", 0, "override storage.os_disk_gb")
	f.IntVar(&ov.vxlanTag, "vxlan-tag", 0, "override network.vxlan_tag")
	f.StringVar(&ov.cidr, "cidr", "", "override network.cidr")
	f.StringVar(&ov.pool, "pool", "",
		"override access.pool (destroy/start/stop/list/status locate the VMs by resource-pool "+
			"membership; a --pool override must match the lab's configured pool, or those verbs "+
			"will not find them until the config is updated to match)")
	f.StringVar(&ov.cloneFrom, "clone-from", "",
		"VMID of an existing VM to clone every node's VM from, instead of creating blank disks")
	f.IntVar(&ov.nodes, "nodes", 0, "override topology.nodes (1-5)")
	f.StringVar(&ov.qdevice, "qdevice", "", "override topology.qdevice (\"auto\" or \"never\")")
	f.StringVar(&ov.qdeviceCloneFrom, "qdevice-clone-from", "",
		"VMID of an existing template (e.g. tmpl-qdevice) to clone the QDevice VM from")
	f.IntVar(&ov.osdDisks, "osd-disks", 0, "extra raw OSD disks per node (scsi2..), overriding storage.osd_disks.count")
	f.IntVar(&ov.osdDiskGB, "osd-disk-gb", 0, "size in GiB of each OSD disk, overriding storage.osd_disks.size_gb")

	return cmd
}

// applyCreateOverrides returns a copy of lab with every config-override flag
// that was actually passed on the command line applied on top of it. lab
// itself is never mutated: config.Lab's nested fields are all plain structs
// (not pointers), so the top-level copy also copies every nested section by
// value — except Topology.NodeOverrides, a map, which is copied explicitly
// below so mutating the copy's Topology never aliases lab's own map.
func applyCreateOverrides(fl interface{ Changed(string) bool }, lab *config.Lab, ov createOverrides) *config.Lab {
	eff := *lab

	if lab.Topology.NodeOverrides != nil {
		eff.Topology.NodeOverrides = make(map[int]config.LabNodeOverride, len(lab.Topology.NodeOverrides))
		maps.Copy(eff.Topology.NodeOverrides, lab.Topology.NodeOverrides)
	}

	if fl.Changed("vcpu") {
		eff.Compute.VCPU = ov.vcpu
	}
	if fl.Changed("memory-max-gb") {
		eff.Compute.Memory.MaxGB = ov.memMaxGB
	}
	if fl.Changed("memory-min-gb") {
		eff.Compute.Memory.MinGB = ov.memMinGB
	}
	if fl.Changed("data-disk-gb") {
		eff.Storage.DataDiskGB = ov.dataDiskGB
	}
	if fl.Changed("os-disk-gb") {
		eff.Storage.OSDiskGB = ov.osDiskGB
	}
	if fl.Changed("vxlan-tag") {
		eff.Network.VxlanTag = ov.vxlanTag
	}
	if fl.Changed("cidr") {
		eff.Network.CIDR = ov.cidr
	}
	if fl.Changed("pool") {
		eff.Access.Pool = ov.pool
	}
	if fl.Changed("nodes") {
		eff.Topology.Nodes = ov.nodes
	}
	if fl.Changed("qdevice") {
		eff.Topology.Qdevice = ov.qdevice
	}
	if fl.Changed("osd-disks") || fl.Changed("osd-disk-gb") {
		cur := config.LabOSDDisks{}
		if eff.Storage.OSDDisks != nil {
			cur = *eff.Storage.OSDDisks
		}
		if fl.Changed("osd-disks") {
			cur.Count = ov.osdDisks
		}
		if fl.Changed("osd-disk-gb") {
			cur.SizeGB = ov.osdDiskGB
		}
		eff.Storage.OSDDisks = &cur
	}

	return &eff
}

// createDiskOptions renders the comma-prefixed discard/iothread/ssd option
// suffix for a scsi disk string from a lab's storage settings, e.g.
// ",discard=on,iothread=1,ssd=1". Returns "" when none of the three are set.
func createDiskOptions(st config.LabStorage) string {
	var opts []string
	if st.Discard {
		opts = append(opts, "discard=on")
	}
	if st.IOThread {
		opts = append(opts, "iothread=1")
	}
	if st.SSD {
		opts = append(opts, "ssd=1")
	}
	if len(opts) == 0 {
		return ""
	}
	return "," + strings.Join(opts, ",")
}

// createOSDDiskValue renders the scsiN value for the idx-th OSD disk. The
// options are fixed, not derived from LabStorage's discard/iothread/ssd
// booleans: whole-raw-device Ceph OSDs require discard (zvol TRIM), ssd
// (CRUSH class), and backup=0 (never PBS-copy replicated data).
//
// The serial is retained as a label, not as an identifier. It is invisible to
// PVE: serial= lands in SCSI VPD page 0x80 (udev's ID_SCSI_SERIAL), while the
// disk listing reports ID_SERIAL_SHORT from page 0x83, which QEMU builds from
// the drive name. `pmx lab ceph osd` therefore matches on the SCSI slot this
// function allocates (cephOSDByIDForSlot, ceph.go). iothread=1 is safe to
// fix because ValidateStorage (run at load time AND re-run below after flag
// overrides) refuses osd_disks on any controller other than
// virtio-scsi-single — the only one PVE accepts iothread on.
func createOSDDiskValue(stID string, sizeGB, idx int) string {
	return fmt.Sprintf("%s:%d,discard=on,iothread=1,ssd=1,backup=0,serial=osd%d", stID, sizeGB, idx)
}

// createDecodeNextID decodes the raw response of GET /cluster/nextid, which
// PVE returns as a JSON string (e.g. "100") on real servers; a bare JSON
// number is also accepted defensively in case of an API version difference.
func createDecodeNextID(raw json.RawMessage) (int64, error) {
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		id, perr := strconv.ParseInt(asString, 10, 64)
		if perr != nil {
			return 0, fmt.Errorf("decode next VMID: %q is not a number: %w", asString, perr)
		}
		return id, nil
	}

	var asNumber int64
	if err := json.Unmarshal(raw, &asNumber); err == nil {
		return asNumber, nil
	}

	return 0, fmt.Errorf("decode next VMID: unrecognized response %q", string(raw))
}

// createCapacityStorageEntry is the subset of a /cluster/storage element
// createResolveCapacityDenominator needs to decide whether an entry backs
// the capacity gate's base pool. Nodes is the storage's optional
// node-restriction list (comma-separated PVE node names; empty means "every
// node") — see createStorageAvailableOnNode.
type createCapacityStorageEntry struct {
	Storage string `json:"storage"`
	Type    string `json:"type"`
	Pool    string `json:"pool"`
	Nodes   string `json:"nodes"`
}

// createZfsPoolEntry is the subset of a GET /nodes/{node}/disks/zfs element
// (PVE's `zpool list` equivalent) createResolveCapacityDenominator's
// pool-level fallback needs: Size and Alloc are the zpool's true,
// dataset-quota-independent total and allocated byte counts.
type createZfsPoolEntry struct {
	Name  string     `json:"name"`
	Size  pve.PVEInt `json:"size"`
	Alloc pve.PVEInt `json:"alloc"`
}

const createZfspoolType = "zfspool"

// createStorageAvailableOnNode reports whether a /cluster/storage entry
// whose "nodes" attribute is nodesAttr (the raw, possibly empty,
// comma-separated PVE node-restriction string) is available on node: an
// empty/unset restriction means every node, per PVE's storage.cfg
// semantics.
func createStorageAvailableOnNode(nodesAttr, node string) bool {
	if nodesAttr == "" {
		return true
	}
	for n := range strings.SplitSeq(nodesAttr, ",") {
		if strings.TrimSpace(n) == node {
			return true
		}
	}
	return false
}

// createCapacityDenominator carries the live total/used bytes
// createCapacityGate compares its numerator against, plus a human-readable
// label identifying the source for the gate's skip/warn/refuse messages.
type createCapacityDenominator struct {
	totalBytes int64
	usedBytes  int64
	label      string
}

// createReadStorageStatus reads GET /nodes/{node}/storage/{storageID}/status
// and reports the denominator it carries. found is false (nil error) when
// the storage is reachable but reports no usable total (e.g. disabled), the
// same "nothing learned, but not itself an error" signal
// createResolveCapacityDenominator's other sources use to fall through.
func createReadStorageStatus(ctx context.Context, deps *cli.Deps, node, storageID, label string) (createCapacityDenominator, bool, error) {
	status, err := deps.API.Nodes.ListStorageStatus(ctx, node, storageID)
	if err != nil {
		return createCapacityDenominator{}, false, err
	}
	if status == nil || status.Total == nil || status.Total.Int() <= 0 {
		return createCapacityDenominator{}, false, nil
	}
	var usedBytes int64
	if status.Used != nil {
		usedBytes = status.Used.Int()
	}
	return createCapacityDenominator{totalBytes: status.Total.Int(), usedBytes: usedBytes, label: label}, true, nil
}

// createResolveCapacityDenominator finds the live total/used bytes
// createCapacityGate should compare its numerator against for basePool, in
// order:
//
//  1. deps.Cfg.Storage.CapacityStorageID, when the operator set it: read via
//     GET /nodes/{node}/storage/{storage}/status verbatim — the documented
//     escape hatch for hosts whose storage naming does not fit the
//     heuristics below.
//  2. A zfspool-type storage registered in /cluster/storage whose "pool"
//     attribute is basePool verbatim (e.g. "tank", never a nested dataset —
//     see the disks/zfs fallback below for why a nested match is never
//     used), available on node (a node-restricted candidate excluding node
//     is skipped — a node-scoped storage's status is only queryable on
//     nodes it is actually enabled on): read the same way.
//  3. GET /nodes/{node}/disks/zfs (PVE's `zpool list` equivalent): the entry
//     whose "name" is basePool, using its "size"/"alloc" fields directly.
//     This is the fallback for the real fleet shape the capacity gate's
//     storage-lookup fix targets — hosts with no storage.cfg entry rooted
//     at the bare pool name, only per-lab "tank-lab-<member>" entries
//     nested under it (e.g. pool "tank/labs/wayne"). A per-lab dataset's
//     own status is deliberately NEVER used as a stand-in for the pool
//     here: PVE's zfspool storage status reads that dataset's own zfs
//     avail/used, capped by whatever refquota `pmx lab quota set` applies
//     to it (quota.go), so its "total" reflects that ONE lab's refquota —
//     while createCapacityGate's numerator sums EVERY configured lab's
//     refquota. Measuring a fleet-wide numerator against a single lab's
//     quota inflates the ratio by roughly the lab count and refuses by
//     default on exactly the fleet shape this fallback exists to serve.
//     disks/zfs reports the zpool's actual total/allocated bytes,
//     independent of any dataset-level quota, so it is the only sound
//     source once no pool-rooted storage.cfg entry exists.
//
// err is non-nil only when an API call itself failed (network/decode
// error): the caller degrades to a skipped gate in that case, since a
// transient failure is not itself evidence the pool is full. When every
// source above found nothing for basePool, found is false with a nil
// error — the caller must treat that as a real gap (no live capacity
// signal exists for this pool at all) and refuse loudly rather than
// silently skip.
func createResolveCapacityDenominator(
	ctx context.Context, deps *cli.Deps, node, basePool string,
) (denom createCapacityDenominator, found bool, err error) {
	if deps.Cfg != nil && deps.Cfg.Storage.CapacityStorageID != "" {
		storageID := deps.Cfg.Storage.CapacityStorageID
		d, ok, statusErr := createReadStorageStatus(ctx, deps, node, storageID,
			fmt.Sprintf("storage %q (storage.capacity_storage_id override)", storageID))
		if statusErr != nil {
			return createCapacityDenominator{}, false, statusErr
		}
		if !ok {
			// An explicit override reporting no usable size degrades to a
			// skipped gate (via the non-nil error, caught by the caller),
			// not a hard refusal: unlike the "nothing matched at all" case
			// below, the operator did point at a real, reachable storage —
			// treating that as the "no live signal anywhere" refusal would
			// be misleading, and there is no further source to fall back
			// to once an override is set.
			return createCapacityDenominator{}, false, fmt.Errorf(
				"storage.capacity_storage_id %q reports no live size on node %q", storageID, node)
		}
		return d, true, nil
	}

	zfspoolType := createZfspoolType
	storages, err := deps.API.ClusterStorage.ListStorage(ctx, &clusterstorage.ListStorageParams{Type: &zfspoolType})
	if err != nil {
		return createCapacityDenominator{}, false, err
	}
	var rootedID string
	for _, raw := range *storages {
		var entry createCapacityStorageEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return createCapacityDenominator{}, false, fmt.Errorf("decode storage list: %w", err)
		}
		if entry.Type != createZfspoolType || entry.Storage == "" || entry.Pool != basePool {
			continue
		}
		if !createStorageAvailableOnNode(entry.Nodes, node) {
			continue
		}
		if rootedID == "" || entry.Storage < rootedID {
			rootedID = entry.Storage
		}
	}
	if rootedID != "" {
		d, ok, statusErr := createReadStorageStatus(ctx, deps, node, rootedID, fmt.Sprintf("storage %q (pool %q)", rootedID, basePool))
		if statusErr != nil {
			return createCapacityDenominator{}, false, statusErr
		}
		if ok {
			return d, true, nil
		}
		// Registered and pool-rooted, but its status reports no usable
		// total (e.g. disabled): fall through to disks/zfs rather than
		// treating this as "no source at all" outright.
	}

	zfsPools, err := deps.API.Nodes.ListDisksZfs(ctx, node)
	if err != nil {
		return createCapacityDenominator{}, false, err
	}
	if zfsPools != nil {
		for _, raw := range *zfsPools {
			var entry createZfsPoolEntry
			if err := json.Unmarshal(raw, &entry); err != nil {
				return createCapacityDenominator{}, false, fmt.Errorf("decode zfs pool list: %w", err)
			}
			if entry.Name != basePool || entry.Size.Int() <= 0 {
				continue
			}
			return createCapacityDenominator{
				totalBytes: entry.Size.Int(),
				usedBytes:  entry.Alloc.Int(),
				label:      fmt.Sprintf("zfs pool %q", basePool),
			}, true, nil
		}
	}

	return createCapacityDenominator{}, false, nil
}

// createCapacityGate is the pool-capacity check `pmx lab create` runs
// before adding one more node/QDevice VM step to the plan (multi-node lab
// plan §3.4). It reads the live pool via createResolveCapacityDenominator
// for the lab's base pool (zfsBasePool(eff), e.g. "tank") and measures two
// separate ratios against it (see the threshold constants for why they are
// separate, and why only one of them refuses):
//
//   - fill, the pool's actual used/total, which refuses above
//     createCapacityFillRefuseRatio when force is false and warns above
//     createCapacityFillWarnRatio;
//   - commitment, config.EffectiveRefquotaGB summed across every lab that
//     config.ResolveLabSet parsed, valid or misconfigured (substituting eff
//     for the on-disk entry of the same name, see below), plus the NFS
//     reserve, which only ever warns, above createCapacityCommitWarnRatio.
//     A lab file that could not be parsed is left out, with one note per
//     file written to stderr.
//
// It returns a non-empty warning string carrying whichever of the two (or
// both) crossed their threshold, and an error only for a refused fill. When
// no live capacity source exists for the base pool at all, the gate refuses
// loudly (an operator-actionable error naming the base pool) rather than
// silently skipping, since a bare capacity gate with no live signal at all
// provides no protection. When resolving a source or reading its live size
// fails for another reason (a transient API/network error, a storage
// disabled/unavailable on this node, or a resolved storage reporting no
// usable size), the gate is skipped with an explanatory warning instead of
// blocking create outright, since that failure is not itself evidence the
// pool is full.
func createCapacityGate(
	ctx context.Context, deps *cli.Deps, eff *config.Lab, node string, force bool, stderr io.Writer,
) (string, error) {
	set, err := config.ResolveLabSet(deps.Cfg, deps.ConfigPath)
	if err != nil {
		return "", fmt.Errorf("capacity gate: resolve labs: %w", err)
	}

	// Every lab that parsed reserves its quota, whether or not its config
	// passes validation, because a misconfigured lab's VMs and datasets
	// still occupy the pool. A lab file that could not be parsed has an
	// unknown reservation, so it is left out with a note on stderr.
	labs := set.Parsed()

	// eff carries this invocation's flag overrides (--nodes,
	// --data-disk-gb, --os-disk-gb, etc.) on top of the on-disk config; the
	// entry ResolveLabSet returned for the same name is still the
	// pre-override config. Substituting eff here means the gate reflects the
	// lab actually about to be created — a `--nodes 5` override against an
	// on-disk `nodes: 1` config must count at the 5-node reservation, not
	// the stale 1-node figure.
	labs[eff.Name] = eff

	// CapacityReservationGB bounds what a misconfigured lab can add (its node
	// count is capped at the topology maximum, nothing goes below 0, and
	// nothing overflows), so an absurd value in one bad lab can neither hang
	// the gate nor wrap the total.
	var reservedGB int64
	for _, l := range labs {
		reservedGB = config.SaturatingAddGB(reservedGB, config.CapacityReservationGB(l))
	}
	for _, l := range set.Shadowed {
		reservedGB = config.SaturatingAddGB(reservedGB, config.CapacityReservationGB(l))
	}
	noteUnparsedLabFiles(stderr, set, "the capacity gate left that lab's storage reservation out of the commitment total")

	nfsReservedGB := int64(config.EffectiveNFSReservedGB(deps.Cfg))

	basePool := zfsBasePool(eff)
	denom, found, resolveErr := createResolveCapacityDenominator(ctx, deps, node, basePool)
	if resolveErr != nil {
		return fmt.Sprintf(
			"capacity gate: could not read pool %q's live size on node %q (%v); skipping the pre-create capacity check",
			basePool, node, resolveErr), nil
	}
	if !found {
		return "", fmt.Errorf(
			"capacity gate: no live capacity signal found for base pool %q on node %q (no /cluster/storage "+
				"entry whose \"pool\" attribute is %q, and no %q entry in `zpool list`); register a storage "+
				"rooted at the pool (e.g. `pvesm add zfspool %s --pool %s`), or set storage.capacity_storage_id "+
				"at the top level of config.yml (not in a lab file, whose strict parser rejects it) to the storage "+
				"ID the gate should read pool size from",
			basePool, node, basePool, basePool, basePool, basePool)
	}

	totalBytes := denom.totalBytes
	const bytesPerGB = int64(1024 * 1024 * 1024)

	// Fill: what the pool has ACTUALLY consumed, straight from the resolved
	// source's own used/total pair. Both halves come from that one source,
	// so this ratio never mixes accounting domains, which matters: a
	// zpool's alloc is post-compression and post-dedup while a dataset's
	// refquota is neither, and a pool running dedup at 3.5x reports figures
	// that differ by more than a factor of three between the two. A source
	// reporting no used figure degrades this term to 0 rather than skipping
	// the gate: unlike a missing total, which leaves no denominator at all,
	// a missing used figure still leaves the commitment check meaningful.
	usedGB := denom.usedBytes / bytesPerGB
	totalGB := totalBytes / bytesPerGB
	fillRatio := float64(denom.usedBytes) / float64(totalBytes)

	// Commitment: what every configured lab is ALLOWED to consume, plus the
	// NFS reserve. Deliberately NOT added on top of usedGB, because the
	// pool-wide used figure already contains every lab's real consumption,
	// so summing the two counts each lab twice (once through its unused
	// quota headroom, once through the bytes it has actually written).
	committedGB := config.SaturatingAddGB(reservedGB, nfsReservedGB)
	commitRatio := float64(committedGB) * float64(bytesPerGB) / float64(totalBytes)

	if fillRatio > createCapacityFillRefuseRatio && !force {
		return "", fmt.Errorf(
			"capacity gate: pool %q is %.0f%% full (%dG used of %dG), over the %.0f%% refuse threshold; "+
				"free space on the pool, or pass --force to override",
			basePool, fillRatio*100, usedGB, totalGB, createCapacityFillRefuseRatio*100)
	}

	var notes []string
	if fillRatio > createCapacityFillWarnRatio {
		notes = append(notes, fmt.Sprintf(
			"pool %q is %.0f%% full (%dG used of %dG), over the %.0f%% warning threshold",
			basePool, fillRatio*100, usedGB, totalGB, createCapacityFillWarnRatio*100))
	}
	if commitRatio > createCapacityCommitWarnRatio {
		notes = append(notes, fmt.Sprintf(
			"configured labs reserve %dG + NFS reserve %dG against pool %q's %dG capacity "+
				"(%.0f%% committed, pool %.0f%% full): the pool is over-subscribed, so it holds only "+
				"while labs stay under their quotas",
			reservedGB, nfsReservedGB, basePool, totalGB, commitRatio*100, fillRatio*100))
	}
	if len(notes) == 0 {
		return "", nil
	}
	return "capacity gate WARNING: " + strings.Join(notes, "; ") + ".", nil
}

// createUnparsedVnetRefusal refuses a fresh create (the lab's resource pool
// does not exist yet) when one of the lab's vnets already exists live while
// some lab file could not be parsed. The vnet collision check cannot see a
// broken file's vnets, so the live vnet may belong to that lab, and the
// create would adopt it. A live vnet is not counted when it plausibly came
// from this lab's own earlier run, which happens when a first run failed
// after the vnet step and before the pool step. That means its zone equals
// zoneName, its tag equals the tag this lab configures for it when the zone
// takes tags (tagAllowed), its alias equals the alias this lab configures
// for it, if any, and its subnets are either empty (the subnet step follows
// the vnet step, so a partial run can leave none) or include one whose CIDR
// equals the CIDR this lab configures for the vnet. The subnet check applies
// in every zone type: a simple zone takes no tags, and every lab shares the
// default one, so without it any vnet with the same ID would pass. A failure
// to list a vnet's subnets is returned, not guessed around. Re-running create on a lab whose pool exists never reaches
// this, so finishing an existing lab is unaffected.
func createUnparsedVnetRefusal(
	ctx context.Context, ac *apiclient.APIClient, deps *cli.Deps, eff *config.Lab, zoneName string, tagAllowed bool, live cluster.ListSdnVnetsResponse,
) error {
	set, err := config.ResolveLabSet(deps.Cfg, deps.ConfigPath)
	if err != nil {
		return fmt.Errorf("resolve labs: %w", err)
	}
	if len(set.Unparsed) == 0 {
		return nil
	}
	type wanted struct {
		id, alias, cidr string
		tag             int
	}
	vnets := make([]wanted, 0, len(eff.Network.Vnets)+1)
	vnets = append(vnets, wanted{eff.Network.VnetID, eff.Network.VnetAlias, eff.Network.CIDR, eff.Network.VxlanTag})
	for _, v := range eff.Network.Vnets {
		vnets = append(vnets, wanted{v.ID, v.Alias, v.CIDR, v.Tag})
	}
	var existing []string
	for _, w := range vnets {
		if w.id == "" {
			continue
		}
		state, found, ferr := findSdnVnet(live, w.id)
		if ferr != nil {
			return fmt.Errorf("decode SDN vnet list: %w", ferr)
		}
		if !found {
			continue
		}
		ownRun := state.Zone == zoneName &&
			(!tagAllowed || w.tag == 0 || int(state.Tag) == w.tag) &&
			(w.alias == "" || state.Alias == w.alias)
		if ownRun {
			subnets, serr := createListVnetSubnets(ctx, ac, w.id, true)
			if serr != nil {
				return fmt.Errorf("check subnets of existing vnet %q: %w", w.id, serr)
			}
			if len(subnets) > 0 {
				_, hasCIDR, derr := findSdnSubnet(subnets, w.cidr)
				if derr != nil {
					return fmt.Errorf("decode SDN subnet list of vnet %q: %w", w.id, derr)
				}
				ownRun = hasCIDR
			}
		}
		if !ownRun {
			existing = append(existing, w.id)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	return fmt.Errorf(
		"lab %q: refusing to create the lab, because vnet %s already exists and these lab files could not "+
			"be parsed, so pmx cannot tell whether one of them owns it: %s; fix or remove each file "+
			"(`pmx lab config show <name>` prints its error), or give this lab a vnet ID no other lab uses, "+
			"then create again",
		eff.Name, strings.Join(existing, ", "), nfsUnparsedFileList(set.Unparsed))
}

// resourceNotFoundPattern matches PVE's "<kind> '<id>' does not exist" error
// text for one specific resource ID. Several PVE lookups (pool GET/DELETE in
// PVE::API2::Pool, storage DELETE via PVE::Storage::storage_config) signal a
// missing resource with a bare Perl `die "<kind> '$id' does not exist\n"`
// rather than raising a proper PVE::Exception with an HTTP code; the REST
// framework then surfaces that as a generic HTTP 500 whose body is just the
// die string, not the HTTP 404 pveerrors.ErrNotFound matches. Anchoring on
// both the resource kind and its exact ID (never a bare "does not exist"
// substring test) keeps an unrelated 500 — a permission denial, a locked
// config, a connection failure — from being misclassified as not-found.
func resourceNotFoundPattern(kind, id string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(kind) + ` ['"]?` + regexp.QuoteMeta(id) + `['"]? does not exist\b`)
}

// isResourceNotFound reports whether err represents kind/id not existing,
// whether PVE surfaced it as a genuine 404 (pveerrors.ErrNotFound) or — the
// shape actually observed against live PVE 9 for pool and storage lookups —
// an HTTP 500 APIError whose message or errors map names this exact
// resource as missing. See resourceNotFoundPattern for why the match is
// anchored to kind+id rather than a bare substring test.
func isResourceNotFound(err error, kind, id string) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pveerrors.ErrNotFound) {
		return true
	}

	var apiErr *pveerrors.APIError
	if !errors.As(err, &apiErr) {
		return false
	}

	pattern := resourceNotFoundPattern(kind, id)
	if pattern.MatchString(apiErr.Message) {
		return true
	}
	for _, msg := range apiErr.Errors {
		if pattern.MatchString(msg) {
			return true
		}
	}
	return false
}

// isPoolNotFound reports whether err represents poolID not existing yet, per
// isResourceNotFound.
func isPoolNotFound(err error, poolID string) bool {
	return isResourceNotFound(err, "pool", poolID)
}

// isStorageNotFound reports whether err represents storageID not existing
// yet, per isResourceNotFound.
func isStorageNotFound(err error, storageID string) bool {
	return isResourceNotFound(err, "storage", storageID)
}

// createPoolMembers returns every qemu member of poolID via GetPools
// filtered to type=qemu, tolerating more than one member (every multi-node
// lab's pool has one). found is an empty, nil-error slice both when the
// pool does not exist yet (PVE reports this as an HTTP 500 "pool '<id>' does
// not exist" body for GET /pools/{poolid}, not a 404 — see isPoolNotFound)
// and when it exists but has no qemu member.
func createPoolMembers(ctx context.Context, api *apiclient.APIClient, poolID string) ([]createPoolMember, error) {
	qemuType := "qemu"
	resp, err := api.Pools.GetPools(ctx, poolID, &pools.GetPoolsParams{Type: &qemuType})
	if err != nil {
		if isPoolNotFound(err, poolID) {
			return nil, nil
		}
		return nil, fmt.Errorf("look up VMs for pool %q: %w", poolID, err)
	}
	if resp == nil {
		return nil, nil
	}

	members := make([]createPoolMember, 0, len(resp.Members))
	for _, raw := range resp.Members {
		var m createPoolMember
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("decode member of pool %q: %w", poolID, err)
		}
		if m.Type != "qemu" || m.VMID.Int() == 0 {
			continue
		}
		members = append(members, m)
	}
	return members, nil
}

// createNextVMIDAllocator hands out a distinct VMID per call within one
// buildCreatePlan invocation (fixes M2-01: every node/QDevice target
// allocated the SAME VMID). GET /cluster/nextid is a pure function of live
// server state — the lowest currently-free VMID — and does not reserve the
// ID it returns. buildCreatePlan resolves every target's VMID during
// planning (before any target's VM actually exists, since planning never
// mutates anything), so calling ListNextid once per target, as the earlier
// implementation did, queried the SAME "lowest free VMID" answer every
// time and handed every target the identical ID; node 1's create would
// then fail "VM already exists" against node 0's already-created VM.
//
// This allocator instead queries ListNextid exactly once per buildCreatePlan
// run to establish the starting point, and pairs it with the cluster's live
// guest inventory so every ID it hands out is checked free before it is
// handed out.
//
// The free check is what makes the walk correct, and it is not optional:
// /cluster/nextid returns the lowest free VMID, NOT the base of a free RANGE.
// A cluster holding 100 and 102 answers 101, so incrementing blindly hands
// out 101, then 102 — which already exists. That is a deterministic
// collision on any cluster whose VMIDs have gaps (the normal state after
// anything is ever destroyed), not a rare race, and it surfaced as node 1's
// create failing "VM already exists" against a guest with no relation to
// this lab. Skipping IDs already present in the inventory closes it.
//
// What remains, and cannot be closed here, is the inherent cross-process
// TOCTOU race every nextid-based allocation carries: PVE does not lock the ID
// it returns, so a concurrent `pmx lab create`/`qm create` elsewhere can
// still claim one of these IDs between this command's planning phase and its
// execute phase, exactly as a single bare nextid call always could.
type createNextVMIDAllocator struct {
	ac     *apiclient.APIClient
	next   int64
	used   map[int64]bool
	primed bool
}

// createMaxVMID bounds the allocator's free-ID walk. PVE itself refuses a
// VMID above this, so a walk that reaches it has nothing left to hand out and
// must say so rather than return an ID the create call would reject.
const createMaxVMID = 999999999

// createListUsedVMIDs returns every VMID currently present in the cluster, of
// every guest type. Unlike listLiveVMs (lifecycle.go) this deliberately keeps
// lxc containers as well as qemu VMs: a container's VMID is just as taken as
// a VM's, and handing it out would fail the create just the same.
func createListUsedVMIDs(ctx context.Context, ac *apiclient.APIClient) (map[int64]bool, error) {
	typeVM := "vm"
	resp, err := ac.Cluster.ListResources(ctx, &cluster.ListResourcesParams{Type: &typeVM})
	if err != nil {
		return nil, fmt.Errorf("list cluster guests: %w", err)
	}
	used := make(map[int64]bool)
	if resp == nil {
		return used, nil
	}
	for _, raw := range *resp {
		var entry struct {
			VMID int64 `json:"vmid"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("decode cluster guest entry: %w", err)
		}
		if entry.VMID > 0 {
			used[entry.VMID] = true
		}
	}
	return used, nil
}

// allocate returns the next VMID that is free both in the cluster's live
// guest inventory and against every ID this allocator has already handed out
// in the same run. GET /cluster/nextid and the inventory are each queried
// once, on the first call.
func (a *createNextVMIDAllocator) allocate(ctx context.Context) (int64, error) {
	if !a.primed {
		nextRaw, nerr := a.ac.Cluster.ListNextid(ctx, &cluster.ListNextidParams{})
		if nerr != nil {
			return 0, fmt.Errorf("allocate next VMID: %w", nerr)
		}
		if nextRaw == nil {
			return 0, fmt.Errorf("allocate next VMID: empty response")
		}
		id, derr := createDecodeNextID(*nextRaw)
		if derr != nil {
			return 0, derr
		}
		used, uerr := createListUsedVMIDs(ctx, a.ac)
		if uerr != nil {
			return 0, fmt.Errorf("allocate next VMID: %w", uerr)
		}
		a.next = id
		a.used = used
		a.primed = true
	}

	for a.used[a.next] {
		a.next++
		if a.next > createMaxVMID {
			return 0, fmt.Errorf("allocate next VMID: no free VMID at or below %d", createMaxVMID)
		}
	}

	id := a.next
	// Marking it used covers this run's own later calls even though the guest
	// does not exist yet: planning resolves every target's VMID before any of
	// them is created.
	a.used[id] = true
	a.next++
	return id, nil
}

// createFindExistingTarget locates the already-existing VM (if any) for one
// create target — a specific node index or the QDevice — first by
// classifying every pool member's live name against the target's role
// (multi-VM-aware), then, when the pool itself does not exist yet or has no
// matching member (e.g. this lab's first-ever create run, before its pool
// has any member), falling back to a name match against qemus on node.
// Node index 0 additionally matches the legacy bare "lab-<labName>" name in
// the fallback, back-compat for a lab created before topology.nodes
// existed.
func createFindExistingTarget(
	members []createPoolMember, qemus *nodes.ListQemuResponse, node, labName, vmName string, isQdevice bool, index int,
) (vmid int64, vmNode string, found bool, err error) {
	for _, m := range members {
		mIsQ, mIdx, ok := classifyLabVMName(m.Name, labName)
		if !ok || mIsQ != isQdevice {
			continue
		}
		if !isQdevice && mIdx != index {
			continue
		}
		return m.VMID.Int(), m.Node, true, nil
	}

	if id, ok, ferr := createFindQemuByName(qemus, vmName); ferr != nil {
		return 0, "", false, ferr
	} else if ok {
		return id, node, true, nil
	}

	if !isQdevice && index == 0 {
		if id, ok, ferr := createFindQemuByName(qemus, legacyLabVMName(labName)); ferr != nil {
			return 0, "", false, ferr
		} else if ok {
			return id, node, true, nil
		}
	}

	return 0, "", false, nil
}

// createTargetSpec describes one `pmx lab create` target: a specific node
// index, or the QDevice.
type createTargetSpec struct {
	label     string // "0".."4" or "q"
	vmName    string
	isQdevice bool
	index     int // valid only when !isQdevice
	cloneFrom string
	compute   config.LabCompute
	storage   config.LabStorage
}

// createZfsDatasetProbeArgs builds the remote argv (after the ssh
// destination) that checks whether dataset already exists: "zfs list" of
// exactly that name, "-H" for script-friendly (unheadered, tab-separated)
// output. A nonzero exit means PVE will find no such dataset either.
func createZfsDatasetProbeArgs(dataset string) []string {
	return []string{"zfs", "list", "-H", "-o", "name", dataset}
}

// createZfsDatasetCreateArgs builds the remote argv (after the ssh
// destination) that creates dataset: "-p" creates any missing parent
// datasets (e.g. "tank/labs" ahead of "tank/labs/wayne"), matching the
// historical lab-provisioning script this step supersedes. A positive
// refquotaGB contributes one "-o" per labDatasetQuotaProps entry (both
// quota and refquota; see that function for why refquota alone bounds
// nothing). A lab that leaves storage.refquota_gb unset gets a dataset with
// no cap enforced at creation time (an operator can still set one later via
// `pmx lab quota set`).
func createZfsDatasetCreateArgs(dataset string, refquotaGB int) []string {
	args := []string{"zfs", "create", "-p"}
	if refquotaGB > 0 {
		for _, prop := range labDatasetQuotaProps(refquotaGB) {
			args = append(args, "-o", prop)
		}
	}
	return append(args, dataset)
}

// createDatasetSSHFlags resolves the ssh connection flags (user/port/
// identity) used to reach the dataset-ensure step's ssh target: the same
// root/22-default-with-context-override precedence runQuotaSet (quota.go)
// uses for its own "zfs set refquota" call — the operator's ssh key/user
// material lives on the pmx context (deps.Ctx.SSH), same as every other lab
// verb that shells out. The context's ssh.jump rides along, so a node that is
// not directly routable from where pmx runs is reached through the same
// bastion the API connection and the lab guest commands use. Callers must
// check deps.Ctx != nil first; this function dereferences it unconditionally.
func createDatasetSSHFlags(deps *cli.Deps) sshcmd.Flags {
	f := sshcmd.Flags{User: "root", Port: 22}
	if deps.Ctx.SSH.User != "" {
		f.User = deps.Ctx.SSH.User
	}
	if deps.Ctx.SSH.Port != 0 {
		f.Port = deps.Ctx.SSH.Port
	}
	if deps.Ctx.SSH.Identity != "" {
		f.Identity = deps.Ctx.SSH.Identity
	}
	f.Jump = contextSSHJump(deps)
	f.NoJump = f.Jump == ""
	return f
}

// createDatasetSSHHost resolves the ssh destination HOST for the dataset-
// ensure step: the target PVE node's own address (via nodeaddr.Resolve
// against GET /cluster/status — the exact mechanism `pmx pve node ssh`
// uses, internal/cli/node/ssh.go's resolveHost), NOT deps.Ctx.Host.
//
// deps.Ctx.Host is the pmx CONTEXT's own configured host (the target quota set
// and destroy --purge-dataset once used too), which on a multi-node outer fleet cluster is only the cluster's
// API entrypoint — a different machine from the node a lab's VMs (and its
// ZFS pool) actually live on. A live run confirmed this the hard way:
// deps.Ctx.Host ("pve-0.taile80fe.ts.net") was not even ssh-reachable from
// the operator's machine, while the target node's own resolved address
// worked and returned a clean "dataset does not exist" (exit 1). node is
// buildCreatePlan's own node parameter — the same node every VM/QDevice
// target in this plan is created on — so the dataset is always probed and
// created on the machine that will actually host it.
func createDatasetSSHHost(ctx context.Context, ac *apiclient.APIClient, node string, log *slog.Logger) (string, error) {
	host, err := nodeaddr.Resolve(ctx, ac.Cluster, node, log)
	if err != nil {
		return "", fmt.Errorf("resolve ssh address for node %q: %w", node, err)
	}
	return host, nil
}

// createDatasetSSHArgs builds the full ssh argv (connection flags +
// "user@host" destination + remoteCmd) for reaching host using f
// (createDatasetSSHFlags's result). The remote command, if any, is appended
// by the caller via remoteCmd.
func createDatasetSSHArgs(f sshcmd.Flags, host string, remoteCmd []string) []string {
	argv := sshcmd.BaseArgs(&f, host)
	return append(argv, remoteCmd...)
}

// sshTransportExitCode is the exit status ssh(1) itself uses when it could
// not establish or maintain the connection (refused, host unreachable, auth
// failure, ...) — distinct from a REMOTE command's own nonzero exit, which
// ssh passes through verbatim. "zfs list" against a missing dataset exits 1
// (a remote-command result); ssh exits 255 when it never got far enough to
// run any remote command at all. See ssh_config(5)/ssh(1): "ssh exits with
// the exit status of the remote command or with 255 if an error occurred."
const sshTransportExitCode = 255

// createZfsDatasetExists probes whether dataset already exists on host by
// running "zfs list -H -o name <dataset>" over ssh via deps.Runner — the
// same exec seam runQuotaSet uses, so tests substitute exec.Fake() the same
// way. The three outcomes are NOT collapsed into a single "nonzero exit ->
// absent" reading (the earlier revision of this step did that, and a live
// run showed why it is wrong: it silently misread an unreachable ssh target
// as "dataset absent" and proceeded to a "zfs create" that failed the exact
// same way, with no visible error):
//
//   - exit 0: dataset exists -> (true, nil).
//   - ssh's own transport exit code (255, sshTransportExitCode): ssh never
//     reached the remote shell at all (refused, unreachable, auth failure,
//     ...) -> (false, error) carrying dataset, ssh destination, exit code,
//     and stderr, so the caller aborts the whole plan instead of silently
//     treating a broken connection as "go ahead and create it".
//   - any other nonzero exit (e.g. zfs list's own exit 1 for "dataset does
//     not exist", or any other code returned by a remote command that DID
//     run): the remote host was reached and zfs itself reported absence ->
//     (false, nil).
//
// A process that could not even be started (no *exec.ExitError at all,
// e.g. the local ssh binary missing) is treated the same as a transport
// failure, not "absent" — exec.ExitCodeOf returns -1 for that case, folded
// into the same branch as the explicit 255 check below.
func createZfsDatasetExists(deps *cli.Deps, host, dataset string) (bool, error) {
	f := createDatasetSSHFlags(deps)
	argv := createDatasetSSHArgs(f, host, createZfsDatasetProbeArgs(dataset))

	var stdout, stderr bytes.Buffer
	err := deps.Runner.Run("ssh", argv, nil, nil, &stdout, &stderr)
	if err == nil {
		return true, nil
	}

	code := exec.ExitCodeOf(err)
	if code != sshTransportExitCode && code > 0 {
		// The remote host was reached and ran "zfs list"; its own nonzero
		// exit (1 for "no such dataset", possibly another code for a
		// different zfs-level failure) means "does not exist".
		return false, nil
	}

	wrapped := fmt.Errorf(
		"probe zfs dataset %q via ssh %s@%s: transport failure (exit %d): %w (stderr: %s)",
		dataset, f.User, host, code, err, strings.TrimSpace(stderr.String()))
	return false, exec.NewCapturedError(wrapped)
}

// createZfsDatasetEnsure runs "zfs create -p [-o refquota=<N>G] <dataset>"
// over ssh against host via deps.Runner. Called only when
// createZfsDatasetExists has already reported dataset absent (buildCreatePlan
// wires this as a createStep's apply, itself only reachable when the step
// was not skipped), so this never races an already-existing dataset under
// normal operation; "zfs create" without "-f" still fails loudly against an
// already-existing leaf dataset if that assumption is ever wrong (e.g. a
// concurrent creation from elsewhere), rather than silently doing nothing.
// On failure, the returned error carries the dataset path, ssh destination,
// exit code, and captured stderr — a live run against an unreachable host
// otherwise printed nothing at all, leaving the operator with no signal.
func createZfsDatasetEnsure(deps *cli.Deps, host, dataset string, refquotaGB int) error {
	f := createDatasetSSHFlags(deps)
	argv := createDatasetSSHArgs(f, host, createZfsDatasetCreateArgs(dataset, refquotaGB))

	var stdout, stderr bytes.Buffer
	if err := deps.Runner.Run("ssh", argv, nil, nil, &stdout, &stderr); err != nil {
		wrapped := fmt.Errorf(
			"create zfs dataset %q via ssh %s@%s (exit %d): %w (stderr: %s)",
			dataset, f.User, host, exec.ExitCodeOf(err), err, strings.TrimSpace(stderr.String()))
		return exec.NewCapturedError(wrapped)
	}
	return nil
}

// labVnetIDRefusal refuses a lab whose primary vnet ID is empty, which is what
// the config loader leaves for a lab whose name derives none, so that one such
// lab does not stop every other lab from loading. It names the lab and the
// network.vnet_id key that fixes it. The verbs that create the lab's vnet call
// it before changing anything.
func labVnetIDRefusal(name, vnetID string) error {
	if vnetID != "" {
		return nil
	}
	return fmt.Errorf(
		"lab %q has no vnet ID, because none can be derived from its name; "+
			"set network.vnet_id in its definition (%s), or write the definition again with "+
			"`pmx lab config add %s --vnet-id <id>`", name, config.VnetIDRule, name)
}

// createDatasetCheck tells buildCreatePlan how to treat the ssh target of the
// lab's ZFS dataset. verb is the command building the plan ("lab create" or
// "lab scale"), and it names that command in a refusal. verified says the
// caller already proved the target is the API's node before its own first
// change, so the plan build must not repeat the proof.
type createDatasetCheck struct {
	verb     string
	verified bool
	// skipVnetRefusal skips createUnparsedVnetRefusal. lab scale sets it,
	// because the lab it grows already exists and scale must never be
	// refused partway through.
	skipVnetRefusal bool
}

// buildCreatePlan queries live PVE state for every resource `pmx lab create`
// composes (SDN zone/vnet/subnet, storage, pool, and one VM per configured
// node plus, when applicable, the QDevice) and returns the full ordered plan
// of steps needed to reach the desired state, marking any already-satisfied
// step as skipped, keeping create idempotent. No mutating API call is made
// by this function; it only performs GETs plus, for each not-yet-existing
// target, a GET /cluster/nextid VMID allocation when dryRun is false (also
// non-mutating, but still skipped in dry-run: a not-yet-created target's
// preview shows the "<vmid>" placeholder rather than reserving a real one it
// may never use).
//
// As soon as a target's VMID becomes known, whether from an already-existing
// VM found on node or from a freshly allocated next-id, it is peppi-guarded
// immediately, before any step in the returned plan is executed, so a
// protected VMID always aborts the whole command rather than only that
// target's step.
//
// Before any node/QDevice VM step is added, createCapacityGate runs; a
// refusal aborts here (returning an error) before any VMID is allocated for
// any target, so a lab over the pool-fill refuse threshold never even
// reserves VMIDs it will not use.
//
// check says which verb is building the plan, so a refusal names it, and
// whether that verb already proved the dataset's ssh target before its first
// change (createDatasetCheck).
//
// stderr receives the capacity gate's notes about lab files it could not
// count. A caller that has already run the gate itself passes io.Discard so
// each note prints once.
func buildCreatePlan(
	ctx context.Context, deps *cli.Deps, eff *config.Lab, node, cloneFrom, qdeviceCloneFrom string, start, dryRun, force bool,
	check createDatasetCheck, stderr io.Writer,
) (*createPlan, error) {
	ac := deps.API
	plan := &createPlan{
		node: node, labName: eff.Name, storageID: storageID(eff),
	}

	zoneName := labZoneName(eff.Network)

	// 1. SDN zone (config-resolved, defaulting to "labs"/"simple" — decision
	// D4). The create spec (Peers/Nodes/MTU) is built by labZoneCreateParams
	// (net.go), the same helper `pmx lab net apply`'s ensureLabSdnZone uses,
	// so the two verbs can never provision the zone with diverging
	// parameters.
	zones, err := ac.Cluster.ListSdnZones(ctx, &cluster.ListSdnZonesParams{})
	if err != nil {
		return nil, fmt.Errorf("list SDN zones: %w", err)
	}
	existingZone, zoneExists, err := findSdnZone(*zones, zoneName)
	if err != nil {
		return nil, fmt.Errorf("decode SDN zone list: %w", err)
	}
	// zoneType is the zone's resolved plugin type: the live type when it
	// already exists, else labZoneType(eff.Network) — the type step 1 below
	// creates it as. tagAllowed (sdnZoneAllowsVnetTag, net.go) gates every
	// vnet-create/update Tag param this plan builds (steps 2 and 3b) the same
	// way ensureLabSdnVnets gates `pmx lab net apply`'s: a "simple"-type zone
	// rejects the tag parameter outright, so it must never be sent for any
	// vnet in that zone, primary or extra.
	zoneType := labZoneType(eff.Network)
	if zoneExists {
		zoneType = existingZone.Type
	} else if err := labZoneCreateIssue(eff.Name, eff.Network); err != nil {
		// pmx is about to create this zone (the dry run builds the same
		// plan), and PVE would only refuse it when the create step runs, after
		// earlier steps. An existing zone is accepted as it is.
		return nil, err
	}
	tagAllowed := sdnZoneAllowsVnetTag(zoneType)
	plan.steps = append(plan.steps, createStep{
		desc:       fmt.Sprintf("sdn zone %q (%s)", zoneName, labZoneType(eff.Network)),
		skip:       zoneExists,
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			return ac.Cluster.CreateSdnZones(ctx, labZoneCreateParams(eff.Network, node, int64(eff.Network.MTU)))
		},
	})

	// 2. SDN vnet (per-lab). Existence is decided via findSdnVnet (net.go),
	// the same helper `pmx lab net apply` uses to reconcile the same vnet,
	// so the two verbs always agree on which live vnet corresponds to this
	// lab's vnet ID.
	vnets, err := ac.Cluster.ListSdnVnets(ctx, &cluster.ListSdnVnetsParams{})
	if err != nil {
		return nil, fmt.Errorf("list SDN vnets: %w", err)
	}
	_, vnetExists, err := findSdnVnet(*vnets, eff.Network.VnetID)
	if err != nil {
		return nil, fmt.Errorf("decode SDN vnet list: %w", err)
	}
	plan.steps = append(plan.steps, createStep{
		desc:       sdnVnetDesc(eff.Network.VnetID, zoneName, eff.Network.VxlanTag, tagAllowed),
		skip:       vnetExists,
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			params := &cluster.CreateSdnVnetsParams{
				Vnet: eff.Network.VnetID,
				Zone: zoneName,
			}
			if tagAllowed && eff.Network.VxlanTag != 0 {
				params.Tag = new(int64(eff.Network.VxlanTag))
			}
			if eff.Network.VnetAlias != "" {
				params.Alias = new(eff.Network.VnetAlias)
			}
			return ac.Cluster.CreateSdnVnets(ctx, params)
		},
	})

	// 3. SDN subnet (per-lab vnet's CIDR + mgmt gateway). Existence is
	// decided via findSdnSubnet (net.go), the same helper `pmx lab net
	// apply` uses to reconcile the same subnet: it matches on the Cidr
	// field, not the PVE-assigned Subnet identifier those two fields carry
	// separately (see sdnSubnetState), so create and net apply always agree
	// on which live subnet corresponds to this lab's CIDR.
	//
	// The listing is skipped when the vnet itself does not exist yet. PVE
	// refuses that call outright ("sdn vnet 'x' does not exist") rather than
	// returning an empty list, and asking anyway is what stopped `pmx lab
	// create --dry-run` from previewing a lab that had never been created:
	// the one case the preview exists for. A vnet that is absent has no
	// subnets, so step 3 and step 3a below both plan a create.
	subnets, err := createListVnetSubnets(ctx, ac, eff.Network.VnetID, vnetExists)
	if err != nil {
		return nil, err
	}
	existing4, subnetExists, err := findSdnSubnet(subnets, eff.Network.CIDR)
	if err != nil {
		return nil, fmt.Errorf("decode subnet list for vnet %q: %w", eff.Network.VnetID, err)
	}
	snat := eff.Network.EffectiveSnat()
	desc4 := fmt.Sprintf("sdn subnet %q on vnet %q", eff.Network.CIDR, eff.Network.VnetID)
	if snat {
		desc4 += " with snat"
	}
	plan.steps = append(plan.steps, createStep{
		desc: desc4,
		// A subnet that exists but still lacks the requested snat flag is
		// not "already ensured": the apply below is what sets it, which is
		// how re-running create or `lab net apply` turns SNAT on for a lab
		// built before the flag defaulted on.
		skip:       createSubnetSkip(subnetExists, snat, existing4),
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			if subnetExists {
				return ensureLabSdnSubnetOn(ctx, ac, eff.Network.VnetID, eff.Network.CIDR, eff.Network.Mgmt.Gateway, snat)
			}
			params := &cluster.CreateSdnVnetsSubnetsParams{Subnet: eff.Network.CIDR, Type: createSubnetType}
			if eff.Network.Mgmt.Gateway != "" {
				params.Gateway = new(eff.Network.Mgmt.Gateway)
			}
			if snat {
				params.Snat = new(true)
			}
			return ac.Cluster.CreateSdnVnetsSubnets(ctx, eff.Network.VnetID, params)
		},
	})

	// 3a. IPv6 subnet on the primary vnet (default on; network.ipv6: false
	// opts out): the lab's whole IPv6 block (network.cidr6 or the derived
	// ULA /48 — labPrimaryV6Subnet, net.go), gatewayed at the management
	// /64's ::1, mirroring step 3's IPv4 shape (whole network.cidr, mgmt
	// gateway). Ensured via net.go's ensureLabSdnSubnetOn — the same body
	// `pmx lab net apply` reconciles the same subnet through — and probed
	// for existence with the same findSdnSubnet helper against the subnet
	// list step 3 already fetched, so the two verbs always agree.
	primaryCIDR6, primaryGw6, err := labPrimaryV6Subnet(eff.Network)
	if err != nil {
		return nil, err
	}
	if primaryCIDR6 != "" {
		existing6, subnet6Exists, serr := findSdnSubnet(subnets, primaryCIDR6)
		if serr != nil {
			return nil, fmt.Errorf("decode subnet list for vnet %q: %w", eff.Network.VnetID, serr)
		}
		snat6 := eff.Network.Snat6
		desc6 := fmt.Sprintf("sdn subnet %q (ipv6) on vnet %q", primaryCIDR6, eff.Network.VnetID)
		if snat6 {
			desc6 += " with snat"
		}
		plan.steps = append(plan.steps, createStep{
			desc: desc6,
			// A subnet that exists but still lacks the requested snat flag
			// is not "already ensured": the apply below is what sets it.
			skip:       createSubnetSkip(subnet6Exists, snat6, existing6),
			skipReason: "already exists",
			apply: func(ctx context.Context) error {
				return ensureLabSdnSubnetOn(ctx, ac, eff.Network.VnetID, primaryCIDR6, primaryGw6, snat6)
			},
		})
	}

	// 3b. Additional outer SDN vnets/subnets (network.vnets[], multi-AZ
	// topology plan §1/§2): one step per entry, ensured via net.go's
	// vnet-agnostic ensureLabSdnVnetSubnet — the same helper `pmx lab net
	// apply` uses to reconcile the primary vnet, so the two verbs can never
	// provision an extra vnet with diverging Zone/Tag/Alias/CIDR/Gateway
	// values. A vnet with an empty CIDR (a pure L2 passthrough vnet, e.g. a
	// workload vnet) has no subnet sub-step: its step is skipped whenever
	// the vnet alone already exists, matching ensureLabSdnVnetSubnet's own
	// skip-if-cidr-empty rule. The vnets list already fetched for the
	// primary vnet's existence check (above) is reused here rather than
	// re-listing per entry; only the subnet lookup needs its own call, one
	// per vnet that declares a CIDR.
	for i, v := range eff.Network.Vnets {
		_, extraVnetExists, verr := findSdnVnet(*vnets, v.ID)
		if verr != nil {
			return nil, fmt.Errorf("decode SDN vnet list: %w", verr)
		}
		// The vnet's IPv6 subnet (carved /64 or cidr6 override; "" when the
		// lab opted out or the vnet is pure L2) rides the same
		// ensureLabSdnVnetSubnet call and the same existence probing as the
		// IPv4 one, so the step is only skipped when everything the apply
		// would ensure — vnet, v4 subnet, AND v6 subnet — already exists.
		cidr6, gw6, verr := labVnetV6Subnet(eff.Network, i)
		if verr != nil {
			return nil, verr
		}
		extraSubnetExists := v.CIDR == ""
		extraSubnet6Exists := cidr6 == ""
		if v.CIDR != "" {
			// Same skip-when-absent rule as the primary vnet above: an extra
			// vnet this run would create has no subnets to list, and PVE
			// refuses the call rather than answering with an empty list.
			extraSubnets, serr := createListVnetSubnets(ctx, ac, v.ID, extraVnetExists)
			if serr != nil {
				return nil, serr
			}
			var existing4 sdnSubnetState
			existing4, extraSubnetExists, serr = findSdnSubnet(extraSubnets, v.CIDR)
			if serr != nil {
				return nil, fmt.Errorf("decode subnet list for vnet %q: %w", v.ID, serr)
			}
			// Same snat-drift rule as the primary vnet's IPv4 subnet above.
			extraSubnetExists = createSubnetSkip(extraSubnetExists, snat, existing4)
			if cidr6 != "" {
				var existing6 sdnSubnetState
				existing6, extraSubnet6Exists, serr = findSdnSubnet(extraSubnets, cidr6)
				if serr != nil {
					return nil, fmt.Errorf("decode subnet list for vnet %q: %w", v.ID, serr)
				}
				// Same snat-drift rule as the primary vnet's subnet above.
				extraSubnet6Exists = createSubnetSkip(extraSubnet6Exists, eff.Network.Snat6, existing6)
			}
		}

		desc := sdnVnetDesc(v.ID, zoneName, v.Tag, tagAllowed)
		switch {
		case v.CIDR != "" && cidr6 != "" && (snat || eff.Network.Snat6):
			desc = fmt.Sprintf("%s + subnets %q, %q (snat)", desc, v.CIDR, cidr6)
		case v.CIDR != "" && snat:
			desc = fmt.Sprintf("%s + subnet %q (snat)", desc, v.CIDR)
		case v.CIDR != "" && cidr6 != "":
			desc = fmt.Sprintf("%s + subnets %q, %q", desc, v.CIDR, cidr6)
		case v.CIDR != "":
			desc = fmt.Sprintf("%s + subnet %q", desc, v.CIDR)
		}
		plan.steps = append(plan.steps, createStep{
			desc:       desc,
			skip:       extraVnetExists && extraSubnetExists && extraSubnet6Exists,
			skipReason: "already exists",
			apply: func(ctx context.Context) error {
				return ensureLabSdnVnetSubnet(
					ctx, ac, zoneName, v.ID, v.Alias, v.Tag, v.CIDR, v.Gateway, cidr6, gw6, tagAllowed, snat, eff.Network.Snat6)
			},
		})
	}

	// 4. ZFS dataset backing the storage step below. PVE's storage-create API
	// (step 5) accepts a "pool" dataset path that does not exist yet with no
	// complaint of its own — there is no PVE API for ZFS dataset operations at
	// all (quota.go's doc comment) — so without this step, qmcreate later
	// fails deep inside disk allocation with a raw "zfs error: cannot open
	// '<dataset>': dataset does not exist" the first time it tries to
	// allocate a disk on that storage. Every lab's storage is a zfspool
	// rooted at zfsBasePool(eff) (config.LabStorage has no other storage kind
	// today), so this step always applies. --dry-run never reaches ssh at
	// all here (unlike the PVE-API-backed existence checks above, which
	// --dry-run already depends on to render an accurate preview): a preview
	// should not carry a live ssh round trip as a hard dependency, so its
	// existence is reported as "verified at apply time" instead of probed.
	//
	// The ssh target is node's OWN resolved address (createDatasetSSHHost,
	// via nodeaddr.Resolve against GET /cluster/status — the exact mechanism
	// `pmx pve node ssh` uses), never deps.Ctx.Host: on a multi-node outer
	// fleet cluster, deps.Ctx.Host is only the cluster's API entrypoint,
	// which is not necessarily reachable at all and is not necessarily the
	// machine hosting this lab's ZFS pool — node is. The connection
	// credentials (user/port/identity) still come from deps.Ctx.SSH, same as
	// runQuotaSet (quota.go). Both the probe and the create call go through
	// deps.Runner — the same exec seam runQuotaSet uses, so tests substitute
	// exec.Fake() the same way. deps.Ctx or deps.Runner is nil only when a
	// caller builds *cli.Deps directly, bypassing PersistentPreRunE (e.g.
	// this package's own unit tests that never exercise ssh);
	// persistentPreRunE (root.go) always resolves deps.Ctx and sets
	// deps.Runner to exec.Real() before any lab verb's RunE runs, so that
	// branch is never taken on a real `pmx lab create`/`pmx lab scale`
	// invocation.
	//
	// A transport-level ssh failure (exit 255, or no process launched at
	// all) reaching the probe aborts the whole plan build with a loud error
	// naming the dataset, ssh destination, exit code, and stderr — it is
	// NEVER read as "dataset absent" (a live run against an unreachable ctx
	// host once did exactly that, silently proceeding to a "zfs create" that
	// failed the same way with no visible error at all). Only a REMOTE
	// command's own nonzero exit (the host was reached; zfs itself reported
	// no such dataset) is read as absent; see createZfsDatasetExists.
	dataset := zfsDatasetPath(eff)
	refquotaGB := eff.Storage.RefquotaGB
	datasetDesc := fmt.Sprintf("zfs dataset %q", dataset)
	var datasetStep createStep
	switch {
	case deps.Ctx == nil || deps.Runner == nil:
		datasetStep = createStep{
			desc: datasetDesc, skip: true,
			skipReason: "no active ssh context/runner to verify",
		}
	case dryRun:
		datasetStep = createStep{desc: datasetDesc + " (verified at apply time, not previewed)"}
	default:
		if !check.verified {
			if perr := labDatasetProxyRefusal(deps, check.verb); perr != nil {
				return nil, perr
			}
		}
		datasetHost, herr := createDatasetSSHHost(ctx, ac, node, deps.Log)
		if herr != nil {
			return nil, herr
		}
		// Prove the ssh target is the node the API described before the first
		// ssh command reaches it, so neither the probe below nor the zfs create
		// can land on another cluster's machine that shares the address. This
		// runs while the plan is still being built, before any step applies.
		// A verb that already ran the same proof before its own first change
		// (lab scale, see scaleDatasetPreflight) skips it here, so the target
		// is checked once per run.
		if !check.verified {
			if verr := verifyLabDatasetTarget(
				ctx, deps, check.verb, node, createDatasetSSHFlags(deps), datasetHost); verr != nil {
				return nil, fmt.Errorf("%w; %s had not applied any step (SDN, storage, pool, or VM) "+
					"when it stopped, so there is nothing to undo", verr, check.verb)
			}
		}
		exists, perr := createZfsDatasetExists(deps, datasetHost, dataset)
		if perr != nil {
			return nil, perr
		}
		if exists {
			datasetStep = createStep{desc: datasetDesc, skip: true, skipReason: "already exists"}
		} else {
			datasetStep = createStep{
				desc: datasetDesc,
				apply: func(context.Context) error {
					return createZfsDatasetEnsure(deps, datasetHost, dataset, refquotaGB)
				},
			}
		}
	}
	plan.steps = append(plan.steps, datasetStep)

	// 5. Storage (per-lab zfspool, shared by every node's disks).
	storages, err := ac.ClusterStorage.ListStorage(ctx, &clusterstorage.ListStorageParams{})
	if err != nil {
		return nil, fmt.Errorf("list storage: %w", err)
	}
	storageExists, err := createFindEntry(storages, func(e createStorageEntry) bool { return e.Storage == plan.storageID })
	if err != nil {
		return nil, fmt.Errorf("decode storage list: %w", err)
	}
	plan.steps = append(plan.steps, createStep{
		desc:       fmt.Sprintf("storage %q (zfspool %s)", plan.storageID, zfsDatasetPath(eff)),
		skip:       storageExists,
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			params := &clusterstorage.CreateStorageParams{
				Storage: plan.storageID,
				Type:    "zfspool",
				Pool:    new(zfsDatasetPath(eff)),
				Content: new("images,rootdir"),
				// Sparse is what makes every zvol PVE allocates here thin.
				// PVE's zfspool driver defaults sparse OFF, which gives each
				// disk a refreservation equal to its whole volsize: the disk
				// consumes its full declared size against the pool the moment
				// it is created, before a single byte is written. A
				// three-node nested-Ceph lab reserves over a terabyte that
				// way to hold a few gigabytes of real data, and the pool
				// fills with reservations for data that does not exist.
				Sparse: new(true),
			}
			_, err := ac.ClusterStorage.CreateStorage(ctx, params)
			return err
		},
	})

	// 6. Resource pool. poolID falls back to "lab-<name>" when access.pool is
	// unset, the same labPoolID convention destroy/lifecycle/access grant use,
	// so a lab that omits access.pool resolves to the identical pool
	// everywhere rather than an empty pool here alone.
	poolID := labPoolID(eff)
	poolsResp, err := ac.Pools.ListPools(ctx, &pools.ListPoolsParams{})
	if err != nil {
		return nil, fmt.Errorf("list pools: %w", err)
	}
	poolExists, err := createFindEntry(poolsResp, func(e createPoolEntry) bool { return e.Poolid == poolID })
	if err != nil {
		return nil, fmt.Errorf("decode pool list: %w", err)
	}
	if !poolExists && !check.skipVnetRefusal {
		if rerr := createUnparsedVnetRefusal(ctx, ac, deps, eff, zoneName, tagAllowed, *vnets); rerr != nil {
			return nil, rerr
		}
	}
	plan.steps = append(plan.steps, createStep{
		desc:       fmt.Sprintf("resource pool %q", poolID),
		skip:       poolExists,
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			params := &pools.CreatePoolsParams{
				Poolid:  poolID,
				Comment: new(fmt.Sprintf("Lab %q resource pool", eff.Name)),
			}
			return ac.Pools.CreatePools(ctx, params)
		},
	})

	// 7. Capacity gate: before reserving any VMID for any node/QDevice
	// target, check the aggregate lab refquota reservation against the
	// shared pool's live size (multi-node lab plan §3.4). A refusal aborts
	// here; a warning is carried through to the rendered summary.
	capNote, capErr := createCapacityGate(ctx, deps, eff, node, force, stderr)
	if capErr != nil {
		return nil, capErr
	}
	plan.capacityWarning = capNote

	// 8. One VM per configured node, plus the QDevice when the lab's
	// topology calls for one. Existing VMs are located once via pool
	// membership (multi-VM-aware) and once via a name-match fallback on
	// node, shared across every target's lookup.
	members, err := createPoolMembers(ctx, ac, poolID)
	if err != nil {
		return nil, err
	}
	qemus, err := ac.Nodes.ListQemu(ctx, node, &nodes.ListQemuParams{})
	if err != nil {
		return nil, fmt.Errorf("list VMs on node %q: %w", node, err)
	}

	numNodes := config.EffectiveTopologyNodes(eff.Topology)
	specs := make([]createTargetSpec, 0, numNodes+1)
	for i := range numNodes {
		compute, storage := config.EffectiveNodeSizing(eff, i)
		specs = append(specs, createTargetSpec{
			label:     strconv.Itoa(i),
			vmName:    labNodeVMName(eff.Name, i),
			isQdevice: false,
			index:     i,
			cloneFrom: cloneFrom,
			compute:   compute,
			storage:   storage,
		})
	}
	if config.QdeviceRequired(eff.Topology) {
		specs = append(specs, createTargetSpec{
			label:     "q",
			vmName:    labQdeviceVMName(eff.Name),
			isQdevice: true,
			cloneFrom: qdeviceCloneFrom,
		})
	}

	// One allocator per buildCreatePlan run, shared across every target: see
	// createNextVMIDAllocator's doc comment (M2-01) for why a fresh
	// ListNextid call per target would hand every target the same VMID.
	vmidAllocator := &createNextVMIDAllocator{ac: ac}

	for _, spec := range specs {
		np, err := planCreateTarget(ctx, deps, plan, eff, poolID, node, spec, members, qemus, vmidAllocator, start, dryRun)
		if err != nil {
			return nil, err
		}
		plan.nodePlans = append(plan.nodePlans, np)
	}

	return plan, nil
}

// planCreateTarget composes the plan step(s) for one create target — a
// specific node index or the QDevice — appending them to plan.steps in
// order: locate its existing VM (createFindExistingTarget), allocate a
// fresh, distinct VMID from vmidAllocator when none exists (skipped under
// dryRun, in which case the step renders the "<vmid>" placeholder;
// vmidAllocator — shared across every target in one buildCreatePlan run —
// is what keeps this VMID distinct from every other target's, see
// createNextVMIDAllocator), peppi-guard the resolved VMID immediately
// (before any step in the plan executes, matching buildCreatePlan's
// existing contract), guard a clone source VMID the same way, and append
// the VM-create step plus, when start is set, a start+agent-ping step
// targeting the VM's own live node (which may differ from node when an
// already-existing VM was found elsewhere via pool membership).
func planCreateTarget(
	ctx context.Context, deps *cli.Deps, plan *createPlan, eff *config.Lab, poolID, node string,
	spec createTargetSpec, members []createPoolMember, qemus *nodes.ListQemuResponse,
	vmidAllocator *createNextVMIDAllocator, start, dryRun bool,
) (createNodePlan, error) {
	ac := deps.API

	existingVMID, existingNode, vmExists, err := createFindExistingTarget(
		members, qemus, node, eff.Name, spec.vmName, spec.isQdevice, spec.index)
	if err != nil {
		return createNodePlan{}, fmt.Errorf("locate existing VM for %s: %w", spec.label, err)
	}

	vmNode := node
	if vmExists {
		vmNode = existingNode
	}

	var vmid int64
	vmidKnown := vmExists
	switch {
	case vmExists:
		vmid = existingVMID
	case dryRun:
		// Not yet created and previewing only: do not reserve a real VMID.
	default:
		vmid, err = vmidAllocator.allocate(ctx)
		if err != nil {
			return createNodePlan{}, fmt.Errorf("allocate next VMID for %s: %w", spec.label, err)
		}
		vmidKnown = true
	}

	// VMID 0 (unresolved, dry-run-only preview) never matches a protected
	// peppi VMID, so guarding unconditionally here is always safe.
	vmTarget := peppi.Target{
		VMID:  int(vmid),
		Names: []string{eff.Network.VnetID, poolID, plan.storageID, eff.DNS.Zone, eff.Name},
	}
	if err := peppi.Guard(vmTarget); err != nil {
		return createNodePlan{}, err
	}

	if spec.cloneFrom != "" {
		sourceVMID, cerr := strconv.ParseInt(spec.cloneFrom, 10, 64)
		if cerr != nil {
			return createNodePlan{}, fmt.Errorf(
				"invalid clone source %q for %s: expected a numeric VMID: %w", spec.cloneFrom, spec.label, cerr)
		}
		sourceTarget := peppi.Target{VMID: int(sourceVMID)}
		sourceName, sourceFound, nerr := createFindQemuNameByVMID(qemus, sourceVMID)
		if nerr != nil {
			return createNodePlan{}, fmt.Errorf("decode VM list on node %q: %w", node, nerr)
		}
		if sourceFound {
			sourceTarget.Names = []string{sourceName}
		}
		if err := peppi.Guard(sourceTarget); err != nil {
			return createNodePlan{}, fmt.Errorf("%s clone source: %w", spec.label, err)
		}
	}

	vmidStr := strconv.FormatInt(vmid, 10)
	vmidLabel := "<vmid>"
	if vmidKnown {
		vmidLabel = vmidStr
	}

	plan.steps = append(plan.steps, createStep{
		desc:       fmt.Sprintf("qemu VM %s (%s) on node %q", vmidLabel, spec.vmName, vmNode),
		skip:       vmExists,
		skipReason: "already exists",
		apply: func(ctx context.Context) error {
			if spec.isQdevice {
				return createQdeviceVM(ctx, deps, eff, node, vmid, vmidStr, plan.storageID, spec.cloneFrom)
			}
			return createVM(ctx, deps, eff, spec.vmName, spec.compute, spec.storage, node, vmid, vmidStr, plan.storageID, spec.cloneFrom)
		},
	})

	// Idempotent NIC-reconciliation step: only meaningful for a target that
	// already exists (a not-yet-created VM's Net map, above, already carries
	// every configured HostNICs entry from the start) and only when the lab
	// actually configures HostNICs at all — the mechanism an
	// already-installed lab (e.g. pve-cpi's 3 az1 nodes) needs to pick up
	// newly-added net1..netN without a destroy/recreate (multi-AZ topology
	// plan §2/§3). Runs during planning (a non-mutating live-config read),
	// even under --dry-run, so the preview reflects real drift; only the
	// resulting UpdateQemuConfig call itself is deferred to apply time.
	if vmExists && len(eff.Network.HostNICs) > 0 {
		if err := planHostNICReconcileStep(ctx, deps, plan, eff, vmNode, vmid, vmidStr); err != nil {
			return createNodePlan{}, err
		}
	}

	// Optional start + guest-agent verification. The start targets vmNode,
	// not the --node flag value: an already-existing VM found via pool
	// membership may live on a different node than the one create was told
	// to provision on, and node-scoped qemu calls 404 against the wrong node.
	// For a VM this command creates, vmNode is node.
	if start {
		label := spec.label
		stepIdx := len(plan.steps)
		plan.steps = append(plan.steps, createStep{
			desc: fmt.Sprintf("start VM %s (%s) on node %q", vmidLabel, label, vmNode),
			apply: func(ctx context.Context) error {
				// A VM that is already running (a re-run of create --start) has
				// nothing to start, and PVE fails a second start with "VM already
				// running", so check first and report the step as skipped. The
				// agent wait below still runs, because the context step after it
				// needs the guest reachable either way.
				running, rerr := createVMRunning(ctx, ac, vmNode, vmidStr)
				if rerr != nil {
					return fmt.Errorf("check status of VM %d (%s): %w", vmid, label, rerr)
				}
				if running {
					plan.steps[stepIdx].skip = true
					plan.steps[stepIdx].skipReason = "already running"
				} else {
					resp, serr := ac.Nodes.CreateQemuStatusStart(ctx, vmNode, vmidStr, &nodes.CreateQemuStatusStartParams{})
					if serr != nil {
						return fmt.Errorf("start VM %d (%s): %w", vmid, label, serr)
					}
					if resp != nil {
						if upid, uerr := apiclient.UPIDFromRaw(*resp); uerr == nil && upid != "" {
							if werr := apiclient.WaitTask(ctx, ac, upid, nil); werr != nil {
								return werr
							}
						}
					}
				}
				if aerr := createWaitForAgent(ctx, ac, labBootWaitBound(deps), vmNode, vmidStr); aerr != nil {
					if cerr := ctx.Err(); cerr != nil {
						return fmt.Errorf("wait for guest agent of VM %d (%s): %w", vmid, label, cerr)
					}
					note := fmt.Sprintf(
						"guest agent did not respond after starting %s (expected if the OS has not been installed yet): %v",
						label, aerr)
					if plan.agentNote == "" {
						plan.agentNote = note
					} else {
						plan.agentNote = plan.agentNote + "; " + note
					}
				}
				return nil
			},
		})
	}

	return createNodePlan{label: spec.label, vmName: spec.vmName, vmid: vmid, vmidKnown: vmidKnown, node: vmNode}, nil
}

// createHostNICNetString renders one configured HostNICs entry as a PVE net
// device string, e.g. "virtio,bridge=pvecpist,mtu=1500": bridge is the
// entry's VnetID verbatim — an SDN vnet ID *is* its PVE bridge name, so no
// separate bridge-name resolution table is needed — and mtu falls back to
// defaultMTU (the lab's net0 MTU) when the entry itself leaves MTU unset,
// mirroring net0's own MTU rule.
func createHostNICNetString(nic config.LabHostNIC, defaultMTU int) string {
	s := fmt.Sprintf("virtio,bridge=%s", nic.VnetID)
	mtu := nic.MTU
	if mtu == 0 {
		mtu = defaultMTU
	}
	if mtu > 0 {
		s = fmt.Sprintf("%s,mtu=%d", s, mtu)
	}
	return s
}

// createExtraNetMap builds the net1..netN map[int]string entries a lab's
// network.host_nics declares, each rendered via createHostNICNetString.
// Returns nil (not an empty non-nil map) when net.HostNICs is empty, so a
// caller merging this into an existing {0: net0} map with a simple loop
// never iterates when there is nothing to add — today's single-NIC shape,
// unchanged.
func createExtraNetMap(net config.LabNetwork) map[int]string {
	if len(net.HostNICs) == 0 {
		return nil
	}
	m := make(map[int]string, len(net.HostNICs))
	for _, nic := range net.HostNICs {
		m[nic.Index] = createHostNICNetString(nic, net.MTU)
	}
	return m
}

// createVM creates or clones a node's VM once its VMID has been resolved and
// peppi-guarded, using the given vmName/compute/storage (config.EffectiveNodeSizing's
// per-node result — not necessarily eff.Compute/eff.Storage verbatim). When
// cloneFrom is empty a blank VM is created with the target's full compute/
// storage/network spec (matching Lab Host VM Spec); when cloneFrom names a
// source VMID, the VM is created via clone and the compute/network spec is
// then applied with a follow-up config update, since CreateQemuClone only
// carries identity/placement parameters.
func createVM(
	ctx context.Context, deps *cli.Deps, eff *config.Lab, vmName string, compute config.LabCompute, storage config.LabStorage,
	node string, vmid int64, vmidStr, stID, cloneFrom string,
) error {
	ac := deps.API
	net0 := fmt.Sprintf("virtio,bridge=%s", eff.Network.VnetID)
	if eff.Network.MTU > 0 {
		net0 = fmt.Sprintf("%s,mtu=%d", net0, eff.Network.MTU)
	}
	netMap := map[int]string{0: net0}
	maps.Copy(netMap, createExtraNetMap(eff.Network))

	if cloneFrom == "" {
		params := &nodes.CreateQemuParams{
			Vmid:     vmid,
			Name:     new(vmName),
			Pool:     new(labPoolID(eff)),
			Cores:    new(int64(compute.VCPU)),
			Sockets:  new(int64(1)),
			Numa:     new(compute.NUMA),
			Memory:   new(strconv.Itoa(compute.Memory.MaxGB * 1024)),
			Balloon:  new(int64(compute.Memory.MinGB * 1024)),
			Agent:    new("enabled=1"),
			Ostype:   new("l26"),
			Tablet:   new(false),
			Efidisk0: new(fmt.Sprintf("%s:1,efitype=4m,pre-enrolled-keys=1", stID)),
			Scsi: map[int]string{
				0: fmt.Sprintf("%s:%d%s", stID, storage.OSDiskGB, createDiskOptions(storage)),
				1: fmt.Sprintf("%s:%d%s", stID, storage.DataDiskGB, createDiskOptions(storage)),
			},
			Net: netMap,
		}
		for i := 0; i < config.OSDDiskCount(storage); i++ {
			params.Scsi[2+i] = createOSDDiskValue(stID, config.OSDDiskSizeGB(storage), i)
		}
		if compute.CPUType != "" {
			params.Cpu = new(compute.CPUType)
		}
		if compute.Machine != "" {
			params.Machine = new(compute.Machine)
		}
		if compute.Firmware != "" {
			params.Bios = new(compute.Firmware)
		}
		if storage.Controller != "" {
			params.Scsihw = new(storage.Controller)
		}

		resp, err := ac.Nodes.CreateQemu(ctx, node, params)
		if err != nil {
			return fmt.Errorf("create VM %d on node %q: %w", vmid, node, err)
		}
		if resp == nil {
			return fmt.Errorf("create VM %d on node %q: empty response", vmid, node)
		}
		upid, err := apiclient.UPIDFromRaw(*resp)
		if err != nil {
			return fmt.Errorf("create VM %d on node %q: %w", vmid, node, err)
		}
		return apiclient.WaitTask(ctx, ac, upid, nil)
	}

	sourceVMID, err := strconv.ParseInt(cloneFrom, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid clone source %q: expected a numeric VMID: %w", cloneFrom, err)
	}

	cloneParams := &nodes.CreateQemuCloneParams{
		Newid:   vmid,
		Name:    new(vmName),
		Pool:    new(labPoolID(eff)),
		Storage: new(stID),
		Full:    new(true),
	}
	resp, err := ac.Nodes.CreateQemuClone(ctx, node, strconv.FormatInt(sourceVMID, 10), cloneParams)
	if err != nil {
		return fmt.Errorf("clone VM %d from %d on node %q: %w", vmid, sourceVMID, node, err)
	}
	if resp != nil {
		if upid, uerr := apiclient.UPIDFromRaw(*resp); uerr == nil && upid != "" {
			if werr := apiclient.WaitTask(ctx, ac, upid, nil); werr != nil {
				return werr
			}
		}
	}

	updateParams := &nodes.UpdateQemuConfigParams{
		Cores:   new(int64(compute.VCPU)),
		Numa:    new(compute.NUMA),
		Memory:  new(strconv.Itoa(compute.Memory.MaxGB * 1024)),
		Balloon: new(int64(compute.Memory.MinGB * 1024)),
		Tablet:  new(false),
	}
	if compute.CPUType != "" {
		updateParams.Cpu = new(compute.CPUType)
	}
	if compute.Machine != "" {
		updateParams.Machine = new(compute.Machine)
	}
	if compute.Firmware != "" {
		updateParams.Bios = new(compute.Firmware)
	}
	if storage.Controller != "" {
		updateParams.Scsihw = new(storage.Controller)
	}
	updateParams.Net = netMap
	if n := config.OSDDiskCount(storage); n > 0 {
		scsi := make(map[int]string, n)
		for i := range n {
			scsi[2+i] = createOSDDiskValue(stID, config.OSDDiskSizeGB(storage), i)
		}
		updateParams.Scsi = scsi
	}

	if err := ac.Nodes.UpdateQemuConfig(ctx, node, vmidStr, updateParams); err != nil {
		return fmt.Errorf("update cloned VM %d config on node %q: %w", vmid, node, err)
	}
	return nil
}

// createQdeviceVM creates or clones a lab's QDevice tie-breaker VM once its
// VMID has been resolved and peppi-guarded, at the fixed tiny spec
// (qdeviceVCPU/qdeviceMemoryGB/qdeviceDiskGB — multi-node lab plan §4.3),
// never the lab's own node compute/storage sizing. Mirrors createVM's
// create-vs-clone branching, but the QDevice is deliberately never resized
// by lab config or CLI flags: it exists only to cast one corosync
// tie-breaker vote and needs no meaningful compute. A blank (non-clone)
// QDevice VM has no OS installed — §6.4 documents provisioning it from the
// shared tmpl-qdevice template via --qdevice-clone-from as the intended
// path; blank creation is supported for completeness (e.g. a caller that
// installs the OS out-of-band) but is not the documented production path.
func createQdeviceVM(
	ctx context.Context, deps *cli.Deps, eff *config.Lab, node string, vmid int64, vmidStr, stID, cloneFrom string,
) error {
	ac := deps.API
	net0 := fmt.Sprintf("virtio,bridge=%s", eff.Network.VnetID)
	if eff.Network.MTU > 0 {
		net0 = fmt.Sprintf("%s,mtu=%d", net0, eff.Network.MTU)
	}
	netMap := map[int]string{0: net0}
	maps.Copy(netMap, createExtraNetMap(eff.Network))
	memKiB := strconv.Itoa(qdeviceMemoryGB * 1024)
	vmName := labQdeviceVMName(eff.Name)

	if cloneFrom == "" {
		params := &nodes.CreateQemuParams{
			Vmid:    vmid,
			Name:    new(vmName),
			Pool:    new(labPoolID(eff)),
			Cores:   new(int64(qdeviceVCPU)),
			Sockets: new(int64(1)),
			Memory:  new(memKiB),
			Balloon: new(int64(qdeviceMemoryGB * 1024)),
			Agent:   new("enabled=1"),
			Ostype:  new("l26"),
			Tablet:  new(false),
			Scsi: map[int]string{
				0: fmt.Sprintf("%s:%d", stID, qdeviceDiskGB),
			},
			Net: netMap,
		}

		resp, err := ac.Nodes.CreateQemu(ctx, node, params)
		if err != nil {
			return fmt.Errorf("create QDevice VM %d on node %q: %w", vmid, node, err)
		}
		if resp == nil {
			return fmt.Errorf("create QDevice VM %d on node %q: empty response", vmid, node)
		}
		upid, err := apiclient.UPIDFromRaw(*resp)
		if err != nil {
			return fmt.Errorf("create QDevice VM %d on node %q: %w", vmid, node, err)
		}
		return apiclient.WaitTask(ctx, ac, upid, nil)
	}

	sourceVMID, err := strconv.ParseInt(cloneFrom, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid --qdevice-clone-from %q: expected a numeric VMID: %w", cloneFrom, err)
	}

	cloneParams := &nodes.CreateQemuCloneParams{
		Newid:   vmid,
		Name:    new(vmName),
		Pool:    new(labPoolID(eff)),
		Storage: new(stID),
		Full:    new(true),
	}
	resp, err := ac.Nodes.CreateQemuClone(ctx, node, strconv.FormatInt(sourceVMID, 10), cloneParams)
	if err != nil {
		return fmt.Errorf("clone QDevice VM %d from %d on node %q: %w", vmid, sourceVMID, node, err)
	}
	if resp != nil {
		if upid, uerr := apiclient.UPIDFromRaw(*resp); uerr == nil && upid != "" {
			if werr := apiclient.WaitTask(ctx, ac, upid, nil); werr != nil {
				return werr
			}
		}
	}

	updateParams := &nodes.UpdateQemuConfigParams{
		Cores:   new(int64(qdeviceVCPU)),
		Memory:  new(memKiB),
		Balloon: new(int64(qdeviceMemoryGB * 1024)),
		Tablet:  new(false),
		Net:     netMap,
	}
	if err := ac.Nodes.UpdateQemuConfig(ctx, node, vmidStr, updateParams); err != nil {
		return fmt.Errorf("update cloned QDevice VM %d config on node %q: %w", vmid, node, err)
	}
	return nil
}

// createLiveNetConfig fetches vmidStr's current config on node and returns
// the live "netN" strings for exactly the given indices. The raw endpoint is
// read directly (deps.API.Raw.GetCtx) instead of through
// nodes.ListQemuConfig/ListQemuConfigResponse because that generated struct
// cannot represent PVE's dynamically-indexed net0/net1/... keys at all — its
// field for the whole family is a literal placeholder (Netn, tagged
// json:"net[n]") that never matches a real response key such as "net1"; see
// internal/cli/qemu/config.go's newConfigGetCmd doc comment for the same
// documented caveat. An index with no corresponding live key (never
// configured) is simply absent from the returned map, not an error — that
// is exactly the "missing, needs to be added" case
// planHostNICReconcileStep's caller must detect.
func createLiveNetConfig(ctx context.Context, deps *cli.Deps, node, vmidStr string, indices []int) (map[int]string, error) {
	path := fmt.Sprintf("/nodes/%s/qemu/%s/config", url.PathEscape(node), url.PathEscape(vmidStr))
	data, err := deps.API.Raw.GetCtx(ctx, path, nil)
	if err != nil {
		return nil, fmt.Errorf("get live config for VM %s on node %q: %w", vmidStr, node, err)
	}
	m, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("get live config for VM %s on node %q: unexpected response shape %T", vmidStr, node, data)
	}

	live := make(map[int]string, len(indices))
	for _, idx := range indices {
		key := fmt.Sprintf("net%d", idx)
		raw, present := m[key]
		if !present {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("get live config for VM %s on node %q: %s is not a string (%T)", vmidStr, node, key, raw)
		}
		live[idx] = s
	}
	return live, nil
}

// createNetConfigMatches reports whether a live PVE net device string (e.g.
// "virtio=BC:24:11:AA:BB:CC,bridge=vmbr1,mtu=1500") already matches the
// bridge and MTU this CLI would configure for a HostNICs entry. The
// comparison is deliberately narrower than a full string equality check:
// PVE always injects and persists a MAC address into the model=MAC
// component this CLI never sends on create (net0's own params never set a
// MAC either), so a live value can never equal the CLI's own
// "virtio,bridge=...[,mtu=...]" string byte-for-byte even once fully
// converged — comparing only the two fields this CLI actually manages is
// the only way to detect true convergence rather than perpetual "drift".
// mtu of 0 means "no MTU asserted" on both sides (net.MTU unset and no
// mtu= component in live), matching createHostNICNetString's own
// zero-means-omit convention.
func createNetConfigMatches(live, bridge string, mtu int) bool {
	var gotBridge string
	var gotMTU int
	for part := range strings.SplitSeq(live, ",") {
		switch {
		case strings.HasPrefix(part, "bridge="):
			gotBridge = strings.TrimPrefix(part, "bridge=")
		case strings.HasPrefix(part, "mtu="):
			if v, err := strconv.Atoi(strings.TrimPrefix(part, "mtu=")); err == nil {
				gotMTU = v
			}
		}
	}
	return gotBridge == bridge && gotMTU == mtu
}

// createHostNICDrift returns the map[int]string of net device strings (one
// per createHostNICNetString-rendered value) for exactly the
// net.HostNICs entries that are missing from live (never configured) or
// present but not matching the configured bridge/MTU (createNetConfigMatches
// returns false). An empty (nil) result means every configured HostNICs
// entry already matches the VM's live config: fully converged, nothing to
// reconcile.
func createHostNICDrift(net config.LabNetwork, live map[int]string) map[int]string {
	var diff map[int]string
	for _, nic := range net.HostNICs {
		desiredMTU := nic.MTU
		if desiredMTU == 0 {
			desiredMTU = net.MTU
		}
		liveVal, ok := live[nic.Index]
		if ok && createNetConfigMatches(liveVal, nic.VnetID, desiredMTU) {
			continue
		}
		if diff == nil {
			diff = make(map[int]string, len(net.HostNICs))
		}
		diff[nic.Index] = createHostNICNetString(nic, net.MTU)
	}
	return diff
}

// planHostNICReconcileStep appends, for an already-existing target whose lab
// configures Network.HostNICs, an idempotent NIC-reconciliation createStep:
// it reads the VM's live net1..netN config (createLiveNetConfig, at planning
// time — a non-mutating read, run even under --dry-run so the preview
// reflects real drift), diffs it against the configured HostNICs
// (createHostNICDrift), and — only when at least one entry is missing or
// drifted — appends exactly one step whose apply issues exactly one
// UpdateQemuConfig call carrying every drifted/missing index at once. This
// is the mechanism an already-installed lab (e.g. pve-cpi's 3 az1 nodes)
// needs to pick up newly-added HostNICs entries without a destroy/recreate
// (multi-AZ topology plan §2/§3). A fully-converged VM (every configured
// index already matches) appends no step at all, keeping create's STEP
// table free of no-op rows for the common re-run case. Callers must only
// invoke this when the target's VM already exists (vmExists) and
// eff.Network.HostNICs is non-empty — a not-yet-created target's Net map,
// built by createVM/createQdeviceVM, already carries every configured
// HostNICs entry from the start.
func planHostNICReconcileStep(
	ctx context.Context, deps *cli.Deps, plan *createPlan, eff *config.Lab, vmNode string, vmid int64, vmidStr string,
) error {
	indices := make([]int, 0, len(eff.Network.HostNICs))
	for _, nic := range eff.Network.HostNICs {
		indices = append(indices, nic.Index)
	}

	live, err := createLiveNetConfig(ctx, deps, vmNode, vmidStr, indices)
	if err != nil {
		return fmt.Errorf("read live NIC config for VM %d on node %q: %w", vmid, vmNode, err)
	}

	diff := createHostNICDrift(eff.Network, live)
	if len(diff) == 0 {
		return nil
	}

	diffIdx := make([]int, 0, len(diff))
	for idx := range diff {
		diffIdx = append(diffIdx, idx)
	}
	sort.Ints(diffIdx)
	diffLabels := make([]string, 0, len(diffIdx))
	for _, idx := range diffIdx {
		diffLabels = append(diffLabels, fmt.Sprintf("net%d", idx))
	}

	ac := deps.API
	plan.steps = append(plan.steps, createStep{
		desc: fmt.Sprintf("reconcile host NICs %s on VM %d (node %q)", strings.Join(diffLabels, ","), vmid, vmNode),
		apply: func(ctx context.Context) error {
			if err := ac.Nodes.UpdateQemuConfig(ctx, vmNode, vmidStr, &nodes.UpdateQemuConfigParams{Net: diff}); err != nil {
				return fmt.Errorf("reconcile host NICs on VM %d (node %q): %w", vmid, vmNode, err)
			}
			return nil
		},
	})
	return nil
}

// createFindEntry decodes each element of a []json.RawMessage-shaped list
// response into T and reports whether any decoded element satisfies match.
// resp may be nil (an empty PVE list), in which case it reports false.
func createFindEntry[T any](resp any, match func(T) bool) (bool, error) {
	raws, err := createRawList(resp)
	if err != nil {
		return false, err
	}
	for _, raw := range raws {
		var e T
		if err := json.Unmarshal(raw, &e); err != nil {
			return false, err
		}
		if match(e) {
			return true, nil
		}
	}
	return false, nil
}

// createFindQemuByName decodes a nodes.ListQemuResponse and reports the VMID
// of the first entry whose name equals name, if any.
func createFindQemuByName(resp *nodes.ListQemuResponse, name string) (int64, bool, error) {
	if resp == nil {
		return 0, false, nil
	}
	for _, raw := range *resp {
		var e createQemuEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return 0, false, err
		}
		if e.Name == name {
			return int64(e.VMID), true, nil
		}
	}
	return 0, false, nil
}

// createFindQemuNameByVMID decodes a nodes.ListQemuResponse and reports the
// name of the first entry whose VMID equals vmid, if any. Used to guard a
// --clone-from/--qdevice-clone-from source by name as well as VMID: a
// production VM's name might match a protected pattern even when its VMID
// alone does not.
func createFindQemuNameByVMID(resp *nodes.ListQemuResponse, vmid int64) (string, bool, error) {
	if resp == nil {
		return "", false, nil
	}
	for _, raw := range *resp {
		var e createQemuEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return "", false, err
		}
		if e.VMID.Int() == vmid {
			return e.Name, true, nil
		}
	}
	return "", false, nil
}

// createRawList normalizes the several list response pointer-to-named-slice
// types (e.g. *cluster.ListSdnZonesResponse, *clusterstorage.ListStorageResponse)
// used across this file into a plain []json.RawMessage, or nil for a nil
// response. It uses a JSON round-trip so it works uniformly across every
// distinct named slice type without one accessor function per type.
func createRawList(resp any) ([]json.RawMessage, error) {
	if resp == nil {
		return nil, nil
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var out []json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// createSubnetSkip reports whether a plan step that ensures one SDN subnet
// has nothing to do: the subnet already exists AND, when snat is requested,
// already carries the flag. A subnet that exists but lacks a requested snat
// flag is drift the step's apply (ensureLabSdnSubnetOn) repairs, so it must
// not be skipped as "already exists". The flag is only ever set, never
// cleared, so an existing flagged subnet is left alone when snat is off.
func createSubnetSkip(exists, snat bool, existing sdnSubnetState) bool {
	return exists && (!snat || existing.Snat.Bool())
}

// createListVnetSubnets lists vnetID's SDN subnets, or returns an empty list
// without calling the API when the vnet does not exist yet.
//
// The guard is the whole point. PVE answers a subnet listing for an unknown
// vnet with "sdn vnet 'x' does not exist" rather than an empty list, so a plan
// that asks unconditionally cannot be built for any lab whose vnet has not
// been created — which is every lab the first time, and exactly what
// `--dry-run` is for. An absent vnet has no subnets, so an empty list is both
// the honest answer and the one that makes the plan say "would create".
func createListVnetSubnets(
	ctx context.Context, ac *apiclient.APIClient, vnetID string, vnetExists bool,
) (cluster.ListSdnVnetsSubnetsResponse, error) {
	if !vnetExists {
		return nil, nil
	}

	subnets, err := ac.Cluster.ListSdnVnetsSubnets(ctx, vnetID, &cluster.ListSdnVnetsSubnetsParams{})
	if err != nil {
		return nil, fmt.Errorf("list subnets of vnet %q: %w", vnetID, err)
	}

	if subnets == nil {
		return nil, nil
	}

	return *subnets, nil
}

// runCreateContextHook registers or refreshes the lab-<name> pmx context after
// a successful create, and returns the STEP-table note describing the outcome
// along with the underlying failure, if any. A failure yields a warning note
// that names `pmx lab context sync` as the retry, and the error that
// createContextErr turns into a non-zero exit once the table is rendered. When
// --start was not given the VMs are powered off, so it emits guidance instead
// of polling a dead node; --no-context suppresses it entirely.
//
// With --start the node has only just booted, so the hook first waits for sshd
// to answer, retrying connection-level failures until the boot wait bound (the
// global --wait-timeout when set, five minutes otherwise).
func runCreateContextHook(
	cmd *cobra.Command, deps *cli.Deps, lab *config.Lab, name string, start, noContext bool,
) (string, error) {
	if noContext {
		return "", nil
	}
	ctxName := labContextName(name)
	if !start {
		return fmt.Sprintf(
			"skipped (no --start); run 'pmx lab context sync %s' after 'pmx lab start %s'", name, name), nil
	}

	res, err := syncLabContext(cmd, deps, lab, labSyncOptions{WaitSSH: true})
	if err != nil {
		ctxErr := fmt.Errorf("register context %s: %w", ctxName, err)
		// ssh failing to reach the node is an infrastructure failure, not a
		// result the remote command returned (see guestConnectError).
		if _, ok := errors.AsType[*guestConnectError](err); ok {
			ctxErr = &exitcode.InfraError{Err: ctxErr}
		}
		return fmt.Sprintf("⚠ context %s: %v; run 'pmx lab context sync %s' to retry", ctxName, err, name), ctxErr
	}
	verb := "reused existing token"
	if res.Rotated {
		verb = "rotated token"
	}
	return fmt.Sprintf("context %s ready (%s)", ctxName, verb), nil
}

// createContextErr is the error `pmx lab create --start` returns when the
// lab-<name> context could not be registered, once the STEP table is on screen.
// The VMs exist and are running, so the work is not undone, but a script that
// moves on to the next step needs a non-zero exit to know the context it is
// about to use does not exist. A connection failure keeps the exitcode.Infra
// classification the hook gave it.
func createContextErr(name string, ctxErr error) error {
	if ctxErr == nil {
		return nil
	}
	return fmt.Errorf(
		"lab %q was created but its context is not ready; run 'pmx lab context sync %s' once the node answers: %w",
		name, name, ctxErr)
}

// renderCreatePlan renders plan as a STEP/STATUS table. In dry-run mode every
// step shows either "would create" or "skip (already exists)", and the VM
// (and start) steps carry the literal "<vmid>" placeholder baked into their
// desc by buildCreatePlan when a target's VM does not yet exist. In
// non-dry-run mode every non-skipped step has already been applied by the
// caller and rows show "created"/"skip (already exists)".
//
// A trailing "summary" row lists every target's resolved VMID (label=VM
// id), and a "capacity gate"/"start" row is appended when the capacity
// gate's warning or a post-start agent note, respectively, is non-empty.
// These are rendered as table rows rather than via output.Result.Message:
// every renderer in internal/output (table, plain, JSON, YAML) drops
// Message whenever Headers/Rows are also set, which create's STEP table
// always is, so a Message-only warning here would never reach the operator
// in any output format.
func renderCreatePlan(cmd *cobra.Command, deps *cli.Deps, plan *createPlan, dryRun bool) error {
	headers := []string{"STEP", "STATUS"}
	rows := make([][]string, 0, len(plan.steps)+3)
	for _, step := range plan.steps {
		status := "created"
		if dryRun {
			status = "would create"
		}
		if step.skip {
			status = fmt.Sprintf("skip (%s)", step.skipReason)
		}
		rows = append(rows, []string{step.desc, status})
	}

	var summary string
	switch {
	case dryRun:
		summary = fmt.Sprintf("create plan for lab %q on node %q", plan.labName, plan.node)
	default:
		parts := make([]string, 0, len(plan.nodePlans))
		for _, np := range plan.nodePlans {
			if np.vmidKnown {
				parts = append(parts, fmt.Sprintf("%s=VM %d", np.label, np.vmid))
			}
		}
		if len(parts) > 0 {
			summary = fmt.Sprintf("lab %q created on node %q: %s", plan.labName, plan.node, strings.Join(parts, ", "))
		} else {
			summary = fmt.Sprintf("lab %q created on node %q", plan.labName, plan.node)
		}
	}
	rows = append(rows, []string{"summary", summary})

	if plan.capacityWarning != "" {
		rows = append(rows, []string{"capacity gate", plan.capacityWarning})
	}
	if plan.agentNote != "" {
		rows = append(rows, []string{"start", plan.agentNote})
	}
	if plan.contextNote != "" {
		rows = append(rows, []string{"context", plan.contextNote})
	}

	return deps.Out.Render(cmd.OutOrStdout(), output.Result{Headers: headers, Rows: rows}, deps.Format)
}
