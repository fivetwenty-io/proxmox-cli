package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/exec"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

// brokenLabFileBody is a lab file with a YAML syntax error, so nothing about
// the lab it was meant to define can be read.
const brokenLabFileBody = "mode: [nested\n"

// writeConfigWithLabFiles writes cfg (with labs_dir set to labs.d) as a 0600
// config.yml under a fresh temp dir, then writes each files entry as
// labs.d/<key> with the given body. It returns the config path and the
// labs.d directory.
func writeConfigWithLabFiles(t *testing.T, cfg *config.Config, files map[string]string) (cfgPath, labsDir string) {
	t.Helper()

	cfg.LabsDir = "labs.d"
	cfgPath = writeConfig(t, cfg)
	labsDir = filepath.Join(filepath.Dir(cfgPath), "labs.d")
	require.NoError(t, os.MkdirAll(labsDir, 0o700))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(labsDir, name), []byte(body), 0o600))
	}
	return cfgPath, labsDir
}

// badTopologyLab is a lab that parses but fails validation, because nine
// nodes is outside the supported range.
func badTopologyLab(name string) *config.Lab {
	lab := cleanLab(name)
	lab.Topology = config.LabTopology{Nodes: 9}
	return lab
}

// runGuestCmdSplit is runGuestCmd with stdout and stderr captured apart.
func runGuestCmdSplit(cmd *cobra.Command, args ...string) (stdout, stderr string, err error) {
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errBuf.String(), err
}

// runConfigCmdSplit is runConfigCmd with stdout and stderr captured apart.
func runConfigCmdSplit(t *testing.T, cfgPath string, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	t.Setenv("PMX_OUTPUT", "table")
	t.Setenv("PMX_NODE", "")
	t.Setenv("PMX_CONTEXT", "")

	root, cleanup := cli.NewRootCmd("pmx")
	defer cleanup()
	root.SetContext(context.Background())
	root.AddCommand(newConfigCmd())

	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(append([]string{"--config", cfgPath, "config"}, args...))
	err = root.Execute()
	return out.String(), errBuf.String(), err
}

// --- lab list ---------------------------------------------------------------

func TestList_MisconfiguredLabs_GoodRowsOnStdout_DetailedErrorsOnStderr_ExitsZero(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	handleClusterResources(f, map[string]any{
		"vmid": 100, "node": "pve1", "pool": "lab-alpha", "name": "lab-alpha-0", "status": "running", "type": "qemu",
	})

	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha"), "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	loaded, err := config.Load(cfgPath)
	require.NoError(t, err)
	deps := &cli.Deps{Cfg: loaded, ConfigPath: cfgPath, API: ac, Out: output.New(), Format: output.FormatJSON}

	stdout, stderr, err := execLifecycleSplit(newListCmd(), deps)
	require.NoError(t, err, "misconfigured labs must not fail the list")

	var table jsonTable
	require.NoError(t, json.Unmarshal([]byte(stdout), &table), "stdout must stay valid JSON: %s", stdout)
	require.Len(t, table.Rows, 1)
	assert.Equal(t, []string{"alpha", "lab-alpha", "1", "100", "pve1", "running"}, table.Rows[0])

	assert.Contains(t, stderr, `lab "beta" in config.yml (inline) is misconfigured:`)
	assert.Contains(t, stderr, "  - topology.nodes 9 is out of range")
	gammaPath := filepath.Join(labsDir, "gamma.yaml")
	assert.Contains(t, stderr, `lab "gamma" in `+gammaPath+` is misconfigured:`)
	assert.Contains(t, stderr, "is not valid YAML")
	assert.Less(t, strings.Index(stderr, `lab "beta"`), strings.Index(stderr, `lab "gamma"`),
		"errors print in lab-name order")
	assert.NotContains(t, stderr, `lab "alpha"`)
}

// --- targeted verbs -----------------------------------------------------------

