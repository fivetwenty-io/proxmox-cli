package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/apiclient"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

// sharedVnetWarning is the warning every command that acts on one of the
// two labs collidingLabs returns prints on stderr.
const sharedVnetWarning = `warning: labs "pvecpi-az2" and "pvecpi-az3" share vnet ID "pvecpiaz", so pmx refuses ` +
	`every lab verb that creates or changes their network until each has its own vnet ID; set an explicit ` +
	`network.vnet_id on one of them`

// collidingLab is cleanLab with no explicit vnet ID, so its ID derives from
// its name.
func collidingLab(name string) *config.Lab {
	lab := cleanLab(name)
	lab.Network.VnetID = ""
	return lab
}

// collidingLabs returns two labs, pvecpi-az2 and pvecpi-az3, that both derive
// the vnet ID "pvecpiaz" and have no other problem.
func collidingLabs() map[string]*config.Lab {
	return map[string]*config.Lab{
		"pvecpi-az2": collidingLab("pvecpi-az2"),
		"pvecpi-az3": collidingLab("pvecpi-az3"),
	}
}

// labVerbCmd returns the command at path below `pmx lab`, built by Group so
// it carries the class labVerbClasses declares for it, detached from its
// parent so a test can execute it as a root.
func labVerbCmd(t *testing.T, path ...string) *cobra.Command {
	t.Helper()
	cmd := Group(nil)
	for _, name := range path {
		idx := slices.IndexFunc(cmd.Commands(), func(c *cobra.Command) bool { return c.Name() == name })
		require.GreaterOrEqual(t, idx, 0, "no lab command %q", strings.Join(path, " "))
		cmd = cmd.Commands()[idx]
	}
	cmd.Parent().RemoveCommand(cmd)
	return cmd
}

// collidingAPIDeps writes cfg and returns deps wired to f's API, the way the
// create and net tests build theirs.
func collidingAPIDeps(t *testing.T, cfg *config.Config, f *testhelper.FakePVE) *cli.Deps {
	t.Helper()
	path := writeConfig(t, cfg)
	loaded, err := config.Load(path)
	require.NoError(t, err)
	api, err := apiclient.NewAPIClient(f.Options)
	require.NoError(t, err)
	return &cli.Deps{
		Cfg: loaded, ConfigPath: path, API: api, Out: output.New(), Format: output.FormatPlain, Node: "pve1",
	}
}

// forbidEverything fails the test on any API call to f.
func forbidEverything(t *testing.T, f *testhelper.FakePVE) {
	t.Helper()
	for _, pattern := range []string{"GET /api2/json", "POST /api2/json", "PUT /api2/json", "DELETE /api2/json"} {
		createForbid(f, t, pattern)
	}
}

// forbidSDNChanges fails the test on any call that would change SDN state.
func forbidSDNChanges(t *testing.T, f *testhelper.FakePVE) {
	t.Helper()
	for _, pattern := range []string{
		"POST /api2/json/cluster/sdn", "PUT /api2/json/cluster/sdn", "DELETE /api2/json/cluster/sdn",
	} {
		createForbid(f, t, pattern)
	}
}

// --- the classification table ------------------------------------------------

func TestLabVerbClasses_EveryRunnableVerbIsClassified(t *testing.T) {
	seen := map[string]bool{}
	var walk func(cmd *cobra.Command, path string)
	walk = func(cmd *cobra.Command, path string) {
		if cmd.Runnable() {
			class, ok := labVerbClasses[path]
			assert.True(t, ok, "lab verb %q is missing from labVerbClasses", path)
			assert.Equal(t, string(class), cmd.Annotations[labVerbClassAnnotation], path)
			seen[path] = true
		}
		for _, sub := range cmd.Commands() {
			walk(sub, strings.TrimSpace(path+" "+sub.Name()))
		}
	}
	for _, sub := range Group(nil).Commands() {
		walk(sub, sub.Name())
	}

	for path := range labVerbClasses {
		assert.True(t, seen[path], "labVerbClasses entry %q names no runnable lab verb", path)
	}
}

func TestLabVerbClasses_NetworkVerbsRefuseASharedVnetID(t *testing.T) {
	for _, path := range []string{
		"create", "scale", "net apply", "nfs attach", "nfs detach", "sdn apply", "sdn vlan apply", "hostnet apply",
	} {
		assert.Equal(t, labVerbNetwork, labVerbClasses[path], path)
		assert.False(t, labVerbClasses[path].toleratesSharedVnetID(), path)
	}
	for _, path := range []string{"list", "status", "config show", "start", "stop", "destroy"} {
		assert.True(t, labVerbClasses[path].toleratesSharedVnetID(), path)
	}
}

func TestLabVerbClassOf_UndeclaredCommandIsNetwork(t *testing.T) {
	assert.Equal(t, labVerbNetwork, labVerbClassOf(&cobra.Command{Use: "new"}))
	assert.Equal(t, labVerbNetwork, labVerbClassOf(&cobra.Command{
		Use: "odd", Annotations: map[string]string{labVerbClassAnnotation: "made-up"},
	}))
	assert.Equal(t, labVerbNetwork, labVerbClassOf(nil))
}

