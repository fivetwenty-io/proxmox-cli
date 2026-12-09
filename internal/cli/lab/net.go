package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/cluster"
	pve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/client"
	"github.com/fivetwenty-io/proxmox-cli/internal/apiclient"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli/permshared"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// labZoneName returns the SDN zone a lab's vnet lives in: net.EffectiveZoneName(),
// which defaults to "labs" (the deployed outer Simple zone, decision D4 of
// the multi-node lab plan) when the lab's config leaves network.zone_name
// unset. Every `pmx lab net apply`/`pmx lab create` invocation reconciles
// against this per-lab-resolved zone name, superseding the platform's
// historical hardcoded "labsvxlan" VXLAN zone constant.
func labZoneName(net config.LabNetwork) string {
	return net.EffectiveZoneName()
}

// labZoneType returns the SDN zone plugin type for labZoneName(net):
// net.EffectiveZoneType(), which defaults to "simple".
func labZoneType(net config.LabNetwork) string {
	return net.EffectiveZoneType()
}

// labZonePeers returns the VXLAN zone's underlay peer list: net.EffectiveZonePeers(),
// which is always "" for a "simple"-type zone (Simple zones have no peers
// concept) and net.ZonePeers verbatim for a "vxlan"-type zone.
func labZonePeers(net config.LabNetwork) string {
	return net.EffectiveZonePeers()
}

// labZoneBuildableTypes are the zone plugin types pmx can create from the lab
// config. PVE knows more (vlan, qinq, evpn, faucet), but each needs zone
// fields the lab config has no key for, so those zones must already exist.
var labZoneBuildableTypes = []string{config.DefaultZoneType, "vxlan"}

// labZoneCreateIssue checks that pmx can build the lab's zone, and is called
// only at the point a verb has found the zone ABSENT and is about to create
// it (the create plan, whose dry run shares that code, and `net apply`). A
// zone that already exists is accepted whatever its type and peers, so a lab
// pointed at an existing zone keeps working with no zone_type or zone_peers.
//
// Two things make PVE refuse a zone only when it is created, after earlier
// plan steps may have run: a type the lab config cannot fully describe, and a
// vxlan zone without exactly one of peers or fabric ("peers: must have
// exactly one of peers / fabric defined" on PVE 9.2). The lab config has no
// fabric key, so network.zone_peers is the only way to satisfy the second.
// It returns nil when the zone can be created.
func labZoneCreateIssue(labName string, net config.LabNetwork) error {
	zoneName, zoneType := labZoneName(net), labZoneType(net)

	if !slices.Contains(labZoneBuildableTypes, zoneType) {
		return fmt.Errorf(
			"lab %q: zone %q does not exist and pmx cannot create a %q zone (it builds only %s zones, "+
				"because other types need zone fields the lab config cannot express); "+
				"create that zone in PVE first, then rerun",
			labName, zoneName, zoneType, strings.Join(labZoneBuildableTypes, " and "))
	}

	if zoneType == "vxlan" && strings.TrimSpace(net.ZonePeers) == "" {
		return fmt.Errorf(
			"lab %q: zone %q does not exist and pmx would create it as a vxlan zone, but network.zone_peers is "+
				"not set; PVE 9.2 refuses a VXLAN zone unless it has exactly one of peers or fabric, and the lab "+
				"config has no fabric key, so set network.zone_peers to the comma-separated underlay IPs of the "+
				"nodes in the zone (for a single outer host, that host's address)",
			labName, zoneName)
	}

	return nil
}

// newNetCmd builds `pmx lab net` and its subcommands.
func newNetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "net",
		Short: "Manage a lab's SDN network",
		Long: "Reconcile a lab's SDN zone, every configured vnet (the primary vnet plus any " +
			"network.vnets entries), and their subnets against its config.\n\n" +
			"Labs are dual-stack by default: alongside each IPv4 subnet, every addressed vnet " +
			"gets an IPv6 subnet from the lab's IPv6 block: network.cidr6 when set, else a " +
			"stable RFC 4193 ULA /48 derived from network.cidr. Set `network.ipv6: false` to " +
			"opt a lab out (existing IPv6 subnets are left alone, never deleted).\n\n" +
			"The resulting pending changeset is previewed, then applied.",
	}
	cmd.AddCommand(newNetApplyCmd())
	return cmd
}

