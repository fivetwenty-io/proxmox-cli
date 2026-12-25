package pdm

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const projectionPath = "/api2/json/access/permission-projection"

func TestPermissionProjection(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+projectionPath, &rec, map[string]any{
		"paths": map[string]any{
			"/resource": map[string]any{"exact": 1, "child": 2, "subtree": 3},
			"/access":   map[string]any{"exact": 4, "child": 0, "subtree": 4},
		},
		"unavailable": []string{"folders"},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newPermissionProjectionCmd(), "projection"))
	require.Empty(t, rec.query)
	out := buf.String()
	require.Less(t, bytes.Index(buf.Bytes(), []byte("/access")), bytes.Index(buf.Bytes(), []byte("/resource")))
	require.Contains(t, out, "SUBTREE")
	require.Contains(t, out, "Warning")
	require.Contains(t, out, "folders")
}

func TestPermissionProjection_EmptyAndNull(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+projectionPath, &rec, map[string]any{"paths": map[string]any{}})
	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatJSON, false), &buf, newPermissionProjectionCmd(), "projection"))
	require.JSONEq(t, `{"paths":{}}`, buf.String())

	f2, pc2 := newFakeClient(t)
	recordJSON(f2, "GET "+projectionPath, &rec, nil)
	require.Error(t, run(depsFor(t, pc2, output.FormatJSON, false), &buf, newPermissionProjectionCmd(), "projection"))
}