func TestResolveLab_SharedVnetID_UndeclaredCommandRefuses(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})
	cmd := newCmdWithDeps(t, path)

	_, err := resolveLab(cmd, "pvecpi-az2")
	require.Error(t, err)
	var labErr *config.LabConfigError
	require.True(t, errors.As(err, &labErr))
	assert.ErrorContains(t, err, `lab "pvecpi-az2" network.vnet_id and lab "pvecpi-az3" network.vnet_id`)
}

// --- verbs that leave the network alone -----------------------------------------

func TestList_SharedVnetID_ShowsBothLabsAndWarnsAfterOutput(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	handleClusterResources(f, map[string]any{
		"vmid": 100, "node": "pve1", "pool": "lab-pvecpi-az2", "name": "lab-pvecpi-az2-0",
		"status": "running", "type": "qemu",
	})
	labs := collidingLabs()
	labs["alpha"] = cleanLab("alpha")
	labs["beta"] = badTopologyLab("beta")
	deps := newLifecycleDeps(t, &config.Config{Labs: labs}, ac)

	stdout, stderr, err := execLifecycleSplit(labVerbCmd(t, "list"), deps)
	require.NoError(t, err)

	var table jsonTable
	require.NoError(t, json.Unmarshal([]byte(stdout), &table), "stdout keeps its shape: %s", stdout)
	assert.Equal(t, []string{"NAME", "POOL", "NODES", "VMID", "NODE", "STATUS"}, table.Headers)
	names := make([]string, 0, len(table.Rows))
	for _, row := range table.Rows {
		names = append(names, row[0])
	}
	require.Equal(t, []string{"alpha", "pvecpi-az2", "pvecpi-az3"}, names)
	assert.Equal(t, []string{"pvecpi-az2", "lab-pvecpi-az2", "1", "100", "pve1", "running"}, table.Rows[1])

	assert.Equal(t, 1, strings.Count(stderr, sharedVnetWarning), "stderr: %s", stderr)
	assert.NotContains(t, stderr, `lab "pvecpi-az2" in`, "a colliding lab prints the warning, not an error")
	assert.Contains(t, stderr, `lab "beta" in`, "another misconfigured lab still prints its error")
}

func TestList_SharedVnetIDPlusAnotherIssue_StaysMisconfigured(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	handleClusterResources(f)
	labs := collidingLabs()
	labs["pvecpi-az3"].Topology = config.LabTopology{Nodes: 9}
	deps := newLifecycleDeps(t, &config.Config{Labs: labs}, ac)

	stdout, stderr, err := execLifecycleSplit(labVerbCmd(t, "list"), deps)
	require.NoError(t, err)

	var table jsonTable
	require.NoError(t, json.Unmarshal([]byte(stdout), &table))
	require.Len(t, table.Rows, 1)
	assert.Equal(t, "pvecpi-az2", table.Rows[0][0])
	assert.Contains(t, stderr, sharedVnetWarning)
	assert.Contains(t, stderr, `lab "pvecpi-az3" in`)
	assert.Contains(t, stderr, "topology.nodes 9")
}

func TestStatus_SharedVnetID_WorksAndWarnsAfterOutput(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	handleClusterResources(f)
	deps := newLifecycleDeps(t, &config.Config{Labs: collidingLabs()}, ac)

	stdout, stderr, err := execLifecycleSplit(labVerbCmd(t, "status"), deps, "pvecpi-az3")
	require.NoError(t, err)

	var table jsonTable
	require.NoError(t, json.Unmarshal([]byte(stdout), &table))
	require.Len(t, table.Rows, 2)
	assert.Equal(t, "absent", table.Rows[0][3])
	assert.Equal(t, sharedVnetWarning+"\n", stderr)
}

func TestStatus_SharedVnetIDPlusAnotherIssue_Refuses(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	forbidEverything(t, f)
	labs := collidingLabs()
	labs["pvecpi-az3"].Topology = config.LabTopology{Nodes: 9}
	deps := newLifecycleDeps(t, &config.Config{Labs: labs}, ac)

	_, _, err := execLifecycleSplit(labVerbCmd(t, "status"), deps, "pvecpi-az3")
	require.Error(t, err)
	assert.ErrorContains(t, err, "topology.nodes 9")
}

