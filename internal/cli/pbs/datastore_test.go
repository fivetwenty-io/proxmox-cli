package pbs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

// Repeated endpoint paths, factored into consts so tests never repeat a raw
// string literal.
const (
	pathConfigDatastore    = "/api2/json/config/datastore"
	pathConfigDatastoreFmt = pathConfigDatastore + "/%s"
	pathAdminStatusFmt     = "/api2/json/admin/datastore/%s/status"
	pathAdminRrdFmt        = "/api2/json/admin/datastore/%s/rrd"
	pathStatusUsage        = "/api2/json/status/datastore-usage"
)

// --- ls -----------------------------------------------------------------

func TestDatastoreLs_ListsDatastoresSortedByName(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "GET "+pathConfigDatastore, &recordedRequest{}, []map[string]any{
		{"name": "store2", "path": "/mnt/store2"},
		{"name": "store1", "path": "/mnt/store1", "comment": "primary", "gc-schedule": "daily", "prune-schedule": "weekly"},
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreLsCmd(), "ls")
	require.NoError(t, err)

	out := buf.String()
	require.Contains(t, out, "store1")
	require.Contains(t, out, "store2")
	require.Contains(t, out, "/mnt/store1")
	require.Contains(t, out, "primary")
	require.Contains(t, out, "daily")
	// Retention moved to standalone prune jobs, so no current server sends a
	// prune-schedule and the table no longer keeps a column for it. An old
	// server that still sends one is not shown it here; -o json has it.
	require.NotContains(t, out, "weekly")
	require.NotContains(t, out, "PRUNE")
	// store1 must be listed before store2 (sorted by name).
	require.Less(t, strings.Index(out, "store1"), strings.Index(out, "store2"))
}

func TestDatastoreLs_JSONKeepsTheFieldsTheTableDrops(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "GET "+pathConfigDatastore, &recordedRequest{}, []map[string]any{
		{"name": "store1", "path": "/mnt/store1", "prune-schedule": "weekly"},
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatJSON, false)
	require.NoError(t, run(deps, &buf, newDatastoreLsCmd(), "ls"))

	require.Contains(t, buf.String(), "weekly",
		"the table drops the column, not the payload")
}

func TestDatastoreLs_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("GET "+pathConfigDatastore, func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreLsCmd(), "ls")
	require.Error(t, err)
}

// --- show -----------------------------------------------------------------

func TestDatastoreShow_RendersPopulatedFields(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &rec, map[string]any{
		"name":          "store1",
		"path":          "/mnt/store1",
		"comment":       "hello world",
		"keep-last":     5,
		"gc-on-unmount": true,
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreShowCmd(), "show", "store1")
	require.NoError(t, err)

	require.Equal(t, http.MethodGet, rec.method)
	require.Equal(t, fmt.Sprintf(pathConfigDatastoreFmt, "store1"), rec.path)

	out := buf.String()
	require.Contains(t, out, "hello world")
	require.Contains(t, out, "store1")
	require.Contains(t, out, "/mnt/store1")
	require.Contains(t, out, "true")
}

func TestDatastoreShow_DefaultsTable(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "GET "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &recordedRequest{}, map[string]any{
		"name": "store1", "path": "/mnt/store1",
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreShowCmd(), "show", "store1", "--defaults")
	require.NoError(t, err)

	out := buf.String()
	require.Contains(t, out, "/mnt/store1")
	require.Contains(t, out, "notification-system (default)", "notification-mode defaults to notification-system")
}

