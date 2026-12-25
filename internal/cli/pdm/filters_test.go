package pdm

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// TestListFilters_SentOnlyWhenSet drives every --folder, --view, --node, and
// --vmid filter: each set flag reaches the server under its API name, and
// without flags nothing is sent.
func TestListFilters_SentOnlyWhenSet(t *testing.T) {
	cases := []struct {
		name, pattern string
		cmd           func() *cobra.Command
		args          []string
		payload       any
		want          map[string]string
	}{
		{
			name: "remote ls", pattern: "GET /api2/json/remotes/remote", cmd: newRemoteLsCmd,
			args: []string{"ls"}, payload: []any{}, want: map[string]string{"folder": "eu/prod"},
		},
		{
			name: "updates summary", pattern: "GET /api2/json/remotes/updates/summary",
			cmd: newRemoteUpdatesSummaryCmd, args: []string{"summary"}, payload: map[string]any{},
			want: map[string]string{"folder": "eu", "view": "prod"},
		},
		{
			name: "task ls", pattern: "GET /api2/json/remotes/tasks/list", cmd: newRemoteTaskLsCmd,
			args: []string{"ls"}, payload: []any{},
			want: map[string]string{"folder": "eu", "view": "prod", "node": "pve1", "vmid": "100"},
		},
		{
			name: "task statistics", pattern: "GET /api2/json/remotes/tasks/statistics",
			cmd: newRemoteTaskStatisticsCmd, args: []string{"statistics"}, payload: map[string]any{},
			want: map[string]string{"folder": "eu", "view": "prod"},
		},
		{
			name: "resource ls", pattern: "GET /api2/json/resources/list", cmd: newResourceLsCmd,
			args: []string{"ls"}, payload: []any{}, want: map[string]string{"folder": "eu", "view": "prod"},
		},
		{
			name: "resource status", pattern: "GET /api2/json/resources/status", cmd: newResourceStatusCmd,
			args: []string{"status"}, payload: map[string]any{},
			want: map[string]string{"folder": "eu", "view": "prod"},
		},
		{
			name: "ceph ls", pattern: "GET /api2/json/ceph/clusters", cmd: newCephLsCmd,
			args: []string{"ls"}, payload: []any{}, want: map[string]string{"view": "prod"},
		},
		{
			name: "firewall status", pattern: "GET /api2/json/pve/firewall/status", cmd: newPveFirewallStatusCmd,
			args: []string{"status"}, payload: []any{}, want: map[string]string{"folder": "eu"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, set := range []bool{true, false} {
				f, pc := newFakeClient(t)
				var rec recordedRequest
				recordJSON(f, tc.pattern, &rec, tc.payload)

				args := append([]string{}, tc.args...)
				if set {
					for k, v := range tc.want {
						args = append(args, "--"+k, v)
					}
				}

				var buf bytes.Buffer
				require.NoError(t, run(depsFor(t, pc, output.FormatJSON, false), &buf, tc.cmd(), args...))

				if !set {
					require.Empty(t, rec.query)

					continue
				}
				require.Len(t, rec.query, len(tc.want))
				for k, v := range tc.want {
					require.Equal(t, v, rec.query.Get(k), k)
				}
			}
		})
	}
}

// TestRemoteTaskRefresh_SendsFolder asserts that `remote task refresh` sends
// --folder, and no folder without it.
func TestRemoteTaskRefresh_SendsFolder(t *testing.T) {
	for _, folder := range []string{"eu/prod", ""} {
		f, pc := newFakeClient(t)
		var rec recordedRequest
		recordJSON(f, "POST /api2/json/remotes/tasks/refresh", &rec, validUPID)

		args := []string{"refresh"}
		if folder != "" {
			args = append(args, "--folder", folder)
		}

		var buf bytes.Buffer
		require.NoError(t, run(depsFor(t, pc, output.FormatJSON, true), &buf, newRemoteTaskRefreshCmd(), args...))
		require.Equal(t, folder, rec.form.Get("folder"))
		require.Equal(t, folder != "", rec.form.Has("folder"))
	}
}

