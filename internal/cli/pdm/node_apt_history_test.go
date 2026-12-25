package pdm

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const aptPath = "/api2/json/nodes/pdm-host/apt/"

func TestNodeAptHistory(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+aptPath+"history", &rec, []map[string]any{{
		"start-time": 1793534400, "command-line": "apt-get dist-upgrade",
		"packages": []map[string]any{{"action": "upgrade", "package": "a"}},
	}})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptHistoryCmd(),
		"history", "pdm-host"))
	require.Equal(t, http.MethodGet, rec.method)
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "1 upgrade")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptHistoryCmd(),
		"history", "pdm-host", "--limit", "3", "--package", "p", "--since", "100", "--until", "200"))
	require.Equal(t, "3", rec.query.Get("limit"))
	require.Equal(t, "p", rec.query.Get("package"))
	require.Equal(t, "100", rec.query.Get("since"))
	require.Equal(t, "200", rec.query.Get("until"))
}

func TestNodeAptTermlog(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+aptPath+"termlog", &rec, "Setting up a ...")

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptTermlogCmd(),
		"termlog", "pdm-host", "--start-time", "100"))
	require.Equal(t, "100", rec.query.Get("start-time"))
	require.Len(t, rec.query, 1)
	require.Contains(t, buf.String(), "Setting up a")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptTermlogCmd(),
		"termlog", "pdm-host", "--start-time", "100", "--start-index", "2", "--format", "styled"))
	require.Equal(t, "2", rec.query.Get("start-index"))
	require.Equal(t, "styled", rec.query.Get("format"))
}

func TestNodeAptInstalledChangelog(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+aptPath+"installed-changelog", &rec, []map[string]any{
		{"package": "pdm", "version": "1.2.2", "changes": "\n  * fix a thing\n"},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptInstalledChangelogCmd(),
		"installed-changelog", "pdm-host", "--name", "pdm"))
	require.Equal(t, "pdm", rec.query.Get("name"))
	require.Len(t, rec.query, 1)
	require.Contains(t, buf.String(), "* fix a thing")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptInstalledChangelogCmd(),
		"installed-changelog", "pdm-host", "--name", "pdm", "--since-version", "1.0", "--to-version", "1.2"))
	require.Equal(t, "1.0", rec.query.Get("since-version"))
	require.Equal(t, "1.2", rec.query.Get("to-version"))
}

func TestNodeAptGroupedChangelogs(t *testing.T) {
	f, pc := newFakeClient(t)
	var tx, up recordedRequest
	group := []map[string]any{{"packages": []string{"a", "a-doc"}, "entries": []map[string]any{
		{"package": "a", "version": "2.0"},
	}}}
	recordJSON(f, "GET "+aptPath+"transaction-changelogs", &tx, group)
	recordJSON(f, "GET "+aptPath+"update-changelogs", &up, group)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptTransactionChangelogsCmd(),
		"transaction-changelogs", "pdm-host", "--start-time", "100"))
	require.Equal(t, "100", tx.query.Get("start-time"))
	require.Len(t, tx.query, 1)
	require.Contains(t, buf.String(), "a,a-doc")

	buf.Reset()
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAptUpdateChangelogsCmd(),
		"update-changelogs", "pdm-host"))
	require.Empty(t, up.query)
	require.Contains(t, buf.String(), "a 2.0")
}

func TestNodeAptHistoryFamily_EmptyReplies(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	for _, p := range []string{"history", "installed-changelog", "transaction-changelogs", "update-changelogs", "termlog"} {
		recordJSON(f, "GET "+aptPath+p, &rec, nil)
	}
	deps := depsFor(t, pc, output.FormatJSON, false)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newNodeAptHistoryCmd(), "history", "pdm-host"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newNodeAptInstalledChangelogCmd(), "installed-changelog", "pdm-host", "--name", "x"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newNodeAptTransactionChangelogsCmd(),
		"transaction-changelogs", "pdm-host", "--start-time", "1"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newNodeAptUpdateChangelogsCmd(), "update-changelogs", "pdm-host"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newNodeAptTermlogCmd(), "termlog", "pdm-host", "--start-time", "1"))
	require.JSONEq(t, `""`, buf.String())
}

func TestNodeAptHistory_MarksRunningTransactions(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+aptPath+"history", &rec, []map[string]any{{
		"start-time": 1793534400, "command-line": "apt-get dist-upgrade", "running": true,
	}})

	var buf bytes.Buffer
	cmd := newNodeAptHistoryCmd()
	require.Contains(t, cmd.Long, "END reads running")
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, cmd, "history", "pdm-host"))
	require.Contains(t, buf.String(), "running")
}