func TestDatastoreShow_DefaultsJSON(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "GET "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &recordedRequest{}, map[string]any{
		"name": "store1", "path": "/mnt/store1",
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatJSON, false)
	err := run(deps, &buf, newDatastoreShowCmd(), "show", "store1", "--defaults")
	require.NoError(t, err)
	require.Contains(t, buf.String(), `"set"`)
	require.Contains(t, buf.String(), `"defaults"`)

	var got struct {
		Set      map[string]any    `json:"set"`
		Defaults map[string]string `json:"defaults"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Equal(t, "/mnt/store1", got.Set["path"])
	require.Equal(t, "notification-system", got.Defaults["notification-mode"])
}

func TestDatastoreShow_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("GET "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusNotFound, "no such datastore")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreShowCmd(), "show", "store1")
	require.Error(t, err)
}

// --- create -----------------------------------------------------------------

func TestDatastoreCreate_RequiresPath(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreCreateCmd(), "create", "store1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--path is required")
}

func TestDatastoreCreate_SendsAllForwardedFields(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "POST "+pathConfigDatastore, &rec, nil)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreCreateCmd(), "create", "store1",
		"--path", "/mnt/store1",
		"--comment", "test store",
		"--gc-schedule", "daily",
		"--prune-schedule", "weekly",
		"--keep-last", "5",
		"--keep-daily", "7",
		"--notify", "always",
		"--verify-new",
		"--backend", "type=filesystem",
		"--max-snapshot-time-skew", "5m",
	)
	require.NoError(t, err)
	require.Equal(t, "5m", rec.form.Get("max-snapshot-time-skew"))

	require.Equal(t, http.MethodPost, rec.method)
	require.Equal(t, pathConfigDatastore, rec.path)
	require.Equal(t, "store1", rec.form.Get("name"))
	require.Equal(t, "/mnt/store1", rec.form.Get("path"))
	require.Equal(t, "test store", rec.form.Get("comment"))
	require.Equal(t, "daily", rec.form.Get("gc-schedule"))
	require.Equal(t, "weekly", rec.form.Get("prune-schedule"))
	require.Equal(t, "5", rec.form.Get("keep-last"))
	require.Equal(t, "7", rec.form.Get("keep-daily"))
	require.Equal(t, "always", rec.form.Get("notify"))
	require.Equal(t, "1", rec.form.Get("verify-new"))
	require.Equal(t, "type=filesystem", rec.form.Get("backend"))
	require.Contains(t, buf.String(), `Datastore "store1" created.`)
}

func TestDatastoreCreate_OmitsUnsetOptionalFlags(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "POST "+pathConfigDatastore, &rec, nil)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreCreateCmd(), "create", "store1", "--path", "/mnt/store1")
	require.NoError(t, err)

	require.Empty(t, rec.form.Get("comment"))
	require.Empty(t, rec.form.Get("gc-schedule"))
	require.Empty(t, rec.form.Get("keep-last"))
	require.False(t, rec.form.Has("max-snapshot-time-skew"))
}

func TestDatastoreCreate_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("POST "+pathConfigDatastore, func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusBadRequest, "invalid path")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreCreateCmd(), "create", "store1", "--path", "/mnt/store1")
	require.Error(t, err)
}

// --- update -----------------------------------------------------------------

func TestDatastoreUpdate_SendsChangedFieldsAndDelete(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &rec, nil)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUpdateCmd(), "update", "store1",
		"--comment", "updated",
		"--keep-weekly", "3",
		"--max-snapshot-time-skew", "30s",
		"--delete", "gc-schedule",
		"--delete", "notify",
		"--digest", "abc123",
	)
	require.NoError(t, err)

	require.Equal(t, http.MethodPut, rec.method)
	require.Equal(t, fmt.Sprintf(pathConfigDatastoreFmt, "store1"), rec.path)
	require.Equal(t, "updated", rec.form.Get("comment"))
	require.Equal(t, "3", rec.form.Get("keep-weekly"))
	require.Equal(t, "30s", rec.form.Get("max-snapshot-time-skew"))
	require.Equal(t, []string{"gc-schedule", "notify"}, rec.form["delete"])
	require.Equal(t, "abc123", rec.form.Get("digest"))
	require.Contains(t, buf.String(), `Datastore "store1" updated.`)
}

func TestDatastoreUpdate_RequiresAtLeastOneFlag(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUpdateCmd(), "update", "store1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no changes requested")
}

func TestDatastoreUpdate_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("PUT "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUpdateCmd(), "update", "store1", "--comment", "x")
	require.Error(t, err)
}

// A current PBS rejects the retired per-datastore retention parameters with a
// terse message that names neither what replaced them nor how to set retention
// now. Both create and update translate it into the prune-job command.
func TestDatastore_RetiredPruneSettingsHint(t *testing.T) {
	const retired = "parameter verification failed - 'keep-last': " +
		"datastore prune settings have been replaced by prune jobs"

	t.Run("create", func(t *testing.T) {
		f, pc := newFakeClient(t)
		f.HandleFunc("POST "+pathConfigDatastore, func(w http.ResponseWriter, _ *http.Request) {
			testhelper.WriteError(w, http.StatusBadRequest, retired)
		})

		var buf bytes.Buffer
		deps := depsFor(t, pc, output.FormatTable, false)
		err := run(deps, &buf, newDatastoreCreateCmd(), "create", "store1",
			"--path", "/mnt/store1", "--keep-last", "1")
		require.Error(t, err)
		require.Contains(t, err.Error(), "pmx pbs prune job add")
		require.Contains(t, err.Error(), "replaced by prune jobs")
	})

	t.Run("update", func(t *testing.T) {
		f, pc := newFakeClient(t)
		f.HandleFunc("PUT "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"),
			func(w http.ResponseWriter, _ *http.Request) {
				testhelper.WriteError(w, http.StatusBadRequest, retired)
			})

		var buf bytes.Buffer
		deps := depsFor(t, pc, output.FormatTable, false)
		err := run(deps, &buf, newDatastoreUpdateCmd(), "update", "store1", "--keep-last", "1")
		require.Error(t, err)
		require.Contains(t, err.Error(), "pmx pbs prune job add")
	})
}

// Any other failure keeps its plain wrapping — the hint must not leak onto
// errors that have nothing to do with retention.
func TestDatastore_OtherErrorsCarryNoPruneHint(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("PUT "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"),
		func(w http.ResponseWriter, _ *http.Request) {
			testhelper.WriteError(w, http.StatusInternalServerError, "boom")
		})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUpdateCmd(), "update", "store1", "--comment", "x")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "prune job add")
	require.Contains(t, err.Error(), `update datastore "store1"`)
}

// The retired flags stay bound (older servers still honour them) but their help
// has to say so, or the only signal is a server-side rejection.
func TestDatastore_RetiredPruneFlagsCarryHelpNote(t *testing.T) {
	for _, newCmd := range []func() *cobra.Command{newDatastoreCreateCmd, newDatastoreUpdateCmd} {
		cmd := newCmd()
		for _, name := range legacyPruneFlags {
			flag := cmd.Flags().Lookup(name)
			require.NotNil(t, flag, "%s: flag %s is not bound", cmd.Name(), name)
			require.Contains(t, flag.Usage, "pmx pbs prune job add",
				"%s: flag %s has no replacement note", cmd.Name(), name)
		}
	}
}

// pflag treats the first back-quoted word in a usage string as the flag's value
// placeholder, so a command back-quoted in the note once rendered
// "--keep-daily pmx pbs prune job add" in the type column. The rendered help
// has to show the real type and keep the note text in the description.
func TestDatastore_RetiredPruneFlagsRenderTheirTypeInHelp(t *testing.T) {
	for _, newCmd := range []func() *cobra.Command{newDatastoreCreateCmd, newDatastoreUpdateCmd} {
		cmd := newCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--help"})
		require.NoError(t, cmd.Execute())
		help := buf.String()

		for _, name := range legacyPruneFlags {
			var line string
			for l := range strings.SplitSeq(help, "\n") {
				if strings.HasPrefix(strings.TrimSpace(l), "--"+name+" ") {
					line = l
					break
				}
			}
			require.NotEmpty(t, line, "%s: --%s is missing from the help", cmd.Name(), name)
			if name == "prune-schedule" {
				require.Contains(t, line, "--prune-schedule string", "%s: %q", cmd.Name(), line)
			} else {
				require.Contains(t, line, "--"+name+" int", "%s: %q", cmd.Name(), line)
			}
			require.Contains(t, line, "'pmx pbs prune job add'", "%s: %q", cmd.Name(), line)
			require.NotContains(t, line, "`", "%s: %q", cmd.Name(), line)
		}
	}
}