func TestResolveLab_GoodLabResolvesDespiteMisconfiguredSiblings(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha"), "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := newCmdWithDeps(t, cfgPath)

	lab, err := resolveLab(cmd, "alpha")
	require.NoError(t, err)
	assert.Equal(t, "alpha", lab.Name)

	lab, err = resolveLabForMutate(cmd, "alpha")
	require.NoError(t, err)
	assert.Equal(t, "alpha", lab.Name)
}

func TestResolveLab_MisconfiguredLab_ReturnsItsDetailedError(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha"), "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := newCmdWithDeps(t, cfgPath)

	_, err := resolveLabForMutate(cmd, "beta")
	var labErr *config.LabConfigError
	require.True(t, errors.As(err, &labErr), "got %T: %v", err, err)
	assert.Equal(t, "beta", labErr.Name)
	assert.ErrorContains(t, err, "config.yml (inline)")
	assert.ErrorContains(t, err, "topology.nodes 9 is out of range")
	assert.NotContains(t, err.Error(), "gamma", "only the targeted lab's error is reported")

	_, err = resolveLab(cmd, "gamma")
	require.True(t, errors.As(err, &labErr))
	assert.ErrorContains(t, err, filepath.Join(labsDir, "gamma.yaml"))
	assert.NotContains(t, err.Error(), "beta")
}

func TestResolveLab_NotFound_ListsMisconfiguredNamesSeparately(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha"), "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := newCmdWithDeps(t, cfgPath)

	_, err := resolveLab(cmd, "missing")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "missing" not found; available: alpha;`)
	assert.ErrorContains(t, err, "misconfigured, and not usable until fixed: beta, gamma")
}

func TestConfigShow_GoodLab_PrintsNothingAboutMisconfiguredSibling(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha"), "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	stdout, stderr, err := runConfigCmdSplit(t, cfgPath, "show", "alpha")
	require.NoError(t, err)
	assert.Contains(t, stdout, "config.yml (inline)")
	assert.Contains(t, stdout, "labalpha")
	assert.Empty(t, stderr)
}

func TestConfigShow_MisconfiguredLab_ReturnsDetailedError(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	stdout, _, err := runConfigCmdSplit(t, cfgPath, "show", "gamma")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "gamma" in `+filepath.Join(labsDir, "gamma.yaml")+` is misconfigured:`)
	assert.ErrorContains(t, err, "is not valid YAML")
	assert.Empty(t, stdout)
}

// --- lab config add -----------------------------------------------------------

func TestConfigAdd_AnotherLabMisconfigured_WritesWithoutForce(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	_, err := runConfigCmd(t, cfgPath, "add", "delta", "--vxlan-tag", "5003", "--cidr", "10.110.0.0/16")
	require.NoError(t, err)
	_, statErr := os.Stat(filepath.Join(labsDir, "delta.yaml"))
	require.NoError(t, statErr)
}

func TestConfigAdd_MisconfiguredNameExists_RefusesWithoutForce(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t, &config.Config{},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	// The broken file names no lab, so it is filed under its filename stem,
	// gamma.
	_, err := runConfigCmd(t, cfgPath, "add", "gamma", "--vxlan-tag", "5004", "--cidr", "10.111.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, `a lab named "gamma" is already defined, though misconfigured`)
	assert.ErrorContains(t, err, filepath.Join(labsDir, "gamma.yaml"))

	cfgPath, _ = writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"beta": badTopologyLab("beta")}}, nil)
	_, err = runConfigCmd(t, cfgPath, "add", "beta", "--vxlan-tag", "5004", "--cidr", "10.111.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, `a lab named "beta" is already defined, though misconfigured`)
	assert.ErrorContains(t, err, "topology.nodes 9")
}

