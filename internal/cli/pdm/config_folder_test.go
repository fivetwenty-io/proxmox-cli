package pdm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/testhelper"
)

const foldersPath = "/api2/json/config/folders"

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestConfigFolderLs_RendersSortedAndSendsNothing(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+foldersPath, &rec, []map[string]any{
		{"folder": "prod/eu", "comment": "Frankfurt"},
		{"folder": "prod", "ancestor-only": true},
	})

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(), "folder", "ls"))
	require.Equal(t, http.MethodGet, rec.method)
	require.Empty(t, rec.query)
	out := buf.String()
	require.Contains(t, out, "Frankfurt")
	require.Less(t, bytes.Index(buf.Bytes(), []byte("prod ")), bytes.Index(buf.Bytes(), []byte("prod/eu")))
}

func TestConfigFolderLs_SendsFolderAndToleratesEmpty(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+foldersPath, &rec, nil)

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatJSON, false), &buf, newConfigFolderCmd(), "folder", "ls", "--folder", "prod")
	require.NoError(t, err)
	require.Equal(t, "prod", rec.query.Get("folder"))
	require.JSONEq(t, "[]", buf.String())
}

func TestConfigFolderAdd_SendsOnlySetFlags(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "POST "+foldersPath, &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(), "folder", "add", "prod/eu"))
	require.Equal(t, "prod/eu", rec.form.Get("folder"))
	require.Len(t, rec.form, 1)
	require.Contains(t, buf.String(), `Folder "prod/eu" created.`)

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "add", "lab", "--comment", "Lab", "--digest", "abc"))
	require.Equal(t, "Lab", rec.form.Get("comment"))
	require.Equal(t, "abc", rec.form.Get("digest"))
}

func TestConfigFolderUpdate_SendsOnlySetFlags(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "PUT "+foldersPath, &rec, nil)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "update", "prod", "--remote", "a", "--remote", "b"))
	require.Equal(t, http.MethodPut, rec.method)
	require.Equal(t, "prod", rec.form.Get("folder"))
	require.Equal(t, []string{"a", "b"}, rec.form["remotes"])
	require.Len(t, rec.form, 2)

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "update", "prod", "--comment", "x", "--delete", "comment", "--digest", "d",
		"--acl-digest", "a", "--remotes-digest", "r"))
	require.Equal(t, "x", rec.form.Get("comment"))
	require.Equal(t, []string{"comment"}, rec.form["delete"])
	require.Equal(t, "d", rec.form.Get("digest"))
	require.Equal(t, "a", rec.form.Get("acl-digest"))
	require.Equal(t, "r", rec.form.Get("remotes-digest"))
}

func TestConfigFolderUpdate_RequiresAChange(t *testing.T) {
	_, pc := newFakeClient(t)

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "update", "prod", "--digest", "d")
	require.ErrorContains(t, err, "no changes requested")
}

func TestConfigFolderDelete_ConfirmsAndSends(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "DELETE "+foldersPath, &rec, nil)

	var buf bytes.Buffer
	err := run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(), "folder", "delete", "prod")
	require.ErrorContains(t, err, "pass --yes/-y")
	require.Empty(t, rec.method)

	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "delete", "prod", "--yes"))
	require.Equal(t, http.MethodDelete, rec.method)
	require.Equal(t, "prod", rec.query.Get("folder"))
	require.False(t, rec.query.Has("digest"))
}

func TestConfigFolderNotesShow_RendersTextAndEmpty(t *testing.T) {
	f, pc := newFakeClient(t)
	var rec recordedRequest
	recordJSON(f, "GET "+foldersPath+"/notes", &rec, "# Prod\n<b>&")

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "notes", "show", "prod"))
	require.Equal(t, "prod", rec.query.Get("folder"))
	require.Contains(t, buf.String(), "# Prod")

	f2, pc2 := newFakeClient(t)
	recordJSON(f2, "GET "+foldersPath+"/notes", &rec, nil)
	buf.Reset()
	require.NoError(t, run(depsFor(t, pc2, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "notes", "show", "prod"))
	require.Contains(t, buf.String(), "No notes are set")
}

func TestConfigFolderNotesUpdate_SendsDigestOfCurrentText(t *testing.T) {
	for name, tc := range map[string]struct {
		current any
		digest  string
	}{
		"text":  {"old <notes> & more\n", sha256Hex("old <notes> & more\n")},
		"empty": {"", sha256Hex("")},
		"unset": {nil, sha256Hex("")},
	} {
		t.Run(name, func(t *testing.T) {
			f, pc := newFakeClient(t)
			var get, put recordedRequest
			recordJSON(f, "GET "+foldersPath+"/notes", &get, tc.current)
			recordJSON(f, "PUT "+foldersPath+"/notes", &put, nil)

			var buf bytes.Buffer
			require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
				"folder", "notes", "update", "prod", "--notes", "new"))
			require.Equal(t, "prod", get.query.Get("folder"))
			require.Equal(t, tc.digest, put.form.Get("digest"))
			require.Equal(t, "new", put.form.Get("notes"))
			require.Equal(t, "prod", put.form.Get("folder"))
		})
	}
}

func TestConfigFolderNotesUpdate_ExplicitDigestSkipsRead(t *testing.T) {
	f, pc := newFakeClient(t)
	var put recordedRequest
	f.HandleFunc("GET "+foldersPath+"/notes", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("notes must not be read when --digest is given")
		testhelper.WriteData(w, "")
	})
	recordJSON(f, "PUT "+foldersPath+"/notes", &put, nil)

	var buf bytes.Buffer
	require.NoError(t, run(depsFor(t, pc, output.FormatPlain, false), &buf, newConfigFolderCmd(),
		"folder", "notes", "update", "prod", "--notes", "", "--digest", "mine"))
	require.Equal(t, "mine", put.form.Get("digest"))
	require.True(t, put.form.Has("notes"))
}
