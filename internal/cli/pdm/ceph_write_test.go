package pdm

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const (
	cephClusterPath = "/api2/json/ceph/clusters/fsid-1234"
	cephRemoteUPID  = "pve:r1!UPID:pve1:00000C86:0000000B:685F9A3C:cephflags::root@pam:"
)

func TestCephFlagsUpdate_SendsOnlySetFlagsAsync(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+cephClusterPath+"/flags", &rec, cephRemoteUPID)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, true), &buf, newCephFlagsUpdateCmd(),
		"flags-update", "fsid-1234", "--noout", "--nodeep-scrub=false"))
	require.Equal(t, http.MethodPut, rec.method)
	require.Len(t, rec.form, 2)
	require.Equal(t, "1", rec.form.Get("noout"))
	require.Equal(t, "0", rec.form.Get("nodeep-scrub"))
	require.Contains(t, buf.String(), cephRemoteUPID)
}

func TestCephFlagsUpdate_WaitsOnTheRemoteTask(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec, status recordedRequest
	recordJSON(f, "PUT "+cephClusterPath+"/flags", &rec, cephRemoteUPID)
	recordJSON(f, "GET /api2/json/pve/remotes/r1/tasks/"+cephRemoteUPID+"/status", &status,
		map[string]any{"status": "stopped", "exitstatus": "OK"})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephFlagsUpdateCmd(),
		"flags-update", "fsid-1234", "--pause"))
	require.Equal(t, http.MethodGet, status.method)
	require.Contains(t, buf.String(), "updated")
}

func TestCephFlagsUpdate_EmptyReply(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+cephClusterPath+"/flags", &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephFlagsUpdateCmd(),
		"flags-update", "fsid-1234", "--noout"))
	require.Contains(t, buf.String(), "updated")
}

func TestCephFlagsUpdate_RequiresAFlag(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephFlagsUpdateCmd(), "flags-update", "fsid-1234")
	require.ErrorContains(t, err, "pass at least one flag")
}

func TestCephOsdInOut(t *testing.T) {
	for _, verb := range []string{"in", "out"} {
		t.Run(verb, func(t *testing.T) {
			f, pc := newFakeClient(t)
			var rec recordedRequest
			recordJSON(f, "POST "+cephClusterPath+"/osd/3/"+verb, &rec, nil)

			var buf bytes.Buffer
			err := run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephOsdCmd(), "osd", verb, "fsid-1234", "3")
			require.ErrorContains(t, err, "pass --yes/-y")
			require.Empty(t, rec.method)

			require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephOsdCmd(),
				"osd", verb, "fsid-1234", "3", "--yes"))
			require.Equal(t, http.MethodPost, rec.method)
			require.Empty(t, rec.form)
			require.Contains(t, buf.String(), "marked "+verb)
		})
	}
}

// The "!" of a token user in a bare UPID does not name a remote.
func TestCephFlagsUpdate_BareUPIDOfATokenUser(t *testing.T) {
	const upid = "UPID:pve1:00000C86:0000000B:685F9A3C:cephflags::root@pam!tok:"
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+cephClusterPath+"/flags", &rec, upid)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newCephFlagsUpdateCmd(),
		"flags-update", "fsid-1234", "--noout"))
	require.Contains(t, buf.String(), upid)
}
