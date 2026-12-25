package pdm

import (
	"bytes"
	"net/url"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemoteApt(t *testing.T) {
	products := []struct {
		name string
		cmd  func() *cobra.Command
	}{{"pve", newPveNodeCmd}, {"pbs", newPbsNodeCmd}}

	cases := []struct {
		verb  string
		path  string
		args  []string
		query url.Values
		reply any
		want  string
	}{
		{"history", "history", nil, url.Values{},
			[]map[string]any{{"start-time": 0, "start-index": 0, "command-line": "apt upgrade",
				"packages": []map[string]any{{"action": "upgrade"}}}}, "1 upgrade"},
		{"history", "history", nil, url.Values{},
			[]map[string]any{{"start-time": 10, "start-index": 0, "command-line": "apt upgrade", "running": true}},
			"running"},
		{"history", "history", []string{"--limit", "5", "--package", "zfs", "--since", "10", "--until", "20"},
			url.Values{"limit": {"5"}, "package": {"zfs"}, "since": {"10"}, "until": {"20"}}, []any{}, "COMMAND"},
		{"termlog", "termlog", []string{"--start-time", "10"}, url.Values{"start-time": {"10"}},
			"Setting up zfs", "Setting up zfs"},
		{"termlog", "termlog", []string{"--start-time", "10", "--start-index", "1", "--format", "styled"},
			url.Values{"start-time": {"10"}, "start-index": {"1"}, "format": {"styled"}}, "x", "x"},
		{"installed-changelog", "installed-changelog", []string{"--name", "zfs"}, url.Values{"name": {"zfs"}},
			[]map[string]any{{"package": "zfs", "version": "2.3", "changes": "  * fix things"}}, "fix things"},
		{"installed-changelog", "installed-changelog",
			[]string{"--name", "zfs", "--since-version", "1", "--to-version", "2"},
			url.Values{"name": {"zfs"}, "since-version": {"1"}, "to-version": {"2"}}, []any{}, "VERSION"},
		{"transaction-changelogs", "transaction-changelogs", []string{"--start-time", "10", "--start-index", "2"},
			url.Values{"start-time": {"10"}, "start-index": {"2"}},
			[]map[string]any{{"packages": []string{"zfsutils"}, "entries": []any{}}}, "zfsutils"},
		{"update-changelogs", "update-changelogs", nil, url.Values{},
			[]map[string]any{{"packages": []string{"qemu-server"}, "entries": []any{}}}, "qemu-server"},
	}

	for _, p := range products {
		for _, tc := range cases {
			t.Run(p.name+" "+tc.verb, func(t *testing.T) {
				f, pc := newFakeClient(t)
				deps := depsFor(t, pc, output.FormatTable, false)

				var rec recordedRequest
				route := "GET /api2/json/" + p.name + "/remotes/r1/nodes/n1/apt/" + tc.path
				recordJSON(f, route, &rec, tc.reply)

				var buf bytes.Buffer
				args := append([]string{"node", "apt", tc.verb, "r1", "n1"}, tc.args...)
				require.NoError(t, run(deps, &buf, p.cmd(), args...))
				require.Equal(t, "GET", rec.method)
				require.Equal(t, tc.query, rec.query)
				require.Contains(t, buf.String(), tc.want)

				recordJSON(f, route, &rec, nil)
				buf.Reset()
				// A null reply must not panic; lists render empty.
				if err := run(deps, &buf, p.cmd(), args...); err != nil {
					require.ErrorContains(t, err, "r1")
				}
			})
		}
	}
}
