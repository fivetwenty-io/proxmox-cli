package pdm

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const accessLogPath = "/api2/json/nodes/pdm-host/access-log"

func TestNodeAccessLog_ListRendersAndSendsFilters(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+accessLogPath, &rec, map[string]any{
		"complete": false, "gaps": []any{}, "invalid-lines": 0, "next-cursor": "n1",
		"entries": []map[string]any{{"method": "GET", "uri": "/api2/json/version", "status": 200}},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAccessLogCmd(),
		"access-log", "pdm-host"))
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "/api2/json/version")
	require.Contains(t, buf.String(), "--cursor n1")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAccessLogCmd(),
		"access-log", "pdm-host", "--limit", "5", "--user-agent", "curl", "--auth-id-exact", "--since", "10"))
	require.Equal(t, "5", rec.query.Get("limit"))
	require.Equal(t, "curl", rec.query.Get("user-agent"))
	require.Equal(t, "1", rec.query.Get("auth-id-exact"))
	require.Equal(t, "10", rec.query.Get("since"))
	require.Len(t, rec.query, 4)
}

func TestNodeAccessLog_Stats(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+accessLogPath+"/stats", &rec, map[string]any{
		"complete": true, "covered": []any{}, "gaps": []any{}, "invalid-lines": 0, "since": 1, "until": 2,
		"total": map[string]any{"requests": 7}, "auth-ids": map[string]any{"rows": []any{map[string]any{"key": "root@pam", "requests": 7}}},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAccessLogCmd(),
		"access-log", "stats", "pdm-host"))
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "total-requests")
	require.Contains(t, buf.String(), "root@pam (7)")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeAccessLogCmd(),
		"access-log", "stats", "pdm-host", "--top", "3", "--bucket", "60"))
	require.Equal(t, "3", rec.query.Get("top"))
	require.Equal(t, "60", rec.query.Get("bucket"))
}

func TestNodeAccessLog_NullReplyFails(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+accessLogPath, &rec, nil)
	recordJSON(f, "GET "+accessLogPath+"/stats", &rec, nil)
	deps := depsFor(t, pc, output.FormatPlain, false)

	var buf bytes.Buffer
	require.ErrorContains(t, run(deps, &buf, newNodeAccessLogCmd(), "access-log", "pdm-host"), "access log")
	require.ErrorContains(t, run(deps, &buf, newNodeAccessLogCmd(), "access-log", "stats", "pdm-host"), "statistics")
}