// TestRemoteAddUpdate_SendsFolderDisableAndACLDigest asserts that the remote
// placement and state flags reach the server only when set.
func TestRemoteAddUpdate_SendsFolderDisableAndACLDigest(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var add, upd recordedRequest
	recordJSON(f, "POST /api2/json/remotes/remote", &add, nil)
	recordJSON(f, "PUT /api2/json/remotes/remote/alpha", &upd, nil)

	addArgs := []string{"add", "alpha", "--type", "pve", "--authid", "root@pam", "--token", "s", "--node", "pve1"}
	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newRemoteAddCmd(), addArgs...))
	require.False(t, add.form.Has("folder"))
	require.False(t, add.form.Has("disable"))

	require.NoError(t, run(deps, &buf, newRemoteAddCmd(), append(addArgs, "--folder", "eu", "--disable")...))
	require.Equal(t, "eu", add.form.Get("folder"))
	require.Equal(t, "1", add.form.Get("disable"))

	require.NoError(t, run(deps, &buf, newRemoteUpdateCmd(), "update", "alpha", "--web-url", "https://x"))
	require.False(t, upd.form.Has("folder"))
	require.False(t, upd.form.Has("disable"))
	require.False(t, upd.form.Has("acl-digest"))

	require.NoError(t, run(deps, &buf, newRemoteUpdateCmd(),
		"update", "alpha", "--folder", "eu", "--disable=false", "--acl-digest", "abc"))
	require.Equal(t, "eu", upd.form.Get("folder"))
	require.Equal(t, "0", upd.form.Get("disable"))
	require.Equal(t, "abc", upd.form.Get("acl-digest"))
}

// TestConfigViewAddUpdate_SendsCommentAndSourceFolder asserts that the view
// comment and source folder flags reach the server only when set.
func TestConfigViewAddUpdate_SendsCommentAndSourceFolder(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var add, upd recordedRequest
	recordJSON(f, "POST /api2/json/config/views", &add, nil)
	recordJSON(f, "PUT /api2/json/config/views/prod", &upd, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newConfigViewAddCmd(), "add", "prod"))
	require.False(t, add.form.Has("comment"))
	require.False(t, add.form.Has("source-folder"))

	for _, c := range []struct {
		cmd  *cobra.Command
		verb string
		rec  *recordedRequest
	}{{newConfigViewAddCmd(), "add", &add}, {newConfigViewUpdateCmd(), "update", &upd}} {
		require.NoError(t, run(deps, &buf, c.cmd, c.verb, "prod", "--comment", "Prod", "--source-folder", "eu"))
		require.Equal(t, "Prod", c.rec.form.Get("comment"))
		require.Equal(t, "eu", c.rec.form.Get("source-folder"))
	}

	require.NoError(t, run(deps, &buf, newConfigViewUpdateCmd(), "update", "prod", "--include-all"))
	require.False(t, upd.form.Has("comment"))
	require.False(t, upd.form.Has("source-folder"))
}

// TestNodeConfigUpdate_SendsRetentionSettings asserts that the metrics and
// task retention settings reach the server only when set.
func TestNodeConfigUpdate_SendsRetentionSettings(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "PUT /api2/json/nodes/pdm-host/config", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newNodeConfigUpdateCmd(), "update", "pdm-host",
		"--metric-collection-interval", "120", "--remote-task-max-days", "14", "--task-log-max-days", "30"))
	require.Equal(t, "120", rec.form.Get("metric-collection-interval"))
	require.Equal(t, "14", rec.form.Get("remote-task-max-days"))
	require.Equal(t, "30", rec.form.Get("task-log-max-days"))

	require.NoError(t, run(deps, &buf, newNodeConfigUpdateCmd(), "update", "pdm-host", "--default-lang", "en"))
	require.Len(t, rec.form, 1)
}

