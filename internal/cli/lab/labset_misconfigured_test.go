package lab

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

// --- misconfigured export owner -------------------------------------------

// misconfiguredOwnerLabs is aliasTestLabs with the owner failing validation.
func misconfiguredOwnerLabs() map[string]*config.Lab {
	owner, member := aliasTestLabs()
	owner.Topology = config.LabTopology{Nodes: 9}
	return map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}
}

func TestNfsAttach_MisconfiguredExportOwner_RefusesBeforeAnySSH(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: misconfiguredOwnerLabs()})

	for _, args := range [][]string{{"attach", "pvecpiaz2", "--dry-run"}, {"attach", "pvecpiaz2"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd, fake := buildGuestSSHCmd(t, path, newNfsCmd())
			_, _, err := runGuestCmdSplit(cmd, args...)
			require.Error(t, err)
			assert.ErrorContains(t, err, `its NFS export owner "pvecpi" is misconfigured`)
			assert.ErrorContains(t, err, "topology.nodes 9 is out of range")
			var labErr *config.LabConfigError
			assert.True(t, errors.As(err, &labErr), "the owner's own error is wrapped: %T", err)
			assert.Empty(t, fake.Calls)
		})
	}
}

func TestNfsDetach_MisconfiguredExportOwner_MemberStillDetaches(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: misconfiguredOwnerLabs()})
	cmd, fake := buildGuestSSHCmd(t, path, newNfsCmd())

	stdout, _, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stdout, "pvesm remove nfs-images")
	assert.Empty(t, fake.Calls)
}

func TestScale_MisconfiguredExportOwner_RefusesBeforeAnyCall(t *testing.T) {
	owner := badTopologyLab("owner")
	member := scaleTestLab("wayne", 1, "")
	member.Storage.NFSExport = "owner"
	path := writeConfig(t, &config.Config{Labs: map[string]*config.Lab{"owner": owner, "wayne": member}})

	for _, args := range [][]string{
		{"wayne", "--nodes", "2", "--dry-run"},
		{"wayne", "--nodes", "2", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := testhelper.NewFakePVE(t)
			for _, pattern := range []string{"GET /api2/json", "POST /api2/json", "PUT /api2/json", "DELETE /api2/json"} {
				createForbid(f, t, pattern)
			}
			cmd, fake := buildGuestSSHAndAPICmd(t, path, f, newScaleCmd())

			_, _, err := runGuestCmdSplit(cmd, args...)
			require.Error(t, err)
			assert.ErrorContains(t, err, `its NFS export owner "owner" is misconfigured`)
			assert.Empty(t, fake.Calls, "the refusal must come before any ssh call")
		})
	}
}

// --- misconfigured member without a usable subnet ---------------------------

// subnetlessMemberLabs is aliasTestLabs plus a third member, pvecpiaz3, that
// fails validation and whose mgmt subnet cannot be resolved.
func subnetlessMemberLabs() map[string]*config.Lab {
	owner, member := aliasTestLabs()
	broken := multiNodeTestLab("pvecpiaz3", 1, "")
	broken.Network.Mgmt = config.LabMgmt{Subnet: "not-a-cidr"}
	broken.Topology = config.LabTopology{Nodes: 9}
	broken.Storage.NFSExport = "pvecpi"
	return map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member, "pvecpiaz3": broken}
}

func TestNfsAttach_MisconfiguredMemberWithoutSubnet_KeepsLiveACLEntries(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t, &config.Config{Labs: subnetlessMemberLabs()}, nil)
	fake := aclTestAttachFake(aclTestLiveWithExtra)

	_, stderr, err := runACLTestAttach(t, cfgPath, fake)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(fake.Calls), 7)
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aclTestUnionWithExtra,
		"tank/nfs/labs/pvecpi/images"), fake.Calls[4].Args, "the live entries must survive")
	assert.Equal(t, 1, strings.Count(stderr, "note: kept every existing entry in the rw ACL of "+
		"tank/nfs/labs/pvecpi/images and tank/nfs/labs/pvecpi/backup"), "stderr: %s", stderr)
	assert.Contains(t, stderr, `misconfigured member lab "pvecpiaz3" has no usable mgmt subnet`)
}