// --- delete -----------------------------------------------------------------

func TestDatastoreDelete_BlocksUntilComplete(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "DELETE "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &rec, validUPID)
	handleTaskStatus(f, validUPID)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreDeleteCmd(), "delete", "store1", "--destroy-data", "--yes")
	require.NoError(t, err)

	require.Equal(t, http.MethodDelete, rec.method)
	require.Equal(t, fmt.Sprintf(pathConfigDatastoreFmt, "store1"), rec.path)
	// DELETE requests carry their parameters on the query string, not the form body.
	require.Equal(t, "1", rec.query.Get("destroy-data"))
	require.Contains(t, buf.String(), `Datastore "store1" deleted.`)
}

func TestDatastoreDelete_AsyncReturnsUPID(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "DELETE "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &recordedRequest{}, validUPID)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, true)
	err := run(deps, &buf, newDatastoreDeleteCmd(), "delete", "store1", "--yes")
	require.NoError(t, err)
	require.Contains(t, buf.String(), validUPID)
	require.NotContains(t, buf.String(), "deleted.")
}

func TestDatastoreDelete_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("DELETE "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreDeleteCmd(), "delete", "store1", "--yes")
	require.Error(t, err)
}

func TestDatastoreDelete_WithoutConfirmation(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "DELETE "+fmt.Sprintf(pathConfigDatastoreFmt, "store1"), &rec, validUPID)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreDeleteCmd(), "delete", "store1")
	require.Error(t, err)
	require.ErrorContains(t, err, "without confirmation")
	require.Empty(t, rec.method, "no request must be issued without --yes")
}

