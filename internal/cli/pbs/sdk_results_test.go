package pbs

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// taskVerb is a verb whose endpoint answers with the UPID of the task it started.
type taskVerb struct {
	name    string
	pattern string
	cmd     func() *cobra.Command
	args    []string
	done    string
}

func newTaskVerbs() []taskVerb {
	const api = "/api2/json"

	return []taskVerb{
		{
			"acme account add", "POST " + api + "/config/acme/account", newAcmeCmd,
			[]string{"acme", "account", "add", "acct", "--contact", "a@example.com"}, `ACME account "acct" registered.`,
		},
		{
			"acme account update", "PUT " + api + "/config/acme/account/acct", newAcmeCmd,
			[]string{"acme", "account", "update", "acct", "--contact", "a@example.com"}, `ACME account "acct" updated.`,
		},
		{
			"acme account delete", "DELETE " + api + "/config/acme/account/acct", newAcmeCmd,
			[]string{"acme", "account", "delete", "acct", "--yes"}, `ACME account "acct" deactivated.`,
		},
		{
			"datastore create", "POST " + api + "/config/datastore", newDatastoreCmd,
			[]string{"datastore", "create", "tank", "--path", "/mnt/tank"}, `Datastore "tank" created.`,
		},
		{
			"node network apply", "PUT " + nodeAPIBase + "/network", newNodeCmd,
			[]string{"node", "network", "apply"}, "reloaded.",
		},
		{
			"prune job run", "POST " + api + "/admin/prune/job1/run", newPruneCmd,
			[]string{"prune", "job", "run", "job1", "--yes"}, `Prune job "job1" finished.`,
		},
		{
			"verify job run", "POST " + api + "/admin/verify/job1/run", newVerifyCmd,
			[]string{"verify", "job", "run", "job1"}, `Verify job "job1" finished.`,
		},
	}
}

func TestTaskVerbs_WaitPrintUPIDOrFinishWithoutATask(t *testing.T) {
	for _, v := range newTaskVerbs() {
		t.Run(v.name, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				reply any
				async bool
				want  string
			}{
				{"waits", validUPID, false, v.done},
				{"async", validUPID, true, validUPID},
				{"null", nil, false, v.done},
				{"null async", nil, true, v.done},
				{"empty", "", false, v.done},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f, pc := newFakeClient(t)
					waited := false
					f.HandleFunc("GET /api2/json/nodes/pbs1/tasks/"+validUPID+"/status",
						func(w http.ResponseWriter, _ *http.Request) {
							waited = true
							_, _ = w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"OK"}}`))
						})
					recordJSON(f, v.pattern, new(recordedRequest), tc.reply)

					var buf bytes.Buffer
					err := run(depsFor(t, pc, output.FormatTable, tc.async), &buf, v.cmd(), v.args...)
					require.NoError(t, err)
					require.Contains(t, buf.String(), tc.want)
					require.Equal(t, tc.name == "waits", waited)
				})
			}
		})
	}
}

// secretKey stands in for the Base64 key material PBS returns on creation.
const secretKey = "c2VjcmV0LWtleS1tYXRlcmlhbA=="

func addEncKey(t *testing.T, format output.Format, args ...string) string {
	t.Helper()
	f, pc := newFakeClient(t)
	recordJSON(f, "POST "+encKeyConfigPath, new(recordedRequest), map[string]any{
		"created": "2026-12-01T00:00:00Z", "modified": "2026-12-01T00:00:00Z",
		"data": secretKey, "fingerprint": "aa:bb:cc", "kdf": nil,
	})

	var buf bytes.Buffer
	err := run(depsFor(t, pc, format, false), &buf, newEncryptionKeyCmd(),
		append([]string{"encryption-key", "add", encKeyId}, args...)...)
	require.NoError(t, err)

	return buf.String()
}

func TestEncKeyAdd_ShowsGeneratedKeyOnce(t *testing.T) {
	table := addEncKey(t, output.FormatTable)
	require.Contains(t, table, encKeyId)
	require.Contains(t, table, "aa:bb:cc")
	require.Contains(t, table, secretKey)

	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(addEncKey(t, output.FormatJSON)), &doc))
	require.Equal(t, secretKey, doc["data"])
	require.Equal(t, "aa:bb:cc", doc["fingerprint"])
}

func TestEncKeyAdd_DoesNotEchoASuppliedKey(t *testing.T) {
	for _, format := range []output.Format{output.FormatTable, output.FormatJSON, output.FormatYAML} {
		out := addEncKey(t, format, "--key", secretKey)
		require.Contains(t, out, "aa:bb:cc")
		require.NotContains(t, out, secretKey)
	}
}