func TestNfsDetach_MisconfiguredMemberWithoutSubnet_SkipsACLNarrowing(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: subnetlessMemberLabs()})
	cmd, fake := buildGuestSSHCmd(t, path, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stdout, "pvesm remove nfs-images")
	assert.Contains(t, stdout, "skip (rw ACL left as it was")
	assert.NotContains(t, stdout, "zfs set sharenfs")
	assert.Equal(t, 1, strings.Count(stderr, "note: left the rw ACL of tank/nfs/labs/pvecpi/images and "+
		"tank/nfs/labs/pvecpi/backup as it was"), "stderr: %s", stderr)
	assert.Contains(t, stderr, `misconfigured member lab "pvecpiaz3" has no usable mgmt subnet`)
	assert.Empty(t, fake.Calls)
}

func TestNfsExportOwnerMemberCIDRs_ValidMemberWithoutSubnet_StillFails(t *testing.T) {
	owner, member := aliasTestLabs()
	member.Name = "pvecpiaz2"
	member.Network.Mgmt = config.LabMgmt{Subnet: "not-a-cidr"}
	eo := &nfsExportOwner{owner: owner, members: []*config.Lab{owner, member}}

	_, _, err := eo.memberCIDRs(eo.members)
	require.Error(t, err)
	assert.ErrorContains(t, err, `resolve lab "pvecpiaz2"'s mgmt /24`)
}

// --- vnets of an unparsable lab file -----------------------------------------

func TestConfigAdd_UnparsableLabFile_NotesVnetCheckAndWrites(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t, &config.Config{},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	stdout, stderr, err := runConfigCmdSplit(t, cfgPath, "add", "delta", "--vxlan-tag", "5003", "--cidr", "10.110.0.0/16")
	require.NoError(t, err, "stdout: %s", stdout)
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml"))
	assert.Contains(t, stderr, configVnetUnparsedConsequence)
	assert.FileExists(t, filepath.Join(labsDir, "delta.yaml"))
}

func TestNetApply_UnparsableLabFile_NotesAndContinues(t *testing.T) {
	f := testhelper.NewFakePVE(t)
	var dryRunRec []netRecordedRequest
	netRecord(f, &dryRunRec, nil, "dry-run", "GET /api2/json/cluster/sdn/dry-run",
		map[string]any{"frr-diff": "+would create lab wayne", "interfaces-diff": ""}, 200)

	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": netTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := buildNetCmd(t, cfgPath, f, "node1")

	out, err := runNetCmd(t, cmd, "apply", "wayne", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, out, "would create lab wayne")
	assert.Contains(t, out, filepath.Join(labsDir, "gamma.yaml"))
	assert.Contains(t, out, configVnetUnparsedConsequence)
	assert.Greater(t, strings.Index(out, "note:"), strings.Index(out, "would create lab wayne"),
		"the note follows the command's output")
}

// createExistingVnetFixture answers a create dry-run for lab wayne whose vnet
// labwayne already exists, with the resource pool present or not.
func createExistingVnetFixture(t *testing.T, poolExists bool) *testhelper.FakePVE {
	t.Helper()
	return createLiveVnetFixture(t, poolExists, []any{}, []any{map[string]any{"vnet": "labwayne", "zone": "labs"}})
}

// createLiveVnetFixture is createExistingVnetFixture with the live SDN zones
// and vnets given, answering an empty subnet list for each live vnet.
func createLiveVnetFixture(t *testing.T, poolExists bool, zones, vnets []any) *testhelper.FakePVE {
	t.Helper()
	return createLiveVnetSubnetsFixture(t, poolExists, zones, vnets, nil)
}

