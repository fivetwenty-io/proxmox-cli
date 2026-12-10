package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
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
		"cluster status", "nfs status", "ceph status",
	} {
		assert.Equal(t, labVerbNetwork, labVerbClasses[path], path)
		assert.False(t, labVerbClasses[path].toleratesSharedVnetID(), path)
	}
	for _, path := range []string{"list", "status", "config show", "start", "stop", "destroy"} {
		assert.True(t, labVerbClasses[path].toleratesSharedVnetID(), path)
	}
}

func TestResolveLab_SharedVnetID_StatusReadsThatReachGuestsRefuse(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})

	for _, verb := range [][]string{{"nfs", "status"}, {"cluster", "status"}, {"ceph", "status"}} {
		t.Run(strings.Join(verb, " "), func(t *testing.T) {
			cmd := labVerbCmd(t, verb...)
			cmd.SetContext(newCmdWithDeps(t, path).Context())
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)

			_, err := resolveLab(cmd, "pvecpi-az2")
			require.Error(t, err)
			var labErr *config.LabConfigError
			require.True(t, errors.As(err, &labErr), "%T", err)
			assert.ErrorContains(t, err, `vnet ID "pvecpiaz"`)
			assert.Empty(t, stderr.String())
		})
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

// --- the "not found" listing -----------------------------------------------------

func notFoundCollisionConfig(t *testing.T) string {
	t.Helper()
	labs := collidingLabs()
	labs["alpha"] = cleanLab("alpha")
	labs["beta"] = badTopologyLab("beta")
	return writeConfig(t, &config.Config{Labs: labs})
}

func TestResolveLab_NotFound_ListsCollidingLabsAsAvailableForTolerantVerbs(t *testing.T) {
	path := notFoundCollisionConfig(t)

	for _, verb := range []string{"status", "stop"} {
		t.Run(verb, func(t *testing.T) {
			cmd := labVerbCmd(t, verb)
			cmd.SetContext(newCmdWithDeps(t, path).Context())

			_, err := resolveLab(cmd, "missing")
			require.Error(t, err)
			assert.ErrorContains(t, err, `lab "missing" not found; available: alpha, pvecpi-az2, pvecpi-az3; `+
				`misconfigured, and not usable until fixed: beta (`)
			assert.NotContains(t, err.Error(), "fixed: beta, ")
			assert.NotContains(t, err.Error(), "fixed: pvecpi")
		})
	}
}