// newNetApplyCmd builds `pmx lab net apply <name>`.
//
// Every run resolves the lab (peppi-guarded via resolveLabForMutate), then,
// unless --dry-run is set, idempotently ensures the lab's SDN zone (shared,
// singular) and every configured vnet — the primary VnetID/CIDR pair, then
// each network.vnets[] entry in order (ensureLabSdnVnets) — plus each vnet's
// subnet exist and match its config; a vnet entry with an empty CIDR (a pure
// L2 passthrough vnet, e.g. a workload vnet) skips its subnet-ensure
// sub-step, matching only-create-what's-configured. Every ensure call
// queries live state first and issues a create or update only for what is
// missing or has drifted, keeping apply idempotent. It then ALWAYS calls
// ListSdnDryRun and renders the pending-changes preview, on every
// invocation, not only under --dry-run. --dry-run stops immediately after
// that preview: no zone/vnet/subnet create or update runs beforehand, and
// UpdateSdn never runs, so the preview in that mode reflects only whatever
// changeset was already staged before this command ran, not what this lab's
// reconciliation would stage. Without --dry-run, once the preview is shown,
// an empty changeset (no FRR or interfaces diff) skips UpdateSdn entirely as
// a no-op; a non-empty changeset is applied via UpdateSdn and awaited via
// WaitTask.
func newNetApplyCmd() *cobra.Command {
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Reconcile and apply a lab's SDN configuration",
		Long: "Idempotently ensure the named lab's SDN zone, vnet, and subnet match its " +
			"config, then always preview the pending SDN changeset with `ListSdnDryRun` before " +
			"committing.\n\n" +
			"Unless `network.ipv6: false`, each addressed vnet's IPv6 subnet is ensured too: " +
			"the primary vnet carries the lab's whole IPv6 block gatewayed at the management " +
			"::1, and each network.vnets entry gets its own /64 (or its cidr6 override). " +
			"Disabling IPv6 later only stops creating; nothing already on the host is " +
			"deleted.\n\n" +
			"--dry-run stops after that preview, without ensuring any resource or calling " +
			"apply.\n\n" +
			"While any lab entry cannot be parsed, apply refuses before changing anything when one " +
			"of the lab's vnets already exists and does not match the lab's zone, tag, alias, and " +
			"subnet, because that vnet might belong to the unreadable lab.\n\n" +
			"Without --dry-run, an empty pending changeset is reported and skipped; a " +
			"non-empty one is applied and awaited.",
		Example: `  pmx lab net apply wayne
  pmx lab net apply wayne --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			name := args[0]

			lab, err := resolveLabForMutate(cmd, name)
			if err != nil {
				return err
			}

			if deps.Node == "" {
				return fmt.Errorf("no node specified: use --node, set PMX_NODE, or configure a default node")
			}

			// A lab entry that could not be parsed has vnet IDs nobody can
			// read. The apply notes it after the output, saying the
			// collision check could not consider it, and before any change
			// it refuses to touch a live vnet that might be that lab's
			// (unparsedVnetOwnershipPreflight).
			set, err := resolveLabSet(cmd)
			if err != nil {
				return err
			}
			notes, flushNotes := deferredNotes(cmd)
			defer flushNotes()
			noteUnparsedLabFiles(notes, set, configVnetUnparsedConsequence)

			// The SNAT and IPv6 halves of the plan are checked here, not
			// only where a lab is written (`lab config add`) or first built
			// (`lab create`): a hand-edited labs.d file reaches this verb
			// without passing either, and this is the verb that renders the
			// subnets, so a contradiction — snat or snat6 on a zone type PVE
			// renders no SNAT from, snat6 with IPv6 off — must refuse here
			// rather than apply as a silent no-op.
			if issues := labSnatPlanIssues(lab.Network); len(issues) > 0 {
				return fmt.Errorf("lab %q: IPv4 plan is incoherent:\n  %s", name, strings.Join(issues, "\n  "))
			}
			if issues := labIPv6PlanIssues(lab.Network); len(issues) > 0 {
				return fmt.Errorf("lab %q: IPv6 plan is incoherent:\n  %s", name, strings.Join(issues, "\n  "))
			}

			ctx := cmd.Context()

			if !dryRun {
				if err := unparsedVnetOwnershipPreflight(ctx, deps.API, set, lab, vnetChangeNetApply); err != nil {
					return err
				}
				zoneType, err := ensureLabSdnZone(ctx, deps.API, lab.Name, lab.Network, deps.Node, int64(lab.Network.MTU))
				if err != nil {
					return err
				}
				if err := ensureLabSdnVnets(ctx, deps.API, lab.Network, zoneType); err != nil {
					return err
				}
				if warning := labSnat6EgressWarning(ctx, deps.API, lab.Network, deps.Node); warning != "" {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warning)
				}
			}

			preview, err := deps.API.Cluster.ListSdnDryRun(ctx, &cluster.ListSdnDryRunParams{Node: deps.Node})
			if err != nil {
				return fmt.Errorf("preview SDN configuration on node %q: %w", deps.Node, err)
			}
			if err := renderSdnPreview(cmd, deps, preview); err != nil {
				return err
			}

			if dryRun {
				return nil
			}

			if !sdnPreviewHasChanges(preview) {
				res := output.Result{Message: "No pending SDN configuration changes; nothing to apply."}
				return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
			}

			return applySdn(ctx, cmd, deps)
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"preview the pending SDN changeset without ensuring resources or applying")
	return cmd
}

// applySdn commits the pending SDN configuration via UpdateSdn and waits for
// the reload task, mirroring `pmx pve sdn apply`'s immediate-vs-async response
// handling (a UPID is awaited; an older server's null/empty response is
// treated as an immediate success). net apply never runs in --async mode, so
// this always blocks until the reload task completes.
func applySdn(ctx context.Context, cmd *cobra.Command, deps *cli.Deps) error {
	resp, err := deps.API.Cluster.UpdateSdn(ctx, &cluster.UpdateSdnParams{})
	if err != nil {
		return fmt.Errorf("apply SDN configuration: %w", err)
	}

	var raw json.RawMessage
	if resp != nil {
		raw = *resp
	}
	upid, perr := apiclient.UPIDFromRaw(raw)
	if perr != nil || upid == "" {
		res := output.Result{Message: "SDN configuration applied."}
		return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
	}

	if err := apiclient.WaitTask(ctx, deps.API, upid, nil); err != nil {
		return err
	}
	res := output.Result{Message: "SDN configuration applied."}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

// renderSdnPreview renders a ListSdnDryRun response's FRR and
// /etc/network/interfaces.d/sdn diffs. Both fields are optional in the PVE
// response; a nil preview or nil field renders as an empty string rather
// than erroring, since an empty diff is itself meaningful (no pending
// change for that config surface).
func renderSdnPreview(cmd *cobra.Command, deps *cli.Deps, preview *cluster.ListSdnDryRunResponse) error {
	var frrDiff, ifacesDiff string
	if preview != nil {
		if preview.FrrDiff != nil {
			frrDiff = *preview.FrrDiff
		}
		if preview.InterfacesDiff != nil {
			ifacesDiff = *preview.InterfacesDiff
		}
	}
	res := output.Result{
		Single: map[string]string{
			"frr-diff":        frrDiff,
			"interfaces-diff": ifacesDiff,
		},
		Raw: preview,
	}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

// sdnPreviewHasChanges reports whether a ListSdnDryRun response describes any
// pending change: either diff field is non-nil and non-blank once trimmed.
func sdnPreviewHasChanges(preview *cluster.ListSdnDryRunResponse) bool {
	if preview == nil {
		return false
	}
	if preview.FrrDiff != nil && strings.TrimSpace(*preview.FrrDiff) != "" {
		return true
	}
	if preview.InterfacesDiff != nil && strings.TrimSpace(*preview.InterfacesDiff) != "" {
		return true
	}
	return false
}

// sdnZoneState is the subset of a /cluster/sdn/zones element net apply reads
// to decide whether labZoneName exists and matches expectations.
type sdnZoneState struct {
	Zone  string     `json:"zone"`
	Type  string     `json:"type"`
	Mtu   pve.PVEInt `json:"mtu"`
	Nodes string     `json:"nodes"`
	Peers string     `json:"peers"`
}

// sdnVnetState is the subset of a /cluster/sdn/vnets element net apply reads
// to decide whether a lab's vnet exists and matches expectations.
type sdnVnetState struct {
	Vnet  string     `json:"vnet"`
	Zone  string     `json:"zone"`
	Tag   pve.PVEInt `json:"tag"`
	Alias string     `json:"alias"`
}

// sdnSubnetState is the subset of a /cluster/sdn/vnets/{vnet}/subnets
// element net apply reads to decide whether a lab's mgmt subnet exists and
// matches expectations. Subnet is the PVE-assigned subnet identifier (e.g.
// "wayne-10.108.0.0-24"), distinct from Cidr, which is the plain CIDR string
// from the lab config; update/delete calls must address the subnet by
// Subnet, not by Cidr.
type sdnSubnetState struct {
	Subnet  string `json:"subnet"`
	Cidr    string `json:"cidr"`
	Gateway string `json:"gateway"`
	Zone    string `json:"zone"`
	// Snat is the subnet's masquerade flag. PVE reports its boolean flags
	// in several encodings depending on version and endpoint, hence the
	// tolerant decoder rather than a plain bool.
	Snat permshared.PVEBool `json:"snat"`
}

// findSdnZone decodes each entry of list and returns the one whose Zone
// field equals zone. found is false, with a nil error, if no entry matches.
func findSdnZone(list cluster.ListSdnZonesResponse, zone string) (sdnZoneState, bool, error) {
	for _, raw := range list {
		var z sdnZoneState
		if err := json.Unmarshal(raw, &z); err != nil {
			return sdnZoneState{}, false, fmt.Errorf("decode SDN zone entry: %w", err)
		}
		if z.Zone == zone {
			return z, true, nil
		}
	}
	return sdnZoneState{}, false, nil
}

// findSdnVnet decodes each entry of list and returns the one whose Vnet
// field equals vnet. found is false, with a nil error, if no entry matches.
func findSdnVnet(list cluster.ListSdnVnetsResponse, vnet string) (sdnVnetState, bool, error) {
	for _, raw := range list {
		var v sdnVnetState
		if err := json.Unmarshal(raw, &v); err != nil {
			return sdnVnetState{}, false, fmt.Errorf("decode SDN vnet entry: %w", err)
		}
		if v.Vnet == vnet {
			return v, true, nil
		}
	}
	return sdnVnetState{}, false, nil
}

// findSdnSubnet decodes each entry of list and returns the one whose Cidr
// field equals cidr. found is false, with a nil error, if no entry matches.
// Subnets are matched by CIDR rather than by the PVE-assigned subnet
// identifier, since the lab config only ever states the CIDR.
func findSdnSubnet(list cluster.ListSdnVnetsSubnetsResponse, cidr string) (sdnSubnetState, bool, error) {
	for _, raw := range list {
		var s sdnSubnetState
		if err := json.Unmarshal(raw, &s); err != nil {
			return sdnSubnetState{}, false, fmt.Errorf("decode SDN subnet entry: %w", err)
		}
		if s.Cidr == cidr {
			return s, true, nil
		}
	}
	return sdnSubnetState{}, false, nil
}

// labZoneCreateParams builds the CreateSdnZonesParams that provisions the
// lab's config-resolved zone (labZoneName(net)/labZoneType(net)), peered on
// labZonePeers(net) when it is a vxlan-type zone, scoped to node, at the
// given MTU (0 leaves MTU unset). This is the single source of truth for the
// zone's create spec: both ensureLabSdnZone (`pmx lab net apply`) and `pmx
// lab create` build the zone's CreateSdnZones call through this function, so
// the two verbs can never provision the zone with diverging Type, Peers,
// Nodes, or MTU values.
func labZoneCreateParams(net config.LabNetwork, node string, mtu int64) *cluster.CreateSdnZonesParams {
	params := &cluster.CreateSdnZonesParams{
		Zone:  labZoneName(net),
		Type:  labZoneType(net),
		Nodes: new(node),
	}
	if peers := labZonePeers(net); peers != "" {
		params.Peers = new(peers)
	}
	if mtu > 0 {
		params.Mtu = new(mtu)
	}
	return params
}

// ensureLabSdnZone ensures the lab's config-resolved zone (labZoneName(net))
// exists as labZoneType(net), peered on labZonePeers(net) when it is a
// vxlan-type zone, scoped to node, at the given MTU (0 leaves MTU unmanaged,
// e.g. when the lab config carries no explicit value). It creates the zone
// when absent; when present, it updates only the fields that have drifted
// (MTU, peers — only compared for a vxlan-type zone, since a simple zone has
// no peers field — or node membership), issuing no request at all when
// nothing has changed. On success it returns the zone's resolved plugin type
// — the live type when the zone already existed, else labZoneType(net) (the
// type it was just created as) — so a caller (ensureLabSdnVnets) can decide
// per-zone vnet-create behavior (e.g. omitting the tag param a "simple" zone
// rejects) without a second ListSdnZones round trip.
//
// The zone is built only when labZoneCreateIssue allows it (a type pmx can
// create, and zone_peers set for a vxlan zone); an existing zone is accepted
// whatever its type and peers. Its peers are rewritten only when
// network.zone_peers is set, differs from the live value, and the live zone
// is a vxlan zone; an unset zone_peers never touches them.
func ensureLabSdnZone(
	ctx context.Context, api *apiclient.APIClient, labName string, net config.LabNetwork, node string, mtu int64,
) (string, error) {
	zoneName := labZoneName(net)

	list, err := api.Cluster.ListSdnZones(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("list SDN zones: %w", err)
	}

	existing, found, err := findSdnZone(*list, zoneName)
	if err != nil {
		return "", err
	}

	if !found {
		if err := labZoneCreateIssue(labName, net); err != nil {
			return "", err
		}
		if err := api.Cluster.CreateSdnZones(ctx, labZoneCreateParams(net, node, mtu)); err != nil {
			return "", fmt.Errorf("create SDN zone %q: %w", zoneName, err)
		}
		return labZoneType(net), nil
	}

	params := &cluster.UpdateSdnZonesParams{}
	changed := false

	if mtu > 0 && existing.Mtu.Int() != mtu {
		params.Mtu = new(mtu)
		changed = true
	}
	if peers := labZonePeers(net); peers != "" && existing.Type == "vxlan" && existing.Peers != peers {
		params.Peers = new(peers)
		changed = true
	}
	if node != "" && !nodeListContains(existing.Nodes, node) {
		params.Nodes = new(nodeListAdd(existing.Nodes, node))
		changed = true
	}
	if !changed {
		return existing.Type, nil
	}

	if err := api.Cluster.UpdateSdnZones(ctx, zoneName, params); err != nil {
		return "", fmt.Errorf("update SDN zone %q: %w", zoneName, err)
	}
	return existing.Type, nil
}

// sdnZoneAllowsVnetTag reports whether an SDN zone of the given plugin type
// accepts the "tag" parameter on its vnets' create/update calls. PVE's
// "simple" zone plugin has no VLAN/VXLAN tag concept at the vnet level:
// `create sdn vnet` on a simple-zone vnet rejects a tag with "400 Parameter
// verification failed. tag: vlan tag is not allowed on simple zone". Every
// other zone plugin PVE ships (vlan, vxlan, qinq, evpn) does accept one, so
// this only special-cases "simple" (also the config default,
// config.DefaultZoneType) rather than enumerating an allow-list, keeping an
// unrecognized-but-tag-capable future zone type working unmodified. An empty
// zoneType (e.g. a not-yet-created zone whose type could not be resolved) is
// treated as tag-capable, matching every zone type except "simple".
func sdnZoneAllowsVnetTag(zoneType string) bool {
	return zoneType != "simple"
}

// sdnVnetDesc is the plan or result text for one outer SDN vnet. It names the
// tag only when the vnet really carries one: the zone's plugin type takes a
// tag (tagAllowed, from sdnZoneAllowsVnetTag) and the lab configures a
// non-zero one, which is the exact condition under which the create and update
// calls send it. A vnet in a "simple" zone is created without a tag, so
// printing "tag N" for it would report a value PVE never stored.
func sdnVnetDesc(vnetID, zoneName string, tag int, tagAllowed bool) string {
	if tagAllowed && tag != 0 {
		return fmt.Sprintf("sdn vnet %q (zone %q, tag %d)", vnetID, zoneName, tag)
	}
	return fmt.Sprintf("sdn vnet %q (zone %q)", vnetID, zoneName)
}

// ensureLabSdnVnetSubnet ensures one outer SDN vnet — identified by vnetID,
// in zoneName, with the given tag and alias — exists and matches those
// values: it creates the vnet when absent; when present, it updates only the
// fields that have drifted, issuing no request when nothing has changed.
// tagAllowed gates every use of tag: when false (the zone is a "simple"-type
// zone — see sdnZoneAllowsVnetTag), tag is omitted from the create call
// entirely and never considered for drift on an existing vnet, since PVE
// rejects the parameter outright for that zone type. When cidr is
// non-empty, it then ensures that vnet's subnet exists with the given
// gateway the same way (ensureLabSdnSubnetOn); an empty cidr skips the
// subnet-ensure sub-step entirely — a pure L2 passthrough vnet, e.g. a
// workload vnet with no subnet (multi-AZ topology plan §1/§2). An empty
// vnetID is a caller/config error, not silently skipped, since every vnet a
// lab declares — primary or extra — must have an id.
//
// cidr6/gateway6 are the vnet's IPv6 subnet and its gateway, ensured after
// the IPv4 one through the same ensureLabSdnSubnetOn body; an empty cidr6
// skips the IPv6 sub-step — either the lab opted out (network.ipv6: false)
// or this vnet has no subnets at all. The caller (ensureLabSdnVnets, or
// create's plan builder) resolves both values via the lab's IPv6 address
// plan (ipv6.go); this function never derives anything itself. snat
// requests masquerade on the IPv4 subnet (network.snat, resolved through
// config.LabNetwork.EffectiveSnat) and snat6 on the IPv6 one
// (network.snat6); both are only ever set on an existing subnet, never
// cleared.
//
// This is the vnet-agnostic body shared by every vnet a lab's network
// declares: ensureLabSdnVnets calls it once for the primary VnetID/CIDR pair
// and once per Network.Vnets[] entry, so there is exactly one code path that
// can create or update an outer vnet+subnet pair.
func ensureLabSdnVnetSubnet(ctx context.Context, api *apiclient.APIClient, zoneName, vnetID, alias string, tag int, cidr, gateway, cidr6, gateway6 string, tagAllowed, snat, snat6 bool) error {
	if vnetID == "" {
		return fmt.Errorf("vnet id is empty; cannot ensure an SDN vnet")
	}

	list, err := api.Cluster.ListSdnVnets(ctx, nil)
	if err != nil {
		return fmt.Errorf("list SDN vnets: %w", err)
	}

	existing, found, err := findSdnVnet(*list, vnetID)
	if err != nil {
		return err
	}

	tag64 := int64(tag)

	if !found {
		params := &cluster.CreateSdnVnetsParams{Vnet: vnetID, Zone: zoneName}
		if tagAllowed && tag64 != 0 {
			params.Tag = new(tag64)
		}
		if alias != "" {
			params.Alias = new(alias)
		}
		if err := api.Cluster.CreateSdnVnets(ctx, params); err != nil {
			return fmt.Errorf("create SDN vnet %q: %w", vnetID, err)
		}
	} else {
		params := &cluster.UpdateSdnVnetsParams{}
		changed := false

		if existing.Zone != zoneName {
			params.Zone = new(zoneName)
			changed = true
		}
		if tagAllowed && tag64 != 0 && existing.Tag.Int() != tag64 {
			params.Tag = new(tag64)
			changed = true
		}
		if alias != "" && existing.Alias != alias {
			params.Alias = new(alias)
			changed = true
		}
		if changed {
			if err := api.Cluster.UpdateSdnVnets(ctx, vnetID, params); err != nil {
				return fmt.Errorf("update SDN vnet %q: %w", vnetID, err)
			}
		}
	}

	if cidr == "" {
		return nil
	}
	if err := ensureLabSdnSubnetOn(ctx, api, vnetID, cidr, gateway, snat); err != nil {
		return err
	}

	if cidr6 == "" {
		return nil
	}
	return ensureLabSdnSubnetOn(ctx, api, vnetID, cidr6, gateway6, snat6)
}

// labVnetV6Subnet resolves the IPv6 subnet+gateway pair for network.vnets[i]
// from the lab's IPv6 address plan: ("", "") when the lab opted out of IPv6
// or the vnet has no IPv4 subnet (labVnetCIDR6's pure-L2 rule), else the
// entry's effective cidr6 (override or carved /64) gatewayed at its ::1.
func labVnetV6Subnet(n config.LabNetwork, i int) (cidr6, gateway6 string, err error) {
	if !n.EffectiveIPv6() {
		return "", "", nil
	}
	cidr6, err = labVnetCIDR6(n, i)
	if err != nil || cidr6 == "" {
		return "", "", err
	}
	gateway6, err = labV6Gateway(cidr6)
	if err != nil {
		return "", "", err
	}
	return cidr6, gateway6, nil
}

// labPrimaryV6Subnet resolves the primary vnet's IPv6 subnet+gateway pair:
// the lab's whole IPv6 block (network.cidr6 or the derived ULA /48),
// gatewayed at the management /64's ::1 — mirroring the IPv4 shape, where
// the primary vnet's subnet is the whole network.cidr gatewayed at
// network.mgmt.gateway. Returns ("", "") when the lab opted out of IPv6 or
// has no IPv4 subnet on the primary vnet (empty network.cidr): IPv6 subnets
// are only ever provisioned alongside an IPv4 one.
func labPrimaryV6Subnet(n config.LabNetwork) (cidr6, gateway6 string, err error) {
	if !n.EffectiveIPv6() || n.CIDR == "" {
		return "", "", nil
	}
	block, err := labULAPrefix(n)
	if err != nil {
		return "", "", err
	}
	gateway6, err = labMgmtGateway6(n)
	if err != nil {
		return "", "", err
	}
	return block.String(), gateway6, nil
}

// ensureLabSdnSubnetOn ensures cidr exists as a subnet on vnetID with the
// given gateway. It creates the subnet when absent; when present, it
// updates the gateway only if it has drifted, addressing the update by the
// PVE-assigned subnet identifier (not the CIDR — see sdnSubnetState). This
// is the vnet-agnostic subnet body ensureLabSdnVnetSubnet calls for
// whichever vnet (primary or a Network.Vnets[] entry) it is reconciling; a
// caller must never invoke this with an empty cidr — ensureLabSdnVnetSubnet
// already skips the call in that case rather than passing one through.
func ensureLabSdnSubnetOn(ctx context.Context, api *apiclient.APIClient, vnetID, cidr, gateway string, snat bool) error {
	list, err := api.Cluster.ListSdnVnetsSubnets(ctx, vnetID, nil)
	if err != nil {
		return fmt.Errorf("list subnets on vnet %q: %w", vnetID, err)
	}

	existing, found, err := findSdnSubnet(*list, cidr)
	if err != nil {
		return err
	}

	if !found {
		params := &cluster.CreateSdnVnetsSubnetsParams{Subnet: cidr, Type: "subnet"}
		if gateway != "" {
			params.Gateway = new(gateway)
		}
		if snat {
			params.Snat = new(true)
		}
		if err := api.Cluster.CreateSdnVnetsSubnets(ctx, vnetID, params); err != nil {
			return fmt.Errorf("create subnet %q on vnet %q: %w", cidr, vnetID, err)
		}
		return nil
	}

	params := &cluster.UpdateSdnVnetsSubnetsParams{}
	changed := false
	if gateway != "" && existing.Gateway != gateway {
		params.Gateway = new(gateway)
		changed = true
	}
	// snat is only ever SET, never cleared: config.LabNetwork.Snat and
	// Snat6 follow network.ipv6's contract, where switching the feature off
	// stops further provisioning instead of tearing down what a previous
	// run (or the operator, by hand) already applied.
	if snat && !existing.Snat.Bool() {
		params.Snat = new(true)
		changed = true
	}
	if !changed {
		return nil
	}

	if err := api.Cluster.UpdateSdnVnetsSubnets(ctx, vnetID, existing.Subnet, params); err != nil {
		return fmt.Errorf("update subnet %q on vnet %q: %w", existing.Subnet, vnetID, err)
	}
	return nil
}

// labSnat6EgressWarning reports when a lab asks for network.snat6 on a host
// that looks unable to render it, as the empty string when there is nothing
// to say.
//
// PVE resolves the SNAT egress interface by asking the kernel which route
// reaches 2001:4860:4860::8888. On a host with no IPv6 route at all that
// lookup fails, and SimplePlugin logs "interface for SNAT could not be
// resolved" and renders NO ip6tables rule — the subnet keeps its snat flag
// and nothing masquerades, which is precisely the silent no-op this flag's
// validation exists to prevent. The host's own network config is the only
// part of that this command can see, so the warning is phrased as a
// possibility: a host reaching IPv6 through a router advertisement declares
// no gateway6 anywhere and still renders fine.
//
// A failure to read the node's interfaces is not worth failing the apply
// over — the SDN work already succeeded — so it yields no warning.
func labSnat6EgressWarning(
	ctx context.Context, api *apiclient.APIClient, n config.LabNetwork, node string,
) string {
	if !n.Snat6 || !n.EffectiveIPv6() {
		return ""
	}
	list, err := api.Nodes.ListNetwork(ctx, node, nil)
	if err != nil || list == nil {
		return ""
	}
	ifaces, err := hostnetDecodeInterfaces(*list)
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Gateway6 != "" {
			return ""
		}
	}
	return fmt.Sprintf(
		"WARN: network.snat6 is set, but no interface on node %q declares an IPv6 gateway. PVE picks the "+
			"SNAT egress interface by routing to 2001:4860:4860::8888; if the host has no IPv6 route it "+
			"logs \"interface for SNAT could not be resolved\" and renders no ip6tables rule, leaving the "+
			"subnet flagged for SNAT with nothing masquerading it.", node)
}