func TestConfigAdd_VnetIDCollidesWithMisconfiguredLab_Refused(t *testing.T) {
	bad := badTopologyLab("beta")
	bad.Network.VnetID = "shared"
	cfgPath, _ := writeConfigWithLabFiles(t, &config.Config{Labs: map[string]*config.Lab{"beta": bad}}, nil)

	_, err := runConfigCmd(t, cfgPath, "add", "delta",
		"--vnet-id", "shared", "--vxlan-tag", "5003", "--cidr", "10.110.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, `vnet ID "shared"`)
	assert.ErrorContains(t, err, `lab "beta"`)
}

// --- NFS export membership --------------------------------------------------

func TestNfsDetach_OwnerWarnsWhileALabFileIsUnparsable(t *testing.T) {
	lab := multiNodeTestLab("wayne", 1, "")
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "wayne", "--yes")
	require.NoError(t, err, "an owner detach changes nothing on the server, so it proceeds")
	assert.Contains(t, stdout, "removed")
	assert.Contains(t, stderr, "warning: lab \"wayne\" owns the NFS export tank/nfs/labs/wayne")
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
	assert.Contains(t, stderr, "do not destroy tank/nfs/labs/wayne until each entry is fixed")
	require.Len(t, fake.Calls, 6, "only the client-side probes and removes")
	for _, call := range fake.Calls {
		assert.NotContains(t, strings.Join(call.Args, " "), "sharenfs")
	}
}

func TestNfsDetach_OwnerWithMisconfiguredMember_Refuses(t *testing.T) {
	owner, member := aliasTestLabs()
	member.Topology = config.LabTopology{Nodes: 9}
	path := writeConfig(t, &config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}})
	cmd, fake := buildGuestSSHCmd(t, path, newNfsCmd())

	_, err := runGuestCmd(t, cmd, "detach", "pvecpi", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "cannot detach")
	assert.ErrorContains(t, err, "pvecpiaz2", "a member whose config fails validation still depends on the export")
	assert.Empty(t, fake.Calls)
}

func TestNfsDetach_MemberProceedsWithOneNoteAboutUnparsableFile(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stdout, "pvesm remove nfs-images")
	assert.Contains(t, stdout, "skip (rw ACL left as it was")
	assert.NotContains(t, stdout, "zfs set sharenfs", "the ACL narrowing step is skipped")
	assert.Equal(t, 1, strings.Count(stderr, "note: pmx leaves the rw ACL of tank/nfs/labs/pvecpi/images and "+
		"tank/nfs/labs/pvecpi/backup as it is"), "stderr: %s", stderr)
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
	assert.Empty(t, fake.Calls)
}

func TestNfsAttach_DryRun_NotesUnparsableFileOnceAndProceeds(t *testing.T) {
	lab := multiNodeTestLab("wayne", 1, "")
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab, "beta": badTopologyLab("beta")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "attach", "wayne", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stdout, "pvesm add nfs nfs-images")
	assert.Contains(t, stdout, "ensure tank/nfs/labs/wayne/images's sharenfs rw= list includes @"+
		nfsServerTestMgmtCIDR+", keeping every existing entry")
	assert.NotContains(t, stdout, "zfs set sharenfs=rw=")
	assert.Equal(t, 1, strings.Count(stderr, "note: pmx keeps every existing entry in the rw ACL of "+
		"tank/nfs/labs/wayne/images and tank/nfs/labs/wayne/backup"), "stderr: %s", stderr)
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
	assert.NotContains(t, stderr, `lab "beta"`, "a misconfigured lab that parsed needs no note")
	assert.Empty(t, fake.Calls)
}

// --- NFS rw ACL with an unparsable lab file ----------------------------------

// aclTestLiveWithExtra is a live rw ACL holding the owner's subnet plus
// 10.10.9.0/24, which no lab pmx can parse claims. It stands in for the
// subnet of a lab whose file is broken.
const aclTestLiveWithExtra = "rw=@10.10.1.0/24:@10.10.9.0/24,no_root_squash,no_subtree_check,sec=sys"

