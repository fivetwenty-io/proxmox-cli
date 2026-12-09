package lab

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

// --- net apply ---------------------------------------------------------------

// netApplyVnetOwnershipFixture answers a real `lab net apply wayne` against a
// live simple zone "labs" holding the given vnets, each with the subnets
// given by vnet ID. The zone is not yet scoped to node1, so a run that got
// past the ownership check would update it. With forbidWrites set, every
// write is a test failure.
func netApplyVnetOwnershipFixture(
	t *testing.T, vnets []any, subnets map[string][]any, forbidWrites bool,
) *testhelper.FakePVE {
	t.Helper()
	f := testhelper.NewFakePVE(t)
	if forbidWrites {
		for _, pattern := range []string{"POST /api2/json", "PUT /api2/json", "DELETE /api2/json"} {
			createForbid(f, t, pattern)
		}
		createForbid(f, t, "GET /api2/json/cluster/sdn/dry-run")
	} else {
		f.HandleJSON("PUT /api2/json/cluster/sdn/zones/labs", map[string]any{})
		f.HandleJSON("GET /api2/json/cluster/sdn/dry-run", map[string]any{"frr-diff": "", "interfaces-diff": ""})
	}
	f.HandleJSON("GET /api2/json/cluster/sdn/zones", []any{
		map[string]any{"zone": "labs", "type": "simple", "mtu": 1450, "nodes": ""}})
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets", vnets)
	for _, v := range vnets {
		id, _ := v.(map[string]any)["vnet"].(string)
		list := subnets[id]
		if list == nil {
			list = []any{}
		}
		f.HandleJSON("GET /api2/json/cluster/sdn/vnets/"+id+"/subnets", list)
	}
	return f
}

// ownPrimarySubnets is the subnet list of lab wayne's own primary vnet: its
// IPv4 CIDR with snat, plus its IPv6 block.
func ownPrimarySubnets(t *testing.T, lab *config.Lab) []any {
	t.Helper()
	return []any{
		map[string]any{"subnet": "labwayne-10.10.1.0-24", "cidr": lab.Network.CIDR,
			"gateway": lab.Network.Mgmt.Gateway, "snat": 1, "zone": "labs"},
		createPrimaryV6SubnetRow(t, lab.Network),
	}
}

func TestNetApply_UnparsableLabFile_ForeignVnet_RefusesBeforeAnyChange(t *testing.T) {
	lab := netTestLab("wayne")
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := netApplyVnetOwnershipFixture(t,
		[]any{map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "gamma"}},
		map[string][]any{"labwayne": {map[string]any{"subnet": "labs-10.99.0.0-24", "cidr": "10.99.0.0/24"}}},
		true)
	cmd := buildNetCmd(t, cfgPath, f, "node1")

	_, err := runNetCmd(t, cmd, "apply", "wayne")
	require.Error(t, err)
	assert.ErrorContains(t, err, "refusing to apply the lab's network")
	assert.ErrorContains(t, err, "vnet labwayne already exists")
	assert.ErrorContains(t, err, "lab file "+filepath.Join(labsDir, "gamma.yaml"))
}

func TestNetApply_UnparsableLabFile_ForeignExtraVnet_RefusesNamingOnlyIt(t *testing.T) {
	lab := netTestLab("wayne")
	lab.Network.Vnets = []config.LabVnet{{ID: "extrawy", Alias: "lab-extra", CIDR: "10.20.0.0/24", Gateway: "10.20.0.1"}}
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := netApplyVnetOwnershipFixture(t,
		[]any{
			map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "lab-wayne"},
			map[string]any{"vnet": "extrawy", "zone": "labs", "alias": "other"},
		},
		map[string][]any{"labwayne": ownPrimarySubnets(t, lab)},
		true)
	cmd := buildNetCmd(t, cfgPath, f, "node1")

	_, err := runNetCmd(t, cmd, "apply", "wayne")
	require.Error(t, err)
	assert.ErrorContains(t, err, "vnet extrawy already exists")
	assert.NotContains(t, err.Error(), "labwayne")
}

func TestNetApply_UnparsableLabFile_OwnVnet_Proceeds(t *testing.T) {
	lab := netTestLab("wayne")
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := netApplyVnetOwnershipFixture(t,
		[]any{map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "lab-wayne"}},
		map[string][]any{"labwayne": ownPrimarySubnets(t, lab)},
		false)
	cmd := buildNetCmd(t, cfgPath, f, "node1")

	out, err := runNetCmd(t, cmd, "apply", "wayne")
	require.NoError(t, err, out)
	assert.Contains(t, out, "No pending SDN configuration changes")
	assert.Contains(t, out, configVnetUnparsedConsequence)
}

func TestNetApply_UnparsableLabFile_AbsentVnet_Proceeds(t *testing.T) {
	lab := netTestLab("wayne")
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := netApplyVnetOwnershipFixture(t, []any{}, nil, false)
	f.HandleJSON("POST /api2/json/cluster/sdn/vnets", map[string]any{})
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets/labwayne/subnets", []any{})
	f.HandleJSON("POST /api2/json/cluster/sdn/vnets/labwayne/subnets", map[string]any{})
	cmd := buildNetCmd(t, cfgPath, f, "node1")

	out, err := runNetCmd(t, cmd, "apply", "wayne")
	require.NoError(t, err, "a vnet no one has created yet belongs to no other lab: %s", out)
}

// --- lab create on a lab whose pool already exists ------------------------------