func TestResolveLab_NotFound_KeepsCollidingLabsMisconfiguredForNetworkVerbs(t *testing.T) {
	path := notFoundCollisionConfig(t)
	cmd := labVerbCmd(t, "net", "apply")
	cmd.SetContext(newCmdWithDeps(t, path).Context())

	_, err := resolveLab(cmd, "missing")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "missing" not found; available: alpha; `+
		`misconfigured, and not usable until fixed: beta, pvecpi-az2, pvecpi-az3 (`)
}

func TestResolveLab_NotFound_OnlyCollidingLabsAndNoOthers(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})
	cmd := labVerbCmd(t, "status")
	cmd.SetContext(newCmdWithDeps(t, path).Context())

	_, err := resolveLab(cmd, "missing")
	require.Error(t, err)
	assert.EqualError(t, err, `lab "missing" not found; available: pvecpi-az2, pvecpi-az3`)
}

// --- the warning's fix text ---------------------------------------------------

func TestWriteSharedVnetIDWarning_ExplicitVnetIDSaysChange(t *testing.T) {
	var b bytes.Buffer
	writeSharedVnetIDWarning(&b, config.VnetIDCollision{ID: "shared", Uses: []config.VnetIDUse{
		{Lab: "alpha", ID: "shared", Position: "network.vnet_id"},
		{Lab: "beta", ID: "shared", Position: "network.vnet_id"},
	}})
	assert.Equal(t, `warning: labs "alpha" and "beta" share vnet ID "shared", so pmx refuses every lab verb that `+
		`creates or changes their network until each has its own vnet ID; change network.vnet_id on one of them`+"\n",
		b.String())
	assert.NotContains(t, b.String(), "set an explicit")
}

func TestWriteSharedVnetIDWarning_DerivedVnetIDsSayToSetAnExplicitOne(t *testing.T) {
	derived := config.DeriveVnetID("pvecpi-az2")
	var b bytes.Buffer
	writeSharedVnetIDWarning(&b, config.VnetIDCollision{ID: derived, Uses: []config.VnetIDUse{
		{Lab: "pvecpi-az2", ID: derived, Position: "network.vnet_id"},
		{Lab: "pvecpi-az3", ID: derived, Position: "network.vnet_id"},
	}})
	assert.Contains(t, b.String(), "set an explicit network.vnet_id on one of them")
}

func TestWriteSharedVnetIDWarning_MoreThanTwoUsesSayAllButOne(t *testing.T) {
	t.Run("three labs", func(t *testing.T) {
		var b bytes.Buffer
		writeSharedVnetIDWarning(&b, config.VnetIDCollision{ID: "shared", Uses: []config.VnetIDUse{
			{Lab: "alpha", ID: "shared", Position: "network.vnet_id"},
			{Lab: "beta", ID: "shared", Position: "network.vnet_id"},
			{Lab: "gamma", ID: "shared", Position: "network.vnet_id"},
		}})
		assert.Contains(t, b.String(), "change network.vnet_id on all but one of them")
	})

	t.Run("two labs where one names the ID twice", func(t *testing.T) {
		var b bytes.Buffer
		writeSharedVnetIDWarning(&b, config.VnetIDCollision{ID: "shared", Uses: []config.VnetIDUse{
			{Lab: "alpha", ID: "shared", Position: "network.vnet_id"},
			{Lab: "alpha", ID: "shared", Position: "network.vnets[0].id"},
			{Lab: "beta", ID: "shared", Position: "network.vnet_id"},
		}})
		assert.Contains(t, b.String(), "all but one of them")
		assert.Contains(t, b.String(), "change network.vnet_id or network.vnets[].id on")
	})

	t.Run("derived IDs across three labs", func(t *testing.T) {
		derived := config.DeriveVnetID("pvecpi-az1")
		var b bytes.Buffer
		writeSharedVnetIDWarning(&b, config.VnetIDCollision{ID: derived, Uses: []config.VnetIDUse{
			{Lab: "pvecpi-az1", ID: derived, Position: "network.vnet_id"},
			{Lab: "pvecpi-az2", ID: derived, Position: "network.vnet_id"},
			{Lab: "pvecpi-az3", ID: derived, Position: "network.vnet_id"},
		}})
		assert.Contains(t, b.String(), "set an explicit network.vnet_id on all but one of them")
	})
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

// --- destroy ---------------------------------------------------------------------

// destroyVerbCmd is destroyTestCmd for the destroy command Group builds.
func destroyVerbCmd(t *testing.T, configPath string, api *apiclient.APIClient) *cobra.Command {
	t.Helper()
	base := newCmdWithDeps(t, configPath)
	deps := cli.GetDeps(base)
	deps.API = api
	deps.Node = "pve1"
	deps.Out = output.New()
	deps.Format = output.FormatPlain

	cmd := labVerbCmd(t, "destroy")
	cmd.SetContext(base.Context())
	return cmd
}

// destroyOneVMFixture answers a destroy --purge of lab name's single stopped
// VM 100 on pve1, recording each mutating call in calls, and fails the test
// on any SDN change.
func destroyOneVMFixture(t *testing.T, f *testhelper.FakePVE, name string, calls *[]string) {
	t.Helper()
	forbidSDNChanges(t, f)
	destroyHandleClusterResources(f, map[string]any{
		"vmid": 100, "node": "pve1", "pool": "lab-" + name, "name": "lab-" + name + "-0",
		"status": "stopped", "type": "qemu",
	})
	f.HandleJSON("GET /api2/json/nodes/pve1/qemu/100/status/current", map[string]any{"status": "stopped", "vmid": 100})
	deleteUPID := "UPID:pve1:00000002:00000002:65000000:qmdestroy:100:root@pam:"
	f.HandleFunc("DELETE /api2/json/nodes/pve1/qemu/100", func(w http.ResponseWriter, _ *http.Request) {
		*calls = append(*calls, "DeleteVM")
		testhelper.WriteData(w, deleteUPID)
	})
	destroyHandleTaskStatus(f, "pve1", deleteUPID)
	f.HandleFunc("DELETE /api2/json/pools", func(w http.ResponseWriter, _ *http.Request) {
		*calls = append(*calls, "DeletePool")
		testhelper.WriteData(w, nil)
	})
	f.HandleFunc("DELETE /api2/json/storage/tank-lab-"+name, func(w http.ResponseWriter, _ *http.Request) {
		*calls = append(*calls, "DeleteStorage")
		testhelper.WriteData(w, nil)
	})
}

func TestDestroy_SharedVnetID_DestroysButKeepsTheVnet(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})
	f, ac := destroyFakeClient(t)
	var calls []string
	destroyOneVMFixture(t, f, "pvecpi-az2", &calls)

	stdout, stderr, err := destroyRun(t, destroyVerbCmd(t, path, ac), "pvecpi-az2", "--yes", "--purge")
	require.NoError(t, err)

	assert.Equal(t, []string{"DeleteVM", "DeletePool", "DeleteStorage"}, calls)
	assert.Contains(t, stdout.String(), `lab "pvecpi-az2" destroyed`)
	assert.Contains(t, stderr.String(), sharedVnetWarning)
	assert.Contains(t, stderr.String(), `note: vnet "pvecpiaz" stays in place with its subnets, because lab `+
		`"pvecpi-az3" uses the same vnet ID. pmx lab destroy never removes a lab's vnet, and this one must not `+
		`be removed by hand while lab "pvecpi-az3" uses that ID`)
}

