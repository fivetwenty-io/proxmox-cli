package pdm

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// TestResourceLs_FlattensSortsAndRendersErrorRow asserts that `resource ls`
// flattens the per-remote wrapper envelopes into one row per resource,
// sorts by remote then id, infers TYPE from the id prefix, and renders a
// remote that failed to respond as a single "error" row.
func TestResourceLs_FlattensSortsAndRendersErrorRow(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)

	f.HandleJSON("GET /api2/json/resources/list", []map[string]any{
		{
			"remote": "zeta",
			"resources": []map[string]any{
				{"id": "qemu/100", "name": "vm100", "node": "pve1", "status": "running"},
			},
		},
		{
			"remote": "alpha",
			"resources": []map[string]any{
				{"id": "storage/local", "node": "pve1", "status": "available"},
				{"id": "node/pve1", "node": "pve1", "status": "online"},
			},
		},
		{"remote": "broken", "error": "connection refused"},
	})

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceLsCmd(), "ls")
	require.NoError(t, err)

	var got []map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got, 4)

	// alpha sorts before broken sorts before zeta; within alpha, node/pve1 sorts before storage/local.
	require.Equal(t, "alpha", got[0]["remote"])
	require.Equal(t, "node/pve1", got[0]["id"])
	require.Equal(t, "alpha", got[1]["remote"])
	require.Equal(t, "storage/local", got[1]["id"])
	require.Equal(t, "broken", got[2]["remote"])
	require.Equal(t, "connection refused", got[2]["error"])
	require.Equal(t, "zeta", got[3]["remote"])
	require.Equal(t, "qemu/100", got[3]["id"])
}

// TestResourceLs_TableTypeColumnShowsResourceType asserts that the TYPE column
// renders each entry's "type" field, not the leading "remote" segment of its
// PDM id, and that an entry without a type field falls back to the id prefix.
func TestResourceLs_TableTypeColumnShowsResourceType(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	f.HandleJSON("GET /api2/json/resources/list", []map[string]any{
		{
			"remote": "alpha",
			"resources": []map[string]any{
				{"id": "remote/alpha/guest/100", "type": "pve-qemu", "name": "vm100", "node": "pve1", "status": "running"},
				{"id": "remote/alpha/storage/pve1/local", "type": "pve-storage", "node": "pve1", "status": "available"},
				{"id": "qemu/200", "name": "legacy", "node": "pve1", "status": "stopped"},
			},
		},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newResourceLsCmd(), "ls"))

	// The table is box-drawn; keep only the lines that carry cells.
	var cells [][]string
	for line := range strings.SplitSeq(buf.String(), "\n") {
		if !strings.Contains(line, "│") {
			continue
		}

		var row []string
		for cell := range strings.SplitSeq(strings.Trim(line, "│ "), "│") {
			row = append(row, strings.TrimSpace(cell))
		}
		cells = append(cells, row)
	}
	require.Len(t, cells, 4, "output:\n%s", buf.String())
	require.Equal(t, []string{"REMOTE", "TYPE", "ID", "NAME", "NODE", "STATUS", "LOCK"}, cells[0])

	var types []string
	for _, row := range cells[1:] {
		types = append(types, row[1])
	}
	require.Equal(t, []string{"qemu", "pve-qemu", "pve-storage"}, types)
	require.NotContains(t, types, "remote")
}

// TestResourceLs_ValidatesResourceType asserts that `resource ls` validates
// --resource-type against the enum before issuing any request.
func TestResourceLs_ValidatesResourceType(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceLsCmd(), "ls", "--resource-type", "bogus")
	require.Error(t, err)
	require.ErrorContains(t, err, "--resource-type must be one of")
}

// TestResourceLs_SendsFilterFlags asserts that `resource ls` encodes every
// filter flag onto the expected query parameter names.
func TestResourceLs_SendsFilterFlags(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "GET /api2/json/resources/list", &rec, []map[string]any{})

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceLsCmd(), "ls",
		"--max-age", "60", "--resource-type", "qemu", "--search", "web", "--view", "prod")
	require.NoError(t, err)

	require.Equal(t, "GET", rec.method)
	require.Equal(t, "60", rec.query.Get("max-age"))
	require.Equal(t, "qemu", rec.query.Get("resource-type"))
	require.Equal(t, "web", rec.query.Get("search"))
	require.Equal(t, "prod", rec.query.Get("view"))
}

// TestResourceLocationInfo_RendersRemotes asserts that `resource
// location-info` sends its filter flags and prints one row per remote, sorted
// by name, with the location data the server returned.
func TestResourceLocationInfo_RendersRemotes(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "GET /api2/json/resources/location-info", &rec, map[string]any{
		"zulu":  map[string]any{"pve9": map[string]any{"latitude": 48.2}},
		"alpha": map[string]any{"pve1": map[string]any{"latitude": 52.5}},
	})

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceLocationInfoCmd(), "location-info", "--view", "prod", "--max-age", "0")
	require.NoError(t, err)

	require.Equal(t, "prod", rec.query.Get("view"))
	require.Equal(t, "0", rec.query.Get("max-age"))
	out := buf.String()
	require.Contains(t, out, "52.5")
	require.Less(t, strings.Index(out, "alpha"), strings.Index(out, "zulu"))
}