// createLiveVnetSubnetsFixture is createLiveVnetFixture with the live subnet
// list of chosen vnets given by vnet ID; any other vnet has no subnets.
func createLiveVnetSubnetsFixture(
	t *testing.T, poolExists bool, zones, vnets []any, subnets map[string][]any,
) *testhelper.FakePVE {
	t.Helper()
	f := testhelper.NewFakePVE(t)
	for _, pattern := range []string{"POST /api2/json", "PUT /api2/json", "DELETE /api2/json"} {
		createForbid(f, t, pattern)
	}
	f.HandleJSON("GET /api2/json/cluster/sdn/zones", zones)
	f.HandleJSON("GET /api2/json/cluster/sdn/vnets", vnets)
	for _, v := range vnets {
		id, _ := v.(map[string]any)["vnet"].(string)
		list := subnets[id]
		if list == nil {
			list = []any{}
		}
		f.HandleJSON("GET /api2/json/cluster/sdn/vnets/"+id+"/subnets", list)
	}
	f.HandleJSON("GET /api2/json/storage", []any{map[string]any{"storage": "tank", "type": "zfspool", "pool": "tank"}})
	pools := []any{}
	if poolExists {
		pools = append(pools, map[string]any{"poolid": "lab-wayne"})
	}
	f.HandleJSON("GET /api2/json/pools", pools)
	createPoolNotFoundRoute(f, "lab-wayne")
	f.HandleJSON("GET /api2/json/nodes/node1/qemu", []any{})
	createForbid(f, t, "GET /api2/json/cluster/nextid")
	return f
}

func TestCreate_UnparsableLabFile_ExistingVnet_FreshLab_Refuses(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := buildCreateCmd(t, cfgPath, createExistingVnetFixture(t, false), "node1")

	_, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "vnet labwayne already exists")
	assert.ErrorContains(t, err, filepath.Join(labsDir, "gamma.yaml"))
}

func TestCreate_UnparsableLabFile_ExistingVnet_ExistingLab_Proceeds(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := buildCreateCmd(t, cfgPath, createExistingVnetFixture(t, true), "node1")

	out, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.NoError(t, err, "re-running create on a lab whose pool exists is unaffected: %s", out)
}

// partialRunZones is a live vxlan zone, so vnet tags apply.
func partialRunZones() []any {
	return []any{map[string]any{"zone": "labs", "type": "vxlan"}}
}