// aclTestUnionWithExtra is the union of aclTestLiveWithExtra and both alias
// labs' subnets.
const aclTestUnionWithExtra = "rw=@10.10.1.0/24:@10.10.2.0/24:@10.10.9.0/24,no_root_squash,no_subtree_check,sec=sys"

// aclTestAttachFake scripts a member attach whose images and backup datasets
// already exist and whose live rw ACLs are both live.
func aclTestAttachFake(live string) *exec.FakeRunner {
	return exec.Fake(
		exec.FakeResponse{},                                   // zfs list images: exists
		exec.FakeResponse{},                                   // zfs list backup: exists
		exec.FakeResponse{Stdout: "200G"},                     // zfs get quota: already right
		exec.FakeResponse{Stdout: live},                       // zfs get sharenfs images
		exec.FakeResponse{},                                   // zfs set sharenfs images
		exec.FakeResponse{Stdout: live},                       // zfs get sharenfs backup
		exec.FakeResponse{},                                   // zfs set sharenfs backup
		exec.FakeResponse{Stdout: "ro=@10.10.2.0/24,sec=sys"}, // zfs get sharenfs shared/iso: already listed
		exec.FakeResponse{Stdout: `{"storage":"nfs-images","content":"images,import,snippets,iso"}`},
		exec.FakeResponse{Stdout: `{"storage":"nfs-backup","content":"backup"}`},
		exec.FakeResponse{Stdout: `{"storage":"shared-iso","content":"iso,vztmpl"}`},
	)
}

// runACLTestAttach attaches pvecpiaz2 against cfgPath with fake and returns
// stdout, stderr, and the error.
func runACLTestAttach(t *testing.T, cfgPath string, fake *exec.FakeRunner) (stdout, stderr string, err error) {
	t.Helper()
	cmd, f := buildNfsServerCmdWithPVE(t, cfgPath, fake)
	f.HandleJSON("GET /api2/json/nodes/"+nfsServerTestNode+"/firewall/rules", []any{
		map[string]any{"pos": 0, "type": "in", "action": "ACCEPT", "enable": 1, "source": "10.10.2.0/24",
			"comment": nfsFirewallRuleComment("pvecpiaz2", "NFS", "2049")},
		map[string]any{"pos": 1, "type": "in", "action": "ACCEPT", "enable": 1, "source": "10.10.2.0/24",
			"comment": nfsFirewallRuleComment("pvecpiaz2", "rpcbind", "111")},
	})
	return runGuestCmdSplit(cmd, "attach", "pvecpiaz2")
}

func TestNfsAttach_UnparsableSibling_KeepsLiveACLEntries(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	fake := aclTestAttachFake(aclTestLiveWithExtra)

	_, stderr, err := runACLTestAttach(t, cfgPath, fake)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(fake.Calls), 7)
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aclTestUnionWithExtra,
		"tank/nfs/labs/pvecpi/images"), fake.Calls[4].Args, "the extra live subnet must survive")
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aclTestUnionWithExtra,
		"tank/nfs/labs/pvecpi/backup"), fake.Calls[6].Args, "the extra live subnet must survive")
	assert.Equal(t, 1, strings.Count(stderr, "note: pmx keeps every existing entry in the rw ACL of "+
		"tank/nfs/labs/pvecpi/images and tank/nfs/labs/pvecpi/backup"), "stderr: %s", stderr)
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
}

func TestNfsAttach_AllLabsParse_ACLStillNarrowsToMembers(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}}, nil)
	fake := aclTestAttachFake(aclTestLiveWithExtra)

	_, stderr, err := runACLTestAttach(t, cfgPath, fake)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(fake.Calls), 7)
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aliasTestUnionRwSharenfs,
		"tank/nfs/labs/pvecpi/images"), fake.Calls[4].Args, "with every lab parsed, the ACL is exactly the members")
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aliasTestUnionRwSharenfs,
		"tank/nfs/labs/pvecpi/backup"), fake.Calls[6].Args)
	assert.NotContains(t, stderr, "note:")
}

