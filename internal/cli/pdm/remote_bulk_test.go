package pdm

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemoteBulk_SendsRequest(t *testing.T) {
	cases := []struct {
		verb  string
		flags []string
		form  map[string]string
	}{
		{"start", nil, nil},
		{"start", []string{"--max-workers", "2"}, map[string]string{"max-workers": "2"}},
		{"shutdown", []string{"--timeout", "30", "--force-stop"},
			map[string]string{"timeout": "30", "force-stop": "1"}},
		{"shutdown", []string{"--force-stop=false"}, map[string]string{"force-stop": "0"}},
		{"hibernate", nil, nil},
		{"migrate", []string{"--target-node", "pve2"}, map[string]string{"target": "pve2"}},
		{"migrate", []string{"--target-node", "pve2", "--online", "--with-local-disks"},
			map[string]string{"target": "pve2", "online": "1", "with-local-disks": "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			f, pc := newFakeClient(t)
			deps := depsFor(t, pc, output.FormatJSON, true)

			var rec recordedRequest
			recordJSON(f, "POST /api2/json/pve/remotes/r1/bulk-action/guest/"+tc.verb, &rec, "pve:r1!"+validUPID)

			var buf bytes.Buffer
			args := append([]string{"bulk", tc.verb, "r1", "--vmid", "100,101", "--vmid", "102", "--yes"}, tc.flags...)
			require.NoError(t, run(deps, &buf, newPveBulkCmd(), args...))
			require.Equal(t, "POST", rec.method)
			require.Equal(t, []string{"100", "101", "102"}, splitAll(rec.form["vms"]))
			require.Len(t, rec.form, len(tc.form)+1, "unset flags must send nothing: %v", rec.form)
			for k, v := range tc.form {
				require.Equal(t, v, rec.form.Get(k))
			}
			require.Contains(t, buf.String(), validUPID)
		})
	}
}

func TestRemoteBulk_Refusals(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, true)
	var rec recordedRequest
	recordJSON(f, "POST /api2/json/pve/remotes/r1/bulk-action/guest/start", &rec, nil)

	var buf bytes.Buffer
	require.ErrorContains(t, run(deps, &buf, newPveBulkCmd(), "bulk", "start", "r1", "--vmid", "100"), "--yes/-y")
	require.ErrorContains(t, run(deps, &buf, newPveBulkCmd(), "bulk", "start", "r1", "--yes"), "vmid")
	require.ErrorContains(t,
		run(deps, &buf, newPveBulkCmd(), "bulk", "start", "r1", "--yes", "--vmid", "abc"), "invalid")
	require.Empty(t, rec.method)

	require.Error(t, run(deps, &buf, newPveBulkCmd(), "bulk", "start", "r1", "--yes", "--vmid", "100"),
		"a null reply carries no task")
}

// The server stops guests hard unless told not to, so the help and the prompt
// must say so, and the migrate prompt must name the destination.
func TestRemoteBulk_PromptsSayWhatHappens(t *testing.T) {
	old := cli.StdinInteractive
	t.Cleanup(func() { cli.StdinInteractive = old })
	cli.StdinInteractive = func(io.Reader) bool { return true }
	require.Equal(t, "true", newPveBulkShutdownCmd().Flags().Lookup("force-stop").DefValue)

	cases := []struct {
		args []string
		want string
		not  string
	}{
		{[]string{"shutdown"}, "stopping those still running after the timeout?", "shutdown guests"},
		{[]string{"shutdown", "--force-stop=false"}, `on PVE remote "r1"?`, "stopping"},
		{[]string{"migrate", "--target-node", "pve9", "--online"}, `to node "pve9", online?`, "stopping"},
	}
	for _, tc := range cases {
		_, pc := newFakeClient(t)
		deps := depsFor(t, pc, output.FormatTable, false)
		var buf bytes.Buffer
		cmd := newPveBulkCmd()
		cmd.SetIn(strings.NewReader("n\n"))
		require.NoError(t, run(deps, &buf, cmd, append([]string{"bulk", tc.args[0], "r1", "--vmid", "100"},
			tc.args[1:]...)...))
		require.Contains(t, buf.String(), tc.want)
		require.NotContains(t, buf.String(), tc.not)
		require.Contains(t, buf.String(), "Aborted")
	}
}

// splitAll flattens repeated and comma-joined form values into one list.
func splitAll(values []string) []string {
	var out []string
	for _, v := range values {
		out = append(out, strings.Split(v, ",")...)
	}
	return out
}