// TestResourceLocationInfo_UnsetFlagsSendNothing asserts that no query is
// sent without flags and that structured output is the server's map.
func TestResourceLocationInfo_UnsetFlagsSendNothing(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)

	var rec recordedRequest
	recordJSON(f, "GET /api2/json/resources/location-info", &rec, map[string]any{
		"alpha": map[string]any{"city": "Vienna"},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newResourceLocationInfoCmd(), "location-info"))
	require.Empty(t, rec.query)
	require.JSONEq(t, `{"alpha":{"city":"Vienna"}}`, buf.String())
}

// TestResourceStatus_RendersCounts asserts that `resource status` renders the
// counts, usage statistics, and failed remotes the server sends.
func TestResourceStatus_RendersCounts(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)

	f.HandleJSON("GET /api2/json/resources/status", map[string]any{
		"remotes":             2,
		"failed_remotes":      1,
		"failed_remotes_list": []map[string]any{{"name": "beta", "error": "timeout", "remote_type": "pbs"}},
		"qemu":                map[string]any{"running": 3, "stopped": 1, "template": 0, "unknown": 0},
		"pve_cpu_stats":       map[string]any{"used": 1.5, "max": 16, "allocated": 8},
		"sdn_zones":           map[string]any{"available": 1, "error": 0, "pending": 0, "unknown": 0},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newResourceStatusCmd(), "status"))

	var got map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.InDelta(t, 2, got["remotes"], 0)
	require.InDelta(t, 1, got["failed_remotes"], 0)
	require.Equal(t, "timeout", got["failed_remotes_list"].([]any)[0].(map[string]any)["error"])
	require.InDelta(t, 3, got["qemu"].(map[string]any)["running"], 0)
	require.InDelta(t, 8, got["pve_cpu_stats"].(map[string]any)["allocated"], 0)
}

// TestResourceSubscription_SortsByRemote asserts that `resource
// subscription` sorts entries by remote and renders state/error columns.
func TestResourceSubscription_SortsByRemote(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)

	f.HandleJSON("GET /api2/json/resources/subscription", []map[string]any{
		{"remote": "zeta", "state": "active"},
		{"remote": "alpha", "state": "none", "error": "unreachable"},
	})

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceSubscriptionCmd(), "subscription")
	require.NoError(t, err)

	var got []map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got, 2)
	require.Equal(t, "alpha", got[0]["remote"])
	require.Equal(t, "zeta", got[1]["remote"])
}

// TestResourceTopEntities_ValidatesTimeframe asserts that `resource
// top-entities` validates --timeframe against the enum before issuing any request.
func TestResourceTopEntities_ValidatesTimeframe(t *testing.T) {
	_, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceTopEntitiesCmd(), "top-entities", "--timeframe", "bogus")
	require.Error(t, err)
	require.ErrorContains(t, err, "--timeframe must be one of")
}

// TestResourceTopEntities_PreservesRankOrder asserts that `resource
// top-entities` renders rows for each metric group in the server-provided
// rank order (not re-sorted), grouped guest-cpu, node-cpu, node-memory.
func TestResourceTopEntities_PreservesRankOrder(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatJSON, false)

	f.HandleJSON("GET /api2/json/resources/top-entities", map[string]any{
		"guest-cpu": []map[string]any{
			{"remote": "alpha", "resource": map[string]any{"id": "qemu/200"}},
			{"remote": "alpha", "resource": map[string]any{"id": "qemu/100"}},
		},
		"node-cpu":    []map[string]any{{"remote": "alpha", "resource": map[string]any{"id": "node/pve1"}}},
		"node-memory": []map[string]any{{"remote": "alpha", "resource": map[string]any{"id": "node/pve1"}}},
	})

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceTopEntitiesCmd(), "top-entities")
	require.NoError(t, err)

	var got []map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got, 4)
	require.Equal(t, "guest-cpu", got[0]["metric"])
	require.Equal(t, "qemu/200", got[0]["resource"].(map[string]any)["id"], "rank order must be preserved, not sorted")
	require.Equal(t, "qemu/100", got[1]["resource"].(map[string]any)["id"])
	require.Equal(t, "node-cpu", got[2]["metric"])
	require.Equal(t, "node-memory", got[3]["metric"])
}

// resourceStatusFixture is a GET /resources/status response with one failed
// remote.
func resourceStatusFixture() map[string]any {
	return map[string]any{
		"remotes":        2,
		"failed_remotes": 1,
		"failed_remotes_list": []map[string]any{
			{"name": "beta", "remote_type": "pve", "error": "unreachable"},
		},
		"qemu":             map[string]any{"running": 3, "stopped": 1, "template": 0, "unknown": 0},
		"pve_memory_stats": map[string]any{"avail": 40, "total": 100, "used": 60},
		"pve_cpu_stats":    map[string]any{"max": 16, "used": 2.5},
	}
}

// TestResourceStatus_RendersFlattenedKeys asserts that `resource status`
// renders each nested count and statistic as its own row.
func TestResourceStatus_RendersFlattenedKeys(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatPlain, false)

	f.HandleJSON("GET /api2/json/resources/status", resourceStatusFixture())

	var buf bytes.Buffer
	err := run(deps, &buf, newResourceStatusCmd(), "status")
	require.NoError(t, err)

	for _, want := range []string{
		"qemu.running", "pve_memory_stats.used", "pve_cpu_stats.used", "2.5",
		"failed_remotes", "unreachable",
	} {
		require.Contains(t, buf.String(), want)
	}
}