func TestNfsAttach_UnparsableSibling_UnreadableLiveACL_RefusesRewrite(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})

	for _, tc := range []struct {
		name string
		get  exec.FakeResponse
	}{
		{"read fails", exec.FakeResponse{ExitCode: 1, Stderr: "cannot open dataset"}},
		{"unrecognized shape", exec.FakeResponse{Stdout: "ro=@10.10.9.0/24,sec=sys"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := exec.Fake(
				exec.FakeResponse{},               // zfs list images: exists
				exec.FakeResponse{},               // zfs list backup: exists
				exec.FakeResponse{Stdout: "200G"}, // zfs get quota: already right
				tc.get,                            // zfs get sharenfs images
			)
			_, _, err := runACLTestAttach(t, cfgPath, fake)
			require.Error(t, err)
			assert.ErrorContains(t, err, "refusing to rewrite the rw ACL")
			require.Len(t, fake.Calls, 4, "no sharenfs write after the refusal")
			for _, call := range fake.Calls {
				assert.NotContains(t, call.Args, "set")
			}
		})
	}
}

func TestNfsDetach_UnparsableSibling_MemberSkipsACLNarrowing(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	fake := exec.Fake(
		exec.FakeResponse{Stdout: `{"storage":"nfs-images"}`}, // configured
		exec.FakeResponse{}, // remove
		exec.FakeResponse{Stdout: `{"storage":"nfs-backup"}`}, // configured
		exec.FakeResponse{}, // remove
		exec.FakeResponse{Stdout: `{"storage":"shared-iso"}`}, // configured
		exec.FakeResponse{},                             // remove
		exec.FakeResponse{Stdout: aclTestLiveWithExtra}, // only read if narrowing wrongly ran
		exec.FakeResponse{},
		exec.FakeResponse{Stdout: aclTestLiveWithExtra},
		exec.FakeResponse{},
	)
	cmd, _ := buildNfsServerCmdWithPVE(t, cfgPath, fake)

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--yes")
	require.NoError(t, err)
	assert.Contains(t, stdout, "removed")
	assert.Contains(t, stdout, "skip (rw ACL left as it was")
	require.Len(t, fake.Calls, 6, "the client-side removes still run, and the server ACL is never touched")
	for _, call := range fake.Calls {
		assert.NotContains(t, strings.Join(call.Args, " "), "sharenfs")
	}
	assert.Equal(t, 1, strings.Count(stderr, "note: pmx leaves the rw ACL of tank/nfs/labs/pvecpi/images and "+
		"tank/nfs/labs/pvecpi/backup as it is"), "stderr: %s", stderr)
	assert.Contains(t, stderr, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
}

func TestNfsDetach_AllLabsParse_MemberStillNarrowsACL(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}}, nil)
	fake := exec.Fake(
		exec.FakeResponse{Stdout: `{"storage":"nfs-images"}`}, // configured
		exec.FakeResponse{}, // remove
		exec.FakeResponse{Stdout: `{"storage":"nfs-backup"}`}, // configured
		exec.FakeResponse{}, // remove
		exec.FakeResponse{Stdout: `{"storage":"shared-iso"}`}, // configured
		exec.FakeResponse{},                             // remove
		exec.FakeResponse{Stdout: aclTestLiveWithExtra}, // get sharenfs images
		exec.FakeResponse{},                             // set sharenfs images (narrowed)
		exec.FakeResponse{Stdout: aclTestLiveWithExtra}, // get sharenfs backup
		exec.FakeResponse{},                             // set sharenfs backup (narrowed)
	)
	cmd, _ := buildNfsServerCmdWithPVE(t, cfgPath, fake)

	_, stderr, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--yes")
	require.NoError(t, err)
	require.Len(t, fake.Calls, 10)
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aliasTestOwnerOnlyRwSharenfs,
		"tank/nfs/labs/pvecpi/images"), fake.Calls[7].Args, "with every lab parsed, the extra subnet is narrowed away")
	assert.Equal(t, append(append([]string{}, nfsServerSSHDest...), "zfs", "set", "sharenfs="+aliasTestOwnerOnlyRwSharenfs,
		"tank/nfs/labs/pvecpi/backup"), fake.Calls[9].Args)
	assert.NotContains(t, stderr, "note:")
}

