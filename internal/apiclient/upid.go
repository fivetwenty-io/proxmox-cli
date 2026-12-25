package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/api/tasks"
)

// ErrNoTask reports a response that carries no task handle: the server answered
// with a null or empty UPID because it did the work synchronously.
//
// Some endpoints are asynchronous on one product and synchronous on another —
// removing a directory-backed datastore mount is a background task on Proxmox
// VE and immediate on Proxmox Backup Server — so a caller that waits on a task
// has to be able to tell "no task to wait for" apart from a malformed response.
var ErrNoTask = errors.New("response carries no task handle (the server completed it synchronously)")

// UPIDFromRaw extracts a UPID string from a json.RawMessage.
//
// All async PVE responses (DeleteQemu, CreateQemuStatusStart, etc.) are typed
// as json.RawMessage aliases whose underlying data is a JSON-encoded string, for
// example: `"UPID:pve:000A1B2C:..."`. This helper unmarshals the message to a
// plain string and validates that it is a well-formed UPID (every PVE UPID
// begins with the "UPID:" prefix). Callers that classify a response as async vs
// sync — e.g. disk resize and SDN apply — rely on this rejecting a non-UPID
// body rather than mistaking it for a task handle.
func UPIDFromRaw(raw json.RawMessage) (string, error) {
	upid, err := taskStringFromRaw(raw)
	if err != nil {
		return "", err
	}

	if !strings.HasPrefix(upid, "UPID:") {
		return "", fmt.Errorf("decode UPID: %q is not a UPID", upid)
	}

	return upid, nil
}

// RemoteUPIDFromRaw extracts the task handle from the response of a Proxmox
// Datacenter Manager verb that proxies a task running on a managed remote.
//
// PDM does not hand back a bare UPID for those tasks. It prefixes the UPID with
// the remote that owns it and, on current releases, the remote's product, so
// the handle reads `pve:<remote>!UPID:...` (or `<remote>!UPID:...` on older
// releases). A plain `UPID:...` is accepted too, so one decoder serves every
// release. The handle is returned exactly as the server sent it, because PDM's
// remote-task endpoints address tasks by that same form.
//
// An empty response reports ErrNoTask, as UPIDFromRaw does. Anything whose
// remainder after the remote prefix is not a UPID is rejected, so a response
// that carries no task handle is still never mistaken for one.
func RemoteUPIDFromRaw(raw json.RawMessage) (string, error) {
	handle, err := taskStringFromRaw(raw)
	if err != nil {
		return "", err
	}

	if strings.HasPrefix(handle, "UPID:") {
		return handle, nil
	}

	prefix, rest, found := strings.Cut(handle, "!UPID:")
	if !found || prefix == "" || strings.ContainsAny(prefix, " \t\r\n") || rest == "" {
		return "", fmt.Errorf("decode UPID: %q is not a UPID or a remote UPID", handle)
	}

	// The prefix is `<remote>` or `<product>:<remote>`; neither part may be empty.
	if slices.Contains(strings.Split(prefix, ":"), "") {
		return "", fmt.Errorf("decode UPID: %q is not a UPID or a remote UPID", handle)
	}

	return handle, nil
}

// taskStringFromRaw unmarshals a task-handle response to its string, reporting
// an empty string as ErrNoTask. Callers validate the shape of the string.
func taskStringFromRaw(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("decode UPID: empty raw message")
	}

	var handle string
	if err := json.Unmarshal(raw, &handle); err != nil {
		return "", fmt.Errorf("decode UPID: %w", err)
	}

	if handle == "" {
		return "", ErrNoTask
	}

	return handle, nil
}

// WaitTask blocks until the Proxmox task identified by upid reaches a terminal
// state, delegating to ac.Tasks.WaitForUPID. A nil opts is accepted and means
// "use the operator's --wait-timeout", which is unbounded by default.
//
// On success it returns nil; on task failure or context cancellation it returns
// a descriptive error. A task that completed with warnings returns nil — the
// task did finish — but reports the warning via taskWarned.
func WaitTask(ctx context.Context, ac *APIClient, upid string, opts *tasks.WaitOptions) error {
	opts = waitOptionsOrDefault(opts)

	status, err := ac.Tasks.WaitForUPID(ctx, upid, opts)
	if err != nil {
		return fmt.Errorf("wait task %s: %w", upid, err)
	}

	// WaitForUPID only returns a non-error status for OK or warning exits;
	// guard against a nil status defensively.
	if status == nil {
		return fmt.Errorf("wait task %s: nil status returned", upid)
	}

	return taskWarned(status)
}

// warningsAreErrors selects what a "WARNINGS: N" task means to the exit code.
// It is process-wide state set once from the root command's flag/config
// resolution, for the same reason the warning itself goes straight to stderr:
// the alternative is threading a policy value through 33 call sites that
// otherwise have no interest in it.
var warningsAreErrors atomic.Bool

// SetWarningsAsErrors selects whether a task that finished with warnings is
// reported as a failure. It is called once, from the root command, before any
// task runs.
//
// The default (false) is the historical behaviour: the warning is printed and
// the command still exits 0. Whether a warning constitutes failure is a
// judgement about the operator's own tolerances — a vzdump that skipped one
// unreachable guest is routine for some fleets and an incident for others —
// and scripts already branch on the current codes, so it is opt-in rather
// than a changed default.
func SetWarningsAsErrors(v bool) { warningsAreErrors.Store(v) }

// WarningsAsErrorsEnabled reports the policy currently in effect. It exists so
// the root command's flag/env/config resolution can be asserted end to end
// without running a real task.
func WarningsAsErrorsEnabled() bool { return warningsAreErrors.Load() }

// TaskWarnedError reports a task that reached a terminal state with a
// "WARNINGS: N" exit status while --warnings-as-errors was in effect. The task
// itself completed: the work it did is done, and this error describes the
// outcome rather than an aborted operation.
type TaskWarnedError struct {
	// UPID identifies the task on the server, so the full log is one
	// `pmx pve task log <upid>` away.
	UPID string
	// ExitStatus is the server's verbatim terminal status, e.g. "WARNINGS: 2".
	ExitStatus string
}

func (e *TaskWarnedError) Error() string {
	return fmt.Sprintf("task %s finished with %q", e.UPID, e.ExitStatus)
}

// WarnTask reports a finished task that ended with warnings, in the same way as
// the waits in this package. It is for callers that poll a task themselves,
// such as one that runs on a remote of a Datacenter Manager.
func WarnTask(upid, exitStatus string) error {
	return taskWarned(&tasks.Status{UpID: upid, ExitStatus: exitStatus, Warned: true})
}

// taskWarned reports a task that reached a terminal state with a
// "WARNINGS: N" exit status.
//
// The SDK returns such a task as a success with Status.Warned set, and all
// three wait helpers discarded that flag, so a vzdump that skipped a guest
// printed "Backup completed" and exited 0 with nothing anywhere saying
// otherwise. The warning now always reaches stderr; it additionally becomes an
// error when the operator opted in via SetWarningsAsErrors.
//
// Writing to stderr from here rather than threading a writer through 33 call
// sites follows internal/config's existing inline-secret warning.
func taskWarned(status *tasks.Status) error {
	if status == nil || !status.Warned {
		return nil
	}
	fmt.Fprintf(os.Stderr, "WARN: task %s finished with %q\n", status.UpID, status.ExitStatus)

	if warningsAreErrors.Load() {
		return &TaskWarnedError{UPID: status.UpID, ExitStatus: status.ExitStatus}
	}
	return nil
}