func TestCreate_UnparsableLabFile_ExistingLab_ForeignVnet_Refuses(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetSubnetsFixture(t, true,
		[]any{map[string]any{"zone": "labs", "type": "simple"}},
		[]any{map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "gamma"}},
		map[string][]any{"labwayne": {map[string]any{"subnet": "labs-10.99.0.0-24", "cidr": "10.99.0.0/24"}}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	_, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "refusing to create the lab")
	assert.ErrorContains(t, err, "vnet labwayne already exists")
	assert.ErrorContains(t, err, "lab file "+filepath.Join(labsDir, "gamma.yaml"))
}

func TestCreate_UnparsableLabFile_ExistingLab_ForeignExtraVnet_Refuses(t *testing.T) {
	lab := createTestLab("wayne")
	lab.Network.Vnets = []config.LabVnet{{ID: "extrawy", Alias: "lab-extra", Tag: 5002}}
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetSubnetsFixture(t, true, partialRunZones(),
		[]any{
			map[string]any{"vnet": "labwayne", "zone": "labs", "tag": 5001, "alias": "lab-wayne"},
			map[string]any{"vnet": "extrawy", "zone": "labs", "tag": 7777, "alias": "other"},
		},
		map[string][]any{"labwayne": {map[string]any{"subnet": "labs-x", "cidr": lab.Network.CIDR}}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	_, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.Error(t, err, "a rerun must not add subnets to another lab's extra vnet")
	assert.ErrorContains(t, err, "vnet extrawy already exists")
	assert.NotContains(t, err.Error(), "labwayne already")
}

func TestCreate_UnparsableLabFile_ExistingLab_OwnVnet_Proceeds(t *testing.T) {
	lab := createTestLab("wayne")
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetSubnetsFixture(t, true, partialRunZones(),
		[]any{map[string]any{"vnet": "labwayne", "zone": "labs", "tag": 5001, "alias": "lab-wayne"}},
		map[string][]any{"labwayne": {map[string]any{"subnet": "labs-x", "cidr": lab.Network.CIDR}}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	out, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.NoError(t, err, "re-running create on a lab whose vnet is its own is unaffected: %s", out)
}

// --- lab scale -------------------------------------------------------------------

// scaleGrowMembers is the pool membership of a two-node lab wayne, which a
// grow to three nodes extends.
func scaleGrowMembers() []map[string]any {
	return []map[string]any{
		{"id": "qemu/9200", "node": "node1", "type": "qemu", "vmid": 9200, "name": "lab-wayne-0"},
		{"id": "qemu/9201", "node": "node1", "type": "qemu", "vmid": 9201, "name": "lab-wayne-1"},
	}
}

func TestScale_UnparsableLabFile_ForeignVnet_RefusesBeforeAnyChange(t *testing.T) {
	lab := scaleTestLab("wayne", 1, "")
	cmd, fake, f := scaleDatasetRefusalFixtureWithFiles(t, lab, samplePvecmStatusWithQdevice, scaleGrowMembers(),
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f.HandleJSON("GET /api2/json/cluster/sdn/zones", []any{map[string]any{"zone": "labs", "type": "simple"}})
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets", []any{
		map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "gamma"}})
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets/labwayne/subnets", []any{
		map[string]any{"subnet": "labs-10.99.0.0-24", "cidr": "10.99.0.0/24"}})

	_, err := runGuestCmd(t, cmd, "wayne", "--nodes", "3", "--node", "node1", "--yes")
	require.Error(t, err)
	assert.ErrorContains(t, err, "refusing to scale the lab")
	assert.ErrorContains(t, err, "vnet labwayne already exists")
	assert.ErrorContains(t, err, "gamma.yaml")
	require.Len(t, fake.Calls, 1, "only the membership probe; no pvecm qdevice remove, no join")
	assert.Empty(t, identityProbes(t, cli.GetDeps(cmd)), "the refusal comes before the dataset identity check")
}

func TestScale_UnparsableLabFile_OwnVnet_PassesTheVnetCheck(t *testing.T) {
	lab := scaleTestLab("wayne", 1, "")
	cmd, fake, f := scaleDatasetRefusalFixtureWithFiles(t, lab, samplePvecmStatusWithQdevice, scaleGrowMembers(),
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f.HandleJSON("GET /api2/json/cluster/sdn/zones", []any{map[string]any{"zone": "labs", "type": "simple"}})
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets", []any{
		map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "lab-wayne"}})

	_, err := runGuestCmd(t, cmd, "wayne", "--nodes", "3", "--node", "node1", "--yes")
	require.Error(t, err, "the fixture's dataset target answers as another machine")
	assert.NotContains(t, err.Error(), "already exists", "the lab's own vnet must pass the ownership check")
	assert.ErrorContains(t, err, `reached a machine named "pve7"`)
	require.Len(t, fake.Calls, 1)
}

// --- naming unparsable entries -----------------------------------------------------

func TestUnparsedEntryList_DescribesFilesAndInlineEntries(t *testing.T) {
	got := unparsedEntryList([]config.UnparsedLabFile{
		{Name: "gamma", Path: "/labs.d/gamma.yaml"},
		{Name: "a", Path: "config.yml (inline)", Inline: true, Key: "a"},
	})
	assert.Equal(t, `lab file /labs.d/gamma.yaml (lab "gamma"), inline lab entry "a" in config.yml`, got)
	assert.NotContains(t, got, "lab file config.yml")
}