func TestNfsLabRwSharenfsKeepingLive(t *testing.T) {
	cidrs := []string{"10.10.1.0/24", "10.10.2.0/24"}
	for _, tc := range []struct{ live, want string }{
		{"", "rw=@10.10.1.0/24:@10.10.2.0/24,no_root_squash,no_subtree_check,sec=sys"},
		{"off", "rw=@10.10.1.0/24:@10.10.2.0/24,no_root_squash,no_subtree_check,sec=sys"},
		{"-", "rw=@10.10.1.0/24:@10.10.2.0/24,no_root_squash,no_subtree_check,sec=sys"},
		{aclTestLiveWithExtra, aclTestUnionWithExtra},
	} {
		got, err := nfsLabRwSharenfsKeepingLive(tc.live, cidrs)
		require.NoError(t, err, tc.live)
		assert.Equal(t, tc.want, got, tc.live)
	}
}

// TestNfsLabRwSharenfsKeepingLive_RefusesAnyTailItWouldDrop covers every
// live value whose tail is not exactly the options pmx writes, or that holds
// a second clause. Rewriting any of them would drop something, such as a ro=
// grant, so each is refused.
func TestNfsLabRwSharenfsKeepingLive_RefusesAnyTailItWouldDrop(t *testing.T) {
	cidrs := []string{"10.10.1.0/24", "10.10.2.0/24"}
	for _, live := range []string{
		"ro=@10.10.9.0/24",
		"rw=@10.10.9.0/24",
		"rw=@10.10.9.0/24,ro=@10.10.8.0/24,no_root_squash,no_subtree_check,sec=sys",
		"rw=@10.10.9.0/24,no_root_squash,no_subtree_check,sec=sys,ro=@10.10.8.0/24",
		"rw=@10.10.9.0/24,root_squash,sec=sys",
		"rw=@10.10.9.0/24:ro=@10.10.8.0/24,no_root_squash,no_subtree_check,sec=sys",
	} {
		_, err := nfsLabRwSharenfsKeepingLive(live, cidrs)
		assert.Error(t, err, live)
	}
}

// --- capacity gate ------------------------------------------------------------

func TestCreateCapacityGate_CountsMisconfiguredLabsAndNotesUnparsableFile(t *testing.T) {
	f := testhelper.NewFakePVE(t)
	f.HandleJSON("GET /api2/json/storage", []any{})
	createHandleDisksZfs(f, "node1", "tank", 5000*1024*1024*1024, 0)

	wayne := createTestLab("wayne")
	wayne.Storage.RefquotaGB = 100
	beta := badTopologyLab("beta")
	beta.Storage.RefquotaGB = 5000

	cfg := createNoNFSReserve(map[string]*config.Lab{"wayne": wayne, "beta": beta})
	cfgPath, labsDir := writeConfigWithLabFiles(t, cfg, map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd := buildCreateCmd(t, cfgPath, f, "node1")
	deps := cli.GetDeps(cmd)
	eff, err := resolveLab(cmd, "wayne")
	require.NoError(t, err)

	var stderr bytes.Buffer
	note, err := createCapacityGate(context.Background(), deps, eff, "node1", false, &stderr)
	require.NoError(t, err)
	assert.Contains(t, note, "reserve 5100G", "the misconfigured lab's quota still counts: %s", note)
	assert.Equal(t, 1, strings.Count(stderr.String(), "note: left out lab file "+filepath.Join(labsDir, "gamma.yaml")))
	assert.Contains(t, stderr.String(), "capacity gate")
}
