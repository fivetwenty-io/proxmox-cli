package lab

import (
	"context"
	"fmt"
	"strings"

	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/cluster"
	"github.com/fivetwenty-io/proxmox-cli/internal/apiclient"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// labVnetChange names the verb that would change a lab's outer vnets, for the
// refusal unparsedVnetOwnershipRefusal returns. action completes "refusing
// to", and verb is the pmx subcommand to run again once the cause is fixed.
type labVnetChange struct {
	action string
	verb   string
}

var (
	vnetChangeCreate   = labVnetChange{action: "create the lab", verb: "lab create"}
	vnetChangeNetApply = labVnetChange{action: "apply the lab's network", verb: "lab net apply"}
	vnetChangeScale    = labVnetChange{action: "scale the lab", verb: "lab scale"}
)

// labConfiguredVnet is one outer vnet a lab configures, with the values the
// ownership check compares against the live vnet of the same ID.
type labConfiguredVnet struct {
	id, alias, cidr string
	tag             int
}

// labConfiguredVnets returns the lab's primary vnet followed by each
// network.vnets entry, in config order.
func labConfiguredVnets(n config.LabNetwork) []labConfiguredVnet {
	vnets := make([]labConfiguredVnet, 0, len(n.Vnets)+1)
	vnets = append(vnets, labConfiguredVnet{id: n.VnetID, alias: n.VnetAlias, cidr: n.CIDR, tag: n.VxlanTag})
	for _, v := range n.Vnets {
		vnets = append(vnets, labConfiguredVnet{id: v.ID, alias: v.Alias, cidr: v.CIDR, tag: v.Tag})
	}
	return vnets
}

// unparsedVnetOwnershipRefusal refuses a verb that would create, update, or
// add subnets to the lab's outer vnets while some lab entry could not be
// parsed, when one of those vnets already exists live and does not look like
// this lab's own. The vnet collision check cannot see a broken entry's vnets,
// and vnet IDs derive from the first characters of a lab's name, so the live
// vnet may belong to that lab. Updating its tag or alias, or adding a subnet
// to it, would then change another lab's network.
//
// A live vnet counts as this lab's own when its zone equals zoneName, its tag
// equals the tag this lab configures for it when the zone takes tags
// (tagAllowed), its alias equals the alias this lab configures for it, if
// any, and its subnets are either empty or include one whose CIDR equals the
// CIDR this lab configures for the vnet. An empty subnet list covers a first
// create that stopped after the vnet step and before the subnet step. The
// subnet check applies in every zone type: a simple zone takes no tags, and
// every lab shares the default one, so without it any vnet with the same ID
// would pass. That match is what lets a create rerun, a scale, and a net apply
// keep reconciling the lab's own vnets.
//
// live is the cluster's current vnet list. A failure to list a vnet's
// subnets is returned, not guessed around. It returns nil when every entry
// parsed, which is when the collision check already sees every lab's vnets.
func unparsedVnetOwnershipRefusal(
	ctx context.Context, ac *apiclient.APIClient, set *config.LabSet, eff *config.Lab,
	zoneName string, tagAllowed bool, live cluster.ListSdnVnetsResponse, change labVnetChange,
) error {
	if set == nil || len(set.Unparsed) == 0 {
		return nil
	}
	var foreign []string
	for _, w := range labConfiguredVnets(eff.Network) {
		if w.id == "" {
			continue
		}
		state, found, err := findSdnVnet(live, w.id)
		if err != nil {
			return fmt.Errorf("decode SDN vnet list: %w", err)
		}
		if !found {
			continue
		}
		own, err := liveVnetIsLabsOwn(ctx, ac, state, w, zoneName, tagAllowed)
		if err != nil {
			return err
		}
		if !own {
			foreign = append(foreign, w.id)
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	exists, it := "vnet "+foreign[0]+" already exists and does not", "it"
	if len(foreign) > 1 {
		exists, it = "vnets "+strings.Join(foreign, ", ")+" already exist and do not", "them"
	}
	return fmt.Errorf(
		"lab %q: refusing to %s, because %s match this lab's zone, tag, alias, and subnet, and these lab "+
			"entries could not be parsed, so pmx cannot tell whether one of them owns %s: %s; fix or remove "+
			"each entry (`pmx lab config show <name>` prints its error), or give this lab a vnet ID no other "+
			"lab uses, then run `pmx %s` again",
		eff.Name, change.action, exists, it, unparsedEntryList(set.Unparsed), change.verb)
}

// liveVnetIsLabsOwn reports whether the live vnet state matches the vnet w
// this lab configures, by the rule unparsedVnetOwnershipRefusal describes.
func liveVnetIsLabsOwn(
	ctx context.Context, ac *apiclient.APIClient, state sdnVnetState, w labConfiguredVnet,
	zoneName string, tagAllowed bool,
) (bool, error) {
	if state.Zone != zoneName {
		return false, nil
	}
	if tagAllowed && w.tag != 0 && int(state.Tag) != w.tag {
		return false, nil
	}
	if w.alias != "" && state.Alias != w.alias {
		return false, nil
	}
	subnets, err := createListVnetSubnets(ctx, ac, w.id, true)
	if err != nil {
		return false, fmt.Errorf("check subnets of existing vnet %q: %w", w.id, err)
	}
	if len(subnets) == 0 {
		return true, nil
	}
	_, hasCIDR, err := findSdnSubnet(subnets, w.cidr)
	if err != nil {
		return false, fmt.Errorf("decode SDN subnet list of vnet %q: %w", w.id, err)
	}
	return hasCIDR, nil
}

// unparsedVnetOwnershipPreflight runs unparsedVnetOwnershipRefusal for a verb
// that has not read the live SDN state yet (net apply and scale). It reads
// the lab's zone, to learn whether its vnets take tags, and the live vnet
// list. A zone that does not exist yet is taken as the type the verb would
// create it as. It makes no API call when every lab entry parsed.
func unparsedVnetOwnershipPreflight(
	ctx context.Context, ac *apiclient.APIClient, set *config.LabSet, eff *config.Lab, change labVnetChange,
) error {
	if set == nil || len(set.Unparsed) == 0 {
		return nil
	}
	zoneName := labZoneName(eff.Network)
	zones, err := ac.Cluster.ListSdnZones(ctx, &cluster.ListSdnZonesParams{})
	if err != nil {
		return fmt.Errorf("list SDN zones: %w", err)
	}
	zoneType := labZoneType(eff.Network)
	if zones != nil {
		zone, found, zerr := findSdnZone(*zones, zoneName)
		if zerr != nil {
			return fmt.Errorf("decode SDN zone list: %w", zerr)
		}
		if found {
			zoneType = zone.Type
		}
	}
	vnets, err := ac.Cluster.ListSdnVnets(ctx, &cluster.ListSdnVnetsParams{})
	if err != nil {
		return fmt.Errorf("list SDN vnets: %w", err)
	}
	var live cluster.ListSdnVnetsResponse
	if vnets != nil {
		live = *vnets
	}
	return unparsedVnetOwnershipRefusal(ctx, ac, set, eff, zoneName, sdnZoneAllowsVnetTag(zoneType), live, change)
}
