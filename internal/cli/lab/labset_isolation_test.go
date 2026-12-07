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
		map[string]string{"gamma.yaml": "name: epsilon\n" + brokenLabFileBody})

	// The YAML probe cannot read the broken file's name key, so it is filed
	// under its filename stem, gamma.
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

func TestNfsDetach_OwnerRefusesWhileALabFileIsUnparsable(t *testing.T) {
	lab := multiNodeTestLab("wayne", 1, "")
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	_, _, err := runGuestCmdSplit(cmd, "detach", "wayne", "--yes")
	require.Error(t, err)
	assert.ErrorContains(t, err, "cannot detach")
	assert.ErrorContains(t, err, filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma")`)
	assert.Empty(t, fake.Calls, "the refusal must come before any ssh call")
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
	assert.Equal(t, 1, strings.Count(stderr, "note: left out lab file "+filepath.Join(labsDir, "gamma.yaml")),
		"stderr: %s", stderr)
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
	assert.Equal(t, 1, strings.Count(stderr, "note: left out lab file "+filepath.Join(labsDir, "gamma.yaml")),
		"stderr: %s", stderr)
	assert.Contains(t, stderr, "`pmx lab config show gamma`")
	assert.NotContains(t, stderr, `lab "beta"`, "a misconfigured lab that parsed needs no note")
	assert.Empty(t, fake.Calls)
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
