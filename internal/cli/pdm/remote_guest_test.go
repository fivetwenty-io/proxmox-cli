package pdm

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemoteGuestPower_SendsRequest(t *testing.T) {
	cases := []struct {
		name string
		cmd  func() *cobra.Command
		path string
		args []string
		form map[string]string
	}{
		{"qemu reboot", newPveQemuCmd, "qemu/104/reboot", []string{"reboot"}, nil},
		{"qemu reset", newPveQemuCmd, "qemu/104/reset", []string{"reset", "--yes"}, nil},
		{"qemu suspend", newPveQemuCmd, "qemu/104/suspend", []string{"suspend"}, nil},
		{"qemu suspend todisk", newPveQemuCmd, "qemu/104/suspend", []string{"suspend", "--todisk"},
			map[string]string{"todisk": "1"}},
		{"lxc reboot", newPveLxcCmd, "lxc/104/reboot", []string{"reboot", "--node", "pve1"},
			map[string]string{"node": "pve1"}},
		{"qemu stop", newPveQemuCmd, "qemu/104/stop", []string{"stop", "--yes"}, nil},
		{"qemu stop overrule", newPveQemuCmd, "qemu/104/stop", []string{"stop", "--yes", "--overrule-shutdown"},
			map[string]string{"overrule-shutdown": "1"}},
		{"lxc stop overrule", newPveLxcCmd, "lxc/104/stop", []string{"stop", "--yes", "--overrule-shutdown"},
			map[string]string{"overrule-shutdown": "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pc := newFakeClient(t)
			deps := depsFor(t, pc, output.FormatJSON, true)

			var rec recordedRequest
			recordJSON(f, "POST /api2/json/pve/remotes/cluster1/"+tc.path, &rec, validUPID)

			var buf bytes.Buffer
			args := append([]string{tc.cmd().Name(), tc.args[0], "cluster1", "104"}, tc.args[1:]...)
			require.NoError(t, run(deps, &buf, tc.cmd(), args...))
			require.Equal(t, "POST", rec.method)
			require.Len(t, rec.form, len(tc.form), "unset flags must send nothing: %v", rec.form)
			for k, v := range tc.form {
				require.Equal(t, v, rec.form.Get(k))
			}
			require.Contains(t, buf.String(), validUPID)
		})
	}
}

func TestRemoteGuestPower_WaitsAndHandlesEmptyReply(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)
	f.HandleJSON("POST /api2/json/pve/remotes/cluster1/qemu/104/reboot", validUPID)
	f.HandleJSON("GET /api2/json/pve/remotes/cluster1/tasks/"+remoteUpid("cluster1", validUPID)+"/status",
		map[string]any{
			"id": "qmreboot", "node": "pdm-host", "pid": 1, "pstart": 1, "starttime": 1, "type": "qmreboot",
			"upid": validUPID, "user": "root@pam", "status": "stopped", "exitstatus": "OK",
		})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveQemuCmd(), "qemu", "reboot", "cluster1", "104"))
	require.Contains(t, buf.String(), "rebooted")

	f.HandleJSON("POST /api2/json/pve/remotes/cluster1/qemu/104/reboot", nil)
	require.Error(t, run(deps, &buf, newPveQemuCmd(), "qemu", "reboot", "cluster1", "104"))
}

func TestRemoteGuestReset_RequiresYes(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, true)

	var buf bytes.Buffer
	err := run(deps, &buf, newPveQemuCmd(), "qemu", "reset", "cluster1", "104")
	require.ErrorContains(t, err, "--yes/-y")
}

func TestRemoteGuestUpdate_Qemu(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "PUT /api2/json/pve/remotes/cluster1/qemu/104/config", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveQemuCmd(), "qemu", "update", "cluster1", "104",
		"--cores", "4", "--memory", "4096", "--name", "web", "--description", "notes",
		"--tags", "a,b", "--onboot=false", "--delete", "balloon", "--digest", "abc"))
	require.Equal(t, "PUT", rec.method)
	require.Equal(t, "4", rec.form.Get("cores"))
	require.Equal(t, "4096", rec.form.Get("memory"))
	require.Equal(t, "web", rec.form.Get("name"))
	require.Equal(t, "notes", rec.form.Get("description"))
	require.Contains(t, strings.Join(rec.form["tags"], ","), "a")
	require.Contains(t, strings.Join(rec.form["tags"], ","), "b")
	require.Equal(t, "0", rec.form.Get("onboot"))
	require.Contains(t, strings.Join(rec.form["delete"], ","), "balloon")
	require.Equal(t, "abc", rec.form.Get("digest"))
	require.Len(t, rec.form, 8, "unset flags must send nothing: %v", rec.form)
	require.Contains(t, buf.String(), "updated")
}