// ensureLabSdnVnets ensures every outer SDN vnet a lab's network declares:
// first the primary VnetID/CIDR pair (n.VnetID/.VnetAlias/.VxlanTag/.CIDR/
// .Mgmt.Gateway — today's single-vnet shape, unchanged), then each
// Network.Vnets[] entry in declaration order, each via
// ensureLabSdnVnetSubnet. zoneType is the lab's zone's resolved plugin type
// (from ensureLabSdnZone's return value — no independent lookup here, so the
// zone is probed at most once per apply regardless of how many vnets the lab
// declares); it is converted once, via sdnZoneAllowsVnetTag, into the
// tagAllowed flag passed to every ensureLabSdnVnetSubnet call below, so a
// "simple"-type zone (which rejects the tag parameter) never has one sent
// for any of its vnets. An empty n.VnetID is a caller/config error, not
// silently skipped, since every lab must name a primary vnet; an empty
// Vnets[] entry id is likewise refused, so a malformed extra-vnet entry
// cannot silently no-op instead of failing loud. The IPv4 masquerade policy is
// the lab config's (EffectiveSnat), applied to every vnet's IPv4 subnet.
func ensureLabSdnVnets(ctx context.Context, api *apiclient.APIClient, n config.LabNetwork, zoneType string) error {
	if n.VnetID == "" {
		return fmt.Errorf("lab network vnet_id is empty; cannot ensure an SDN vnet")
	}

	zoneName := labZoneName(n)
	tagAllowed := sdnZoneAllowsVnetTag(zoneType)
	snat := n.EffectiveSnat()

	primaryCIDR6, primaryGw6, err := labPrimaryV6Subnet(n)
	if err != nil {
		return err
	}
	if err := ensureLabSdnVnetSubnet(ctx, api, zoneName, n.VnetID, n.VnetAlias, n.VxlanTag,
		n.CIDR, n.Mgmt.Gateway, primaryCIDR6, primaryGw6, tagAllowed, snat, n.Snat6); err != nil {
		return err
	}

	for i, v := range n.Vnets {
		if v.ID == "" {
			return fmt.Errorf("network.vnets[%d] has an empty id; cannot ensure an SDN vnet", i)
		}
		cidr6, gw6, err := labVnetV6Subnet(n, i)
		if err != nil {
			return err
		}
		if err := ensureLabSdnVnetSubnet(ctx, api, zoneName, v.ID, v.Alias, v.Tag,
			v.CIDR, v.Gateway, cidr6, gw6, tagAllowed, snat, n.Snat6); err != nil {
			return err
		}
	}

	return nil
}

// nodeListContains reports whether node appears verbatim in a
// comma-separated PVE node-name list (e.g. a zone's "nodes" field).
func nodeListContains(nodes, node string) bool {
	for n := range strings.SplitSeq(nodes, ",") {
		if strings.TrimSpace(n) == node {
			return true
		}
	}
	return false
}

// nodeListAdd returns nodes with node appended, comma-separated, unless node
// is already present, in which case nodes is returned unchanged.
func nodeListAdd(nodes, node string) string {
	if nodes == "" {
		return node
	}
	if nodeListContains(nodes, node) {
		return nodes
	}
	return nodes + "," + node
}