func TestDestroy_SharedVnetID_PromptsAfterTheWarningAndNoteAndPrintsThemOnce(t *testing.T) {
	for _, tc := range []struct {
		answer    string
		wantCalls []string
	}{
		{"y\n", []string{"DeleteVM", "DeletePool", "DeleteStorage"}},
		{"n\n", nil},
	} {
		t.Run(strings.TrimSpace(tc.answer), func(t *testing.T) {
			path := writeConfig(t, &config.Config{Labs: collidingLabs()})
			f, ac := destroyFakeClient(t)
			var calls []string
			destroyOneVMFixture(t, f, "pvecpi-az2", &calls)
			cmd := destroyVerbCmd(t, path, ac)
			cmd.SetIn(strings.NewReader(tc.answer))

			_, stderr, err := destroyRun(t, cmd, "pvecpi-az2", "--purge")
			require.NoError(t, err)
			assert.Equal(t, tc.wantCalls, calls)

			out := stderr.String()
			prompt := strings.Index(out, `Destroy lab "pvecpi-az2"`)
			require.GreaterOrEqual(t, prompt, 0, out)
			assert.Equal(t, 1, strings.Count(out, "warning: labs"), out)
			assert.Equal(t, 1, strings.Count(out, "note: vnet"), out)
			assert.Less(t, strings.Index(out, "warning: labs"), prompt, out)
			assert.Less(t, strings.Index(out, "note: vnet"), prompt, out)
			assert.True(t, strings.HasSuffix(out, "[y/N]: "), "nothing follows the prompt: %q", out)
		})
	}
}

func TestDestroy_SharedVnetID_YesPrintsTheWarningAndNoteOnceAndNoPrompt(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})
	f, ac := destroyFakeClient(t)
	var calls []string
	destroyOneVMFixture(t, f, "pvecpi-az2", &calls)

	_, stderr, err := destroyRun(t, destroyVerbCmd(t, path, ac), "pvecpi-az2", "--yes", "--purge")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(stderr.String(), "warning: labs"))
	assert.Equal(t, 1, strings.Count(stderr.String(), "note: vnet"))
	assert.NotContains(t, stderr.String(), "[y/N]")
}

func TestDestroy_SharedVnetID_DryRunNotesTheKeptVnet(t *testing.T) {
	path := writeConfig(t, &config.Config{Labs: collidingLabs()})
	f, ac := destroyFakeClient(t)
	var calls []string
	destroyOneVMFixture(t, f, "pvecpi-az2", &calls)

	stdout, stderr, err := destroyRun(t, destroyVerbCmd(t, path, ac), "pvecpi-az2", "--dry-run", "--purge")
	require.NoError(t, err)
	assert.Empty(t, calls)
	assert.Contains(t, stdout.String(), "[dry-run] would destroy")
	assert.Contains(t, stderr.String(), `note: vnet "pvecpiaz" stays in place with its subnets`)
}

func TestDestroy_UnparsableEntry_KeepsTheVnetAndNamesTheEntry(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"alpha": cleanLab("alpha")}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	f, ac := destroyFakeClient(t)
	var calls []string
	destroyOneVMFixture(t, f, "alpha", &calls)

	stdout, stderr, err := destroyRun(t, destroyVerbCmd(t, cfgPath, ac), "alpha", "--yes", "--purge")
	require.NoError(t, err)

	assert.Equal(t, []string{"DeleteVM", "DeletePool", "DeleteStorage"}, calls)
	assert.Contains(t, stdout.String(), `lab "alpha" destroyed`)
	assert.Contains(t, stderr.String(), `note: vnet "labalpha" stays in place with its subnets, and `+
		`lab file `+filepath.Join(labsDir, "gamma.yaml")+` (lab "gamma") could not be parsed, so it may use the `+
		`same vnet ID. pmx lab destroy never removes a lab's vnet, so check each such entry before removing this `+
		`one by hand (`+"`pmx lab config show <name>`"+` prints its error)`)
	assert.NotContains(t, stderr.String(), "warning:")
}

func TestDestroy_RerunAfterTheCollisionIsFixed_SucceedsWithoutNotes(t *testing.T) {
	labs := collidingLabs()
	labs["pvecpi-az3"].Network.VnetID = "pvecpi3"
	path := writeConfig(t, &config.Config{Labs: labs})
	f, ac := destroyFakeClient(t)
	forbidSDNChanges(t, f)
	destroyHandleClusterResources(f)

	stdout, stderr, err := destroyRun(t, destroyVerbCmd(t, path, ac), "pvecpi-az2", "--yes")
	require.NoError(t, err)
	assert.Contains(t, stdout.String(), "nothing to destroy")
	assert.NotContains(t, stderr.String(), "warning:")
	assert.NotContains(t, stderr.String(), "note: vnet")
}