// --- status -----------------------------------------------------------------

func TestDatastoreStatus_RendersUsageFields(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+fmt.Sprintf(pathAdminStatusFmt, "store1"), &rec, map[string]any{
		"avail":        1000,
		"total":        2000,
		"used":         1000,
		"backend-type": "filesystem",
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreStatusCmd(), "status", "store1", "--verbose")
	require.NoError(t, err)

	require.Equal(t, http.MethodGet, rec.method)
	require.Equal(t, fmt.Sprintf(pathAdminStatusFmt, "store1"), rec.path)
	require.Equal(t, "1", rec.query.Get("verbose"))

	out := buf.String()
	require.Contains(t, out, "2000")
	require.Contains(t, out, "filesystem")
}

func TestDatastoreStatus_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("GET "+fmt.Sprintf(pathAdminStatusFmt, "store1"), func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreStatusCmd(), "status", "store1")
	require.Error(t, err)
}

// --- usage -----------------------------------------------------------------

func TestDatastoreUsage_ListsEntriesSortedByStore(t *testing.T) {
	f, pc := newFakeClient(t)
	recordJSON(f, "GET "+pathStatusUsage, &recordedRequest{}, []map[string]any{
		{"store": "store2", "backend-type": "filesystem", "mount-status": "mounted", "total": 100, "used": 50, "avail": 50},
		{"store": "store1", "backend-type": "s3", "mount-status": "mounted", "error": "disk full"},
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUsageCmd(), "usage")
	require.NoError(t, err)

	out := buf.String()
	require.Contains(t, out, "store1")
	require.Contains(t, out, "store2")
	require.Contains(t, out, "disk full")
	require.Contains(t, out, "s3")
	require.Less(t, strings.Index(out, "store1"), strings.Index(out, "store2"))
}

func TestDatastoreUsage_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("GET "+pathStatusUsage, func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreUsageCmd(), "usage")
	require.Error(t, err)
}