// TestCuratedTables_ShowNewFields asserts that the curated tables carry the
// fields the server now returns.
func TestCuratedTables_ShowNewFields(t *testing.T) {
	cases := []struct {
		name, pattern string
		cmd           func() *cobra.Command
		args          []string
		payload       any
		want          []string
	}{
		{
			name: "remote ls", pattern: "GET /api2/json/remotes/remote", cmd: newRemoteLsCmd, args: []string{"ls"},
			payload: []map[string]any{{
				"id": "a", "type": "pve", "authid": "root@pam", "nodes": []string{"pve1"},
				"folder": "eu/prod", "disable": true, "cluster": false,
			}},
			want: []string{"FOLDER", "DISABLED", "CLUSTER", "eu/prod", "true", "false"},
		},
		{
			name: "view ls", pattern: "GET /api2/json/config/views", cmd: newConfigViewLsCmd, args: []string{"ls"},
			payload: []map[string]any{{"id": "prod", "comment": "Production", "source-folder": "eu/prod"}},
			want:    []string{"COMMENT", "SOURCE-FOLDER", "Production", "eu/prod"},
		},
		{
			name: "ceph ls", pattern: "GET /api2/json/ceph/clusters", cmd: newCephLsCmd, args: []string{"ls"},
			payload: []map[string]any{{"cluster": "f", "muted-count": 7, "remotes": []string{"r1", "r2"}}},
			want:    []string{"MUTED", "REMOTES", "7", "r1,r2"},
		},
		{
			name: "resource ls", pattern: "GET /api2/json/resources/list", cmd: newResourceLsCmd, args: []string{"ls"},
			payload: []map[string]any{{"remote": "a", "resources": []map[string]any{
				{"id": "remote/a/guest/100", "type": "pve-qemu", "lock": "backup"},
			}}},
			want: []string{"LOCK", "backup"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, pc := newFakeClient(t)
			f.HandleJSON(tc.pattern, tc.payload)

			var buf bytes.Buffer
			require.NoError(t, run(depsFor(t, pc, output.FormatTable, false), &buf, tc.cmd(), tc.args...))
			for _, w := range tc.want {
				require.Contains(t, buf.String(), w)
			}
		})
	}
}

// TestResourceTopEntities_LeaderboardTypes asserts that --leaderboard-type is
// sent once per value, that the three optional lists are rendered, and that
// an unknown list name is refused.
func TestResourceTopEntities_LeaderboardTypes(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	entry := func(remote, id string) map[string]any {
		return map[string]any{"remote": remote, "resource": map[string]any{"id": id}}
	}
	var rec recordedRequest
	recordJSON(f, "GET /api2/json/resources/top-entities", &rec, map[string]any{
		"guest-memory":  []map[string]any{entry("a", "guest/mem")},
		"storage-usage": []map[string]any{entry("b", "storage/full")},
		"guest-io": []map[string]any{{
			"ranking": "guest-net-in", "entries": []map[string]any{entry("c", "guest/net")},
		}},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newResourceTopEntitiesCmd(), "top-entities",
		"--leaderboard-type", "guest-memory", "--leaderboard-type", "storage-usage",
		"--leaderboard-type", "guest-net-in"))
	require.Equal(t, []string{"guest-memory", "storage-usage", "guest-net-in"}, rec.query["leaderboard-type"])
	for _, w := range []string{"guest-memory", "guest/mem", "storage/full", "guest-net-in", "guest/net"} {
		require.Contains(t, buf.String(), w)
	}

	require.NoError(t, run(deps, &buf, newResourceTopEntitiesCmd(), "top-entities"))
	require.Empty(t, rec.query)

	err := run(deps, &buf, newResourceTopEntitiesCmd(), "top-entities", "--leaderboard-type", "bogus")
	require.ErrorContains(t, err, "--leaderboard-type")
}
