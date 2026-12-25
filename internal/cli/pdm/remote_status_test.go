package pdm

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemoteStatus(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET /api2/json/remotes/status", &rec, []map[string]any{{
		"remote": "r1", "status": "Warning", "last-collection": 100, "same-cluster": []string{"r2"},
		"unreachable-endpoints": []map[string]any{{"hostname": "10.0.0.1", "error": "timeout"}},
		"versions":              map[string]any{"n2": "9.1", "n1": "9.0"},
	}})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newRemoteStatusCmd(), "status"))
	require.Empty(t, rec.query)
	for _, want := range []string{"Warning", "r2", "10.0.0.1: timeout", "n1=9.0,n2=9.1", "1970-01-01"} {
		require.Contains(t, buf.String(), want)
	}

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newRemoteStatusCmd(),
		"status", "--folder", "prod", "--refresh-versions"))
	require.Equal(t, "prod", rec.query.Get("folder"))
	require.Equal(t, "1", rec.query.Get("refresh-versions"))
}

func TestRemotePackageVersions(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET /api2/json/remotes/remote/r1/package-versions", &rec, []map[string]any{
		{"node": "n1", "last-refresh": 100, "running-kernel": "6.14", "versions": []map[string]any{
			{"package": "pve-manager", "version": "9.0.1", "state": "installed"},
		}},
		{"node": "n2", "last-refresh": 100, "versions": []any{}},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newRemotePackageVersionsCmd(),
		"package-versions", "r1"))
	require.Empty(t, rec.query)
	for _, want := range []string{"pve-manager", "9.0.1", "6.14", "n2"} {
		require.Contains(t, buf.String(), want)
	}
}

func TestRemoteTaskMigrations(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET /api2/json/remotes/tasks/migrations", &rec, []map[string]any{{
		"guest-type": "qemu", "vmid": 101, "node": "n1", "remote": "r1", "target-node": "n2", "upid": "r1!UPID:x",
	}})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newRemoteTaskMigrationsCmd(), "migrations"))
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "101")
	require.Contains(t, buf.String(), "n2")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newRemoteTaskMigrationsCmd(),
		"migrations", "--view", "v1"))
	require.Equal(t, "v1", rec.query.Get("view"))
}

func TestRemoteStatusFamily_EmptyReplies(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET /api2/json/remotes/status", &rec, nil)
	recordJSON(f, "GET /api2/json/remotes/remote/r1/package-versions", &rec, nil)
	recordJSON(f, "GET /api2/json/remotes/tasks/migrations", &rec, nil)
	deps := depsFor(t, pc, output.FormatJSON, false)

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newRemoteStatusCmd(), "status"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newRemotePackageVersionsCmd(), "package-versions", "r1"))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	require.NoError(t, run(deps, &buf, newRemoteTaskMigrationsCmd(), "migrations"))
	require.JSONEq(t, "[]", buf.String())
}
