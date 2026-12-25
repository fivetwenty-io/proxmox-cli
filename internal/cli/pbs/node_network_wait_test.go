package pbs

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const reloadUPID = "UPID:localhost:00001234:00005678:00000001:65000000:srvreload:networking:root@pam:"

func runNetworkApply(t *testing.T, status http.HandlerFunc) error {
	t.Helper()
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+nodeAPIBase+"/network", &rec, reloadUPID)
	f.HandleFunc("GET "+nodeAPIBase+"/tasks/"+reloadUPID+"/status", status)

	var buf bytes.Buffer
	return run(depsFor(t, pc, output.FormatPlain, false), &buf, newNodeCmd(), "node", "network", "apply")
}

func TestNodeNetworkApply_LostConnectionWhileWaiting(t *testing.T) {
	err := runNetworkApply(t, func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	require.ErrorContains(t, err, "the server accepted the reload")
	require.ErrorContains(t, err, "pmx pbs node tasks show '"+reloadUPID+"' --node localhost")
}

func TestNodeNetworkApply_FailedTaskKeepsItsError(t *testing.T) {
	err := runNetworkApply(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"ifreload failed"}}`))
	})
	require.ErrorContains(t, err, "ifreload failed")
	require.NotContains(t, err.Error(), "accepted")
}

func TestNodeNetworkApply_HelpCoversALostConnection(t *testing.T) {
	cmd := newNodeNetworkApplyCmd(&nodeFlags{})
	require.Contains(t, cmd.Long, "--async")
	require.Contains(t, cmd.Long, "pmx pbs node tasks show")
}