func TestCreate_UnparsableLabFile_PartialRunVnet_MatchingZoneAndTag_Proceeds(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetFixture(t, false, partialRunZones(), []any{
		map[string]any{"vnet": "labwayne", "zone": "labs", "tag": 5001, "alias": "lab-wayne"}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	out, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.NoError(t, err, "a vnet left by this lab's own earlier run does not block create: %s", out)
}

func TestCreate_UnparsableLabFile_ExistingVnet_DifferentTag_Refuses(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetFixture(t, false, partialRunZones(), []any{
		map[string]any{"vnet": "labwayne", "zone": "labs", "tag": 5999, "alias": "lab-wayne"}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	_, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "vnet labwayne already exists")
}

// simpleZoneSubnetCreate runs a create dry-run for lab wayne against a live
// simple-zone vnet labwayne carrying the given subnets.
func simpleZoneSubnetCreate(t *testing.T, subnets []any) (string, error) {
	t.Helper()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetSubnetsFixture(t, false,
		[]any{map[string]any{"zone": "labs", "type": "simple"}},
		[]any{map[string]any{"vnet": "labwayne", "zone": "labs", "alias": "lab-wayne"}},
		map[string][]any{"labwayne": subnets})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")
	return runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
}

func TestCreate_UnparsableLabFile_SimpleZone_DifferentSubnetCIDR_Refuses(t *testing.T) {
	_, err := simpleZoneSubnetCreate(t, []any{
		map[string]any{"subnet": "labs-192.168.99.0-24", "cidr": "192.168.99.0/24", "zone": "labs"}})
	require.Error(t, err)
	assert.ErrorContains(t, err, "vnet labwayne already exists")
}

func TestCreate_UnparsableLabFile_SimpleZone_MatchingSubnetCIDR_Proceeds(t *testing.T) {
	cidr := createTestLab("wayne").Network.CIDR
	out, err := simpleZoneSubnetCreate(t, []any{
		map[string]any{"subnet": "labs-x", "cidr": cidr, "zone": "labs"}})
	require.NoError(t, err, "a vnet whose subnet is this lab's CIDR is its own: %s", out)
}

func TestCreate_UnparsableLabFile_SimpleZone_NoSubnets_Proceeds(t *testing.T) {
	out, err := simpleZoneSubnetCreate(t, nil)
	require.NoError(t, err, "a vnet with no subnets is a partial run's own: %s", out)
}

func TestCreate_UnparsableLabFile_ExtraVnetCollision_Refuses(t *testing.T) {
	lab := createTestLab("wayne")
	lab.Network.Vnets = []config.LabVnet{{ID: "extrawy", Alias: "lab-extra", Tag: 5002}}
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f := createLiveVnetFixture(t, false, partialRunZones(), []any{
		map[string]any{"vnet": "labwayne", "zone": "labs", "tag": 5001, "alias": "lab-wayne"},
		map[string]any{"vnet": "extrawy", "zone": "labs", "tag": 7777, "alias": "other"}})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")

	_, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "vnet extrawy already exists")
	assert.NotContains(t, err.Error(), "labwayne already")
}

func TestScaleDatasetCheck_SkipsUnparsedVnetRefusal(t *testing.T) {
	assert.True(t, scaleDatasetCheck.skipVnetRefusal)
	assert.False(t, createDatasetCheck{verb: "lab create"}.skipVnetRefusal)
}

func TestCreate_AllLabsParse_ExistingVnet_FreshLab_Proceeds(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": createTestLab("wayne")}}, nil)
	cmd := buildCreateCmd(t, cfgPath, createExistingVnetFixture(t, false), "node1")

	out, err := runCreateCmd(t, cmd, "wayne", "--node", "node1", "--dry-run")
	require.NoError(t, err, out)
}

// --- note ordering -------------------------------------------------------------

func TestNfsAttach_DryRun_NoteFollowsOutput(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": multiNodeTestLab("wayne", 1, "")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, _ := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	out, err := runGuestCmd(t, cmd, "attach", "wayne", "--dry-run")
	require.NoError(t, err)
	require.Contains(t, out, "note:")
	assert.Greater(t, strings.Index(out, "note:"), strings.Index(out, "pvesm add nfs nfs-images"),
		"the note follows the command's output: %s", out)
}

func TestNfsDetach_DryRun_NoteFollowsOutput(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, _ := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	out, err := runGuestCmd(t, cmd, "detach", "pvecpiaz2", "--dry-run")
	require.NoError(t, err)
	require.Contains(t, out, "note:")
	assert.Greater(t, strings.Index(out, "note:"), strings.Index(out, "pvesm remove nfs-images"),
		"the note follows the command's output: %s", out)
}

// --- inline lab with a type error ----------------------------------------------

func TestConfigShow_GoodLab_WorksWhileInlineSiblingHasTypeError(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"labs:\n  good:\n    mode: nested\n  bad:\n    mode: nested\n    topology:\n      nodes: abc\n"), 0o600))

	stdout, stderr, err := runConfigCmdSplit(t, cfgPath, "show", "good")
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "config.yml (inline)")
	assert.Empty(t, stderr)

	_, _, err = runConfigCmdSplit(t, cfgPath, "show", "bad")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "bad" in config.yml (inline) is misconfigured`)
	assert.ErrorContains(t, err, "[7:14]")
}
