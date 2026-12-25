package pdm

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

func TestRemotePbsResources(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)

	var rec recordedRequest
	recordJSON(f, "GET /api2/json/pbs/remotes/r1/resources", &rec, []map[string]any{
		{"type": "pbs-node", "id": "remote/r1/node", "cpu": 0.5, "maxcpu": 8, "mem": 1, "maxmem": 2},
		{"type": "pbs-datastore", "id": "remote/r1/datastore/tank", "name": "tank", "disk": 10, "maxdisk": 100,
			"maintenance": "offline", "error": "cannot open datastore"},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPbsCmd(), "pbs", "resources", "r1"))
	require.Equal(t, "GET", rec.method)
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "tank")
	require.Contains(t, buf.String(), "pbs-node")
	require.Contains(t, buf.String(), "offline")
	require.Contains(t, buf.String(), "cannot open datastore")

	require.NoError(t, run(deps, &buf, newPbsCmd(), "pbs", "resources", "r1", "--max-age", "0"))
	require.Equal(t, "0", rec.query.Get("max-age"))

	recordJSON(f, "GET /api2/json/pbs/remotes/r1/resources", &rec, nil)
	buf.Reset()
	require.NoError(t, run(deps, &buf, newPbsCmd(), "pbs", "resources", "r1"))
}

func TestRemoteCapabilitiesCPU(t *testing.T) {
	f, pc := newFakeClient(t)
	deps := depsFor(t, pc, output.FormatTable, false)
	route := "GET /api2/json/pve/remotes/r1/nodes/n1/capabilities/qemu/cpu"

	var rec recordedRequest
	recordJSON(f, route, &rec, []map[string]any{
		{"name": "x86-64-v3", "vendor": "GenuineIntel", "custom": false},
		{"name": "custom-db", "vendor": "AuthenticAMD", "custom": true},
	})

	var buf bytes.Buffer
	require.NoError(t, run(deps, &buf, newPveNodeCmd(), "node", "capabilities", "cpu", "r1", "n1"))
	require.Empty(t, rec.query)
	require.Contains(t, buf.String(), "x86-64-v3")
	require.Contains(t, buf.String(), "custom-db")

	require.NoError(t, run(deps, &buf, newPveNodeCmd(), "node", "capabilities", "cpu", "r1", "n1",
		"--arch", "aarch64"))
	require.Equal(t, "aarch64", rec.query.Get("arch"))

	recordJSON(f, route, &rec, nil)
	buf.Reset()
	require.NoError(t, run(deps, &buf, newPveNodeCmd(), "node", "capabilities", "cpu", "r1", "n1"))
}