// --- rrd -----------------------------------------------------------------

func TestDatastoreRrd_RendersRawData(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+fmt.Sprintf(pathAdminRrdFmt, "store1"), &rec, []map[string]any{
		{"time": 1700000000, "total": 1000, "used": 500},
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatJSON, false)
	err := run(deps, &buf, newDatastoreRrdCmd(), "rrd", "store1", "--timeframe", "hour", "--cf", "MAX")
	require.NoError(t, err)

	require.Equal(t, http.MethodGet, rec.method)
	require.Equal(t, fmt.Sprintf(pathAdminRrdFmt, "store1"), rec.path)
	require.Equal(t, "hour", rec.query.Get("timeframe"))
	require.Equal(t, "MAX", rec.query.Get("cf"))

	out := buf.String()
	require.Contains(t, out, "1700000000")
	require.Contains(t, out, "500")
}

func TestDatastoreRrd_RequiresTimeframeFlag(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreRrdCmd(), "rrd", "store1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "timeframe")
}

func TestDatastoreRrd_RejectsInvalidTimeframe(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreRrdCmd(), "rrd", "store1", "--timeframe", "fortnight")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--timeframe must be one of")
}

func TestDatastoreRrd_RejectsInvalidCf(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreRrdCmd(), "rrd", "store1", "--timeframe", "hour", "--cf", "MEDIAN")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--cf must be one of")
}

func TestDatastoreRrd_ServerError(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("GET "+fmt.Sprintf(pathAdminRrdFmt, "store1"), func(w http.ResponseWriter, _ *http.Request) {
		testhelper.WriteError(w, http.StatusInternalServerError, "boom")
	})

	var buf bytes.Buffer
	deps := depsFor(t, pc, output.FormatTable, false)
	err := run(deps, &buf, newDatastoreRrdCmd(), "rrd", "store1", "--timeframe", "hour")
	require.Error(t, err)
}

// --- command tree -----------------------------------------------------------------

func TestNewDatastoreCmd_RegistersAllVerbs(t *testing.T) {
	cmd := newDatastoreCmd()
	names := make(map[string]bool)
	for _, c := range cmd.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"ls", "show", "create", "update", "delete", "status", "usage", "rrd"} {
		require.True(t, names[want], "datastore command must expose a %q sub-command", want)
	}
}

// TestDatastoreStatus_VerboseEmptyDatastoreShowsZeroCounts asserts that a new,
// empty datastore's null per-type counts render as 0 in the table while the
// JSON output stays exactly the API document.
func TestDatastoreStatus_VerboseEmptyDatastoreShowsZeroCounts(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleJSON("GET "+fmt.Sprintf(pathAdminStatusFmt, "store1"), map[string]any{
		"avail": 1000, "total": 2000, "used": 1000, "backend-type": "filesystem",
		"counts": map[string]any{
			"ct":   nil,
			"host": map[string]any{"groups": nil, "snapshots": nil},
			"vm":   map[string]any{"groups": 2, "snapshots": 5},
		},
	})

	var table bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatTable, false), &table,
		newDatastoreStatusCmd(), "status", "store1", "--verbose"))
	require.NotContains(t, table.String(), "null")
	require.Contains(t, table.String(),
		`{"ct":{"groups":0,"snapshots":0},"host":{"groups":0,"snapshots":0},"vm":{"groups":2,"snapshots":5}}`)

	var js bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatJSON, false), &js,
		newDatastoreStatusCmd(), "status", "store1", "--verbose"))

	var got map[string]any
	require.NoError(t, json.Unmarshal(js.Bytes(), &got))
	counts, ok := got["counts"].(map[string]any)
	require.True(t, ok, "counts must stay an object in JSON output")
	require.Contains(t, counts, "ct")
	require.Nil(t, counts["ct"], "JSON output is the raw API document, nulls included")
}