func TestRemoteGuestUpdate_Lxc(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "PUT /api2/json/pve/remotes/cluster1/lxc/104/config", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveLxcCmd(), "lxc", "update", "cluster1", "104",
		"--hostname", "ct", "--swap", "0", "--node", "pve1"))
	require.Equal(t, "ct", rec.form.Get("hostname"))
	require.Equal(t, "0", rec.form.Get("swap"))
	require.Equal(t, "pve1", rec.form.Get("node"))
	require.Len(t, rec.form, 3, "unset flags must send nothing: %v", rec.form)
}

func TestRemoteGuestUpdate_RequiresAChange(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	for _, c := range []func() *cobra.Command{newPveQemuCmd, newPveLxcCmd} {
		var (
			buf    bytes.Buffer
			global string
		)
		// An inherited flag such as --output is not a change to the guest.
		group := c()
		root := &cobra.Command{Use: "root"}
		root.PersistentFlags().StringVar(&global, "output", "", "")
		root.AddCommand(group)
		root.SetContext(cli.WithDeps(context.Background(), deps))
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs([]string{group.Name(), "update", "cluster1", "104", "--node", "pve1", "--digest", "abc",
			"--output", "json"})
		err := root.Execute()
		require.ErrorContains(t, err, "no changes requested")
	}
}

// The server rejects a request that names any option outside its list, so every
// flag must map to one of these names.
func TestRemoteGuestUpdate_FlagsMatchServerAllowlist(t *testing.T) {
	cases := []struct {
		cmd     *cobra.Command
		allowed []string
	}{
		{newPveQemuUpdateCmd(), []string{
			"sockets", "cores", "cpu", "vcpus", "cpulimit", "cpuunits", "numa", "memory", "balloon", "shares",
			"allow-ksm", "name", "description", "tags", "onboot", "startup", "ostype", "localtime", "startdate",
			"agent", "protection", "autostart", "keyboard", "migrate-downtime", "migrate-speed", "reboot", "tdf",
		}},
		{newPveLxcUpdateCmd(), []string{
			"cores", "cpulimit", "cpuunits", "memory", "swap", "hostname", "description", "tags", "onboot",
			"startup", "console", "tty", "cmode", "protection", "timezone", "debug",
		}},
	}
	for _, tc := range cases {
		var got []string
		tc.cmd.Flags().VisitAll(func(f *pflag.Flag) { got = append(got, f.Name) })
		require.ElementsMatch(t, append(tc.allowed, "node", "digest", "delete", "revert"), got)
	}
}

func TestRemoteGuestUpdate_RevertAndUnderscoreOptions(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	var rec recordedRequest
	recordJSON(f, "PUT /api2/json/pve/remotes/cluster1/qemu/104/config", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveQemuCmd(), "qemu", "update", "cluster1", "104",
		"--revert", "memory", "--migrate-speed", "0", "--migrate-downtime", "0.5", "--reboot=false"))
	require.Contains(t, strings.Join(rec.form["revert"], ","), "memory")
	require.Equal(t, "0", rec.form.Get("migrate_speed"))
	require.Equal(t, "0.5", rec.form.Get("migrate_downtime"))
	require.Equal(t, "0", rec.form.Get("reboot"))
	require.Len(t, rec.form, 4)
}

func TestRemoteGuestUpdate_EmptyTagsPointToDelete(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	var buf bytes.Buffer
	err := run(deps, &buf, newPveQemuCmd(), "qemu", "update", "cluster1", "104", "--tags", "")
	require.ErrorContains(t, err, "--delete tags")
}

func TestRemoteGuestUpdate_RefusesEmptyLists(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	for _, flag := range []string{"--tags", "--delete", "--revert"} {
		var buf bytes.Buffer
		err := run(deps, &buf, newPveLxcCmd(), "lxc", "update", "cluster1", "104", flag, "", "--cores", "2")
		require.ErrorContains(t, err, flag+" is empty")
	}
}