func TestStop_SharedVnetID_StopsAndWarns(t *testing.T) {
	f, ac := newLifecycleFakeClient(t)
	forbidSDNChanges(t, f)
	handleClusterResources(f, map[string]any{
		"vmid": 100, "node": "pve1", "pool": "lab-pvecpi-az2", "name": "lab-pvecpi-az2-0",
		"status": "running", "type": "qemu",
	})
	f.HandleJSON("GET /api2/json/nodes/pve1/qemu/100/status/current", map[string]any{"status": "running", "vmid": 100})
	stopCalled := false
	f.HandleFunc("POST /api2/json/nodes/pve1/qemu/100/status/stop", func(w http.ResponseWriter, _ *http.Request) {
		stopCalled = true
		testhelper.WriteData(w, lifecycleUPID)
	})
	handleLifecycleTaskStatus(f, "pve1", lifecycleUPID)
	deps := newLifecycleDeps(t, &config.Config{Labs: collidingLabs()}, ac)

	stdout, stderr, err := execLifecycleSplit(labVerbCmd(t, "stop"), deps, "pvecpi-az2")
	require.NoError(t, err)
	assert.True(t, stopCalled)
	assert.Contains(t, stdout, "stopped")
	assert.Equal(t, sharedVnetWarning+"\n", stderr)
}

func TestConfigShow_SharedVnetID_ShowsAndWarns(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t, &config.Config{Labs: collidingLabs()}, nil)
	t.Setenv("PMX_OUTPUT", "table")
	t.Setenv("PMX_NODE", "")
	t.Setenv("PMX_CONTEXT", "")

	root, cleanup := cli.NewRootCmd("pmx")
	defer cleanup()
	root.SetContext(context.Background())
	root.AddCommand(labVerbCmd(t, "config"))
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"--config", cfgPath, "config", "show", "pvecpi-az2"})
	err := root.Execute()
	stdout, stderr := out.String(), errBuf.String()
	require.NoError(t, err)
	assert.Contains(t, stdout, "pvecpiaz")
	assert.Contains(t, stderr, sharedVnetWarning)
}

// --- verbs that change the network ---------------------------------------------

func TestNetApply_SharedVnetID_Refuses(t *testing.T) {
	f := testhelper.NewFakePVE(t)
	forbidEverything(t, f)
	deps := collidingAPIDeps(t, &config.Config{Labs: collidingLabs()}, f)
	cmd := labVerbCmd(t, "net")
	cmd.SetContext(cli.WithDeps(context.Background(), deps))

	for _, args := range [][]string{{"apply", "pvecpi-az2"}, {"apply", "pvecpi-az2", "--dry-run"}} {
		_, stderr, err := runGuestCmdSplit(cmd, args...)
		require.Error(t, err)
		var labErr *config.LabConfigError
		require.True(t, errors.As(err, &labErr), "%T", err)
		assert.ErrorContains(t, err, `vnet ID "pvecpiaz" is used by lab "pvecpi-az2" network.vnet_id and `+
			`lab "pvecpi-az3" network.vnet_id`)
		assert.ErrorContains(t, err, "change network.vnet_id")
		assert.NotContains(t, stderr, "warning:")
	}
}

func TestCreate_SharedVnetID_Refuses(t *testing.T) {
	f := testhelper.NewFakePVE(t)
	forbidEverything(t, f)
	deps := collidingAPIDeps(t, &config.Config{Labs: collidingLabs()}, f)
	cmd := labVerbCmd(t, "create")
	cmd.SetContext(cli.WithDeps(context.Background(), deps))

	_, _, err := runGuestCmdSplit(cmd, "pvecpi-az3", "--node", "pve1")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "pvecpi-az3"`)
	assert.ErrorContains(t, err, `vnet ID "pvecpiaz"`)
}

func TestScale_SharedVnetID_Refuses(t *testing.T) {
	f := testhelper.NewFakePVE(t)
	forbidEverything(t, f)
	labs := map[string]*config.Lab{"pvecpi-az2": scaleTestLab("pvecpi-az2", 1, ""), "pvecpi-az3": collidingLab("pvecpi-az3")}
	labs["pvecpi-az2"].Network.VnetID = ""
	path := writeConfig(t, &config.Config{Labs: labs})
	cmd, fake := buildGuestSSHAndAPICmd(t, path, f, labVerbCmd(t, "scale"))

	_, _, err := runGuestCmdSplit(cmd, "pvecpi-az2", "--nodes", "2", "--yes")
	require.Error(t, err)
	assert.ErrorContains(t, err, `vnet ID "pvecpiaz"`)
	assert.Empty(t, fake.Calls)
}

func TestNfsAttach_SharedVnetID_Refuses(t *testing.T) {
	labs := map[string]*config.Lab{
		"pvecpi-az2": multiNodeTestLab("pvecpi-az2", 1, ""),
		"pvecpi-az3": multiNodeTestLab("pvecpi-az3", 1, ""),
	}
	for _, lab := range labs {
		lab.Network.VnetID = ""
	}
	path := writeConfig(t, &config.Config{Labs: labs})
	cmd, fake := buildGuestSSHCmd(t, path, labVerbCmd(t, "nfs"))

	_, _, err := runGuestCmdSplit(cmd, "attach", "pvecpi-az2")
	require.Error(t, err)
	assert.ErrorContains(t, err, `vnet ID "pvecpiaz"`)
	assert.Empty(t, fake.Calls)
}
