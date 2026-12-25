package pdm

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemoteNodeUpdate(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "PUT /api2/json/pve/remotes/cluster1/nodes/pve1/config", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveNodeCmd(), "node", "update", "cluster1", "pve1",
		"--description", "rack 4"))
	require.Equal(t, "PUT", rec.method)
	require.Equal(t, "rack 4", rec.form.Get("description"))
	require.Len(t, rec.form, 1)

	require.NoError(t, run(deps, &buf, newPveNodeCmd(), "node", "update", "cluster1", "pve1",
		"--description", "", "--digest", "abc"))
	require.Contains(t, rec.form, "description", "an empty description clears the notes")
	require.Equal(t, "abc", rec.form.Get("digest"))

	err := run(deps, &buf, newPveNodeCmd(), "node", "update", "cluster1", "pve1")
	require.ErrorContains(t, err, "description")
}

func TestRemotePower(t *testing.T) {
	cases := []struct {
		name  string
		cmd   func() *cobra.Command
		route string
		args  []string
		verb  string
	}{
		{"pve node reboot", newPveNodeCmd, "pve/remotes/r1/nodes/pve1/status",
			[]string{"node", "reboot", "r1", "pve1"}, "reboot"},
		{"pve node shutdown", newPveNodeCmd, "pve/remotes/r1/nodes/pve1/status",
			[]string{"node", "shutdown", "r1", "pve1"}, "shutdown"},
		{"pbs reboot", newPbsCmd, "pbs/remotes/r1/status", []string{"pbs", "reboot", "r1"}, "reboot"},
		{"pbs shutdown", newPbsCmd, "pbs/remotes/r1/status", []string{"pbs", "shutdown", "r1"}, "shutdown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pc := newFakeClient(t)
			deps := depsFor(t, pc, output.FormatTable, false)

			var rec recordedRequest
			recordJSON(f, "POST /api2/json/"+tc.route, &rec, nil)

			var buf bytes.Buffer
			err := run(deps, &buf, tc.cmd(), tc.args...)
			require.ErrorContains(t, err, "--yes/-y")
			require.Empty(t, rec.method, "nothing may be sent without confirmation")

			require.NoError(t, run(deps, &buf, tc.cmd(), append(tc.args, "--yes")...))
			require.Equal(t, "POST", rec.method)
			require.Equal(t, tc.verb, rec.form.Get("command"))
			require.Len(t, rec.form, 1)
			require.Contains(t, buf.String(), "initiated")
		})
	}
}

func TestRemotePower_PromptDeclined(t *testing.T) {
	old := cli.StdinInteractive
	t.Cleanup(func() { cli.StdinInteractive = old })
	cli.StdinInteractive = func(io.Reader) bool { return true }

	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	var rec recordedRequest
	recordJSON(f, "POST /api2/json/pbs/remotes/r1/status", &rec, nil)

	var buf bytes.Buffer
	cmd := newPbsCmd()
	cmd.SetIn(strings.NewReader("n\n"))
	require.NoError(t, run(deps, &buf, cmd, "pbs", "reboot", "r1"))
	require.Empty(t, rec.method)
	require.Contains(t, buf.String(), "Aborted")
}

func TestRemoteNodePower_RefusesLocalhost(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	var rec recordedRequest
	recordJSON(f, "POST /api2/json/pve/remotes/r1/nodes/localhost/status", &rec, nil)
	for _, verb := range []string{"reboot", "shutdown"} {
		var buf bytes.Buffer
		err := run(deps, &buf, newPveNodeCmd(), "node", verb, "r1", "localhost", "--yes")
		require.ErrorContains(t, err, "localhost")
	}
	require.Empty(t, rec.method)
}
