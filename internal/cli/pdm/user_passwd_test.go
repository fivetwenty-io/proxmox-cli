package pdm

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

const passwordPath = "/api2/json/access/password"

func TestUserPasswd_Flags(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+passwordPath, &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newUserPasswdCmd(),
		"passwd", "alice@pdm", "--password", "n3w-secret"))
	require.Equal(t, http.MethodPut, rec.method)
	require.Equal(t, "alice@pdm", rec.form.Get("userid"))
	require.Equal(t, "n3w-secret", rec.form.Get("password"))
	require.False(t, rec.form.Has("confirmation-password"))
	require.NotContains(t, buf.String(), "n3w-secret")

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newUserPasswdCmd(),
		"passwd", "alice@pdm", "--password", "n3w-secret", "--confirmation-password", "0ld-secret"))
	require.Equal(t, "0ld-secret", rec.form.Get("confirmation-password"))
}

func TestUserPasswd_ReadsFromStdin(t *testing.T) {
	for name, tc := range map[string]struct{ stdin, current string }{
		"both":     {"n3w-secret\n0ld-secret\n", "0ld-secret"},
		"new only": {"n3w-secret\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, pc := newFakeClient(t)
			var rec recordedRequest
			recordJSON(f, "PUT "+passwordPath, &rec, nil)

			cmd := newUserPasswdCmd()
			cmd.SetIn(strings.NewReader(tc.stdin))
			var buf bytes.Buffer
			require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, cmd, "passwd", "alice@pdm"))
			require.Equal(t, "n3w-secret", rec.form.Get("password"))
			require.Equal(t, tc.current, rec.form.Get("confirmation-password"))
			require.Equal(t, tc.current != "", rec.form.Has("confirmation-password"))
			require.NotContains(t, buf.String(), "secret")
		})
	}
}

func TestUserPasswd_EmptyInputFails(t *testing.T) {
	_, pc := newFakeClient(t)
	cmd := newUserPasswdCmd()
	cmd.SetIn(strings.NewReader("\n"))

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatPlain, false), &buf, cmd, "passwd", "alice@pdm")
	require.ErrorContains(t, err, "non-empty password")
}

func TestUserPasswd_ErrorTextHidesBothPasswords(t *testing.T) {
	f, pc := newFakeClient(t)
	f.HandleFunc("PUT "+passwordPath, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"bad n3w-secret and 0ld-secret"}`))
	})

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatPlain, false), &buf, newUserPasswdCmd(),
		"passwd", "alice@pdm", "--password", "n3w-secret", "--confirmation-password", "0ld-secret")
	require.ErrorContains(t, err, `change password for user "alice@pdm"`)
	require.NotContains(t, err.Error(), "n3w-secret")
	require.NotContains(t, err.Error(), "0ld-secret")
	require.NotContains(t, buf.String(), "n3w-secret")
}
