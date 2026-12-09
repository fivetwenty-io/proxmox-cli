package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// resolveRawConfig writes body as config.yml in dir, loads it, and resolves
// its lab set. Lab files go under dir/labs.d through writeLabFileRaw, so body
// should set labs_dir: labs.d to pick them up.
func resolveRawConfig(t *testing.T, dir, body string) *config.LabSet {
	t.Helper()
	path := filepath.Join(dir, "config.yml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	set, err := config.ResolveLabSet(cfg, path)
	require.NoError(t, err)
	return set
}

func TestResolveLabSet_ScalarNameInLabFile_IsKeptOverFilenameStem(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"2024", "2024"},
		// The decoder normalizes a number the way it reads it, and the lab
		// keeps that name, as it did before lab files were isolated.
		{"007", "7"},
		{"0x1f", "31"},
		{"true", "true"},
		{"1.50", "1.5"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			dir := t.TempDir()
			writeLabFileRaw(t, dir, "stem.yaml", "name: "+tc.raw+"\nmode: nested\n")
			set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

			require.Contains(t, set.Valid, tc.want, "valid: %v errors: %v", set.Valid, set.Errors)
			require.Equal(t, tc.want, set.Valid[tc.want].Name)
			require.NotContains(t, set.Errors, "stem")
		})
	}
}

func TestResolveLabSet_ScalarNameInUndecodableLabFile_FilesErrorUnderThatName(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"2024", "2024"},
		{"true", "true"},
		{"1.50", "1.5"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			dir := t.TempDir()
			path := writeLabFileRaw(t, dir, "stem.yaml", "name: "+tc.raw+"\nmode: nested\nnot_a_lab_key: 1\n")
			set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

			require.Contains(t, set.Errors, tc.want, "errors: %v", set.Errors)
			require.NotContains(t, set.Errors, "stem")
			require.Equal(t, []config.UnparsedLabFile{{Name: tc.want, Path: path}}, set.Unparsed)
		})
	}
}

func TestLoad_ScalarNameOnUndecodableInlineLab_FilesErrorUnderThatName(t *testing.T) {
	dir := t.TempDir()
	set := resolveRawConfig(t, dir, "labs:\n  key:\n    name: 2024\n    topology: 3\n")

	require.Contains(t, set.Errors, "2024", "errors: %v", set.Errors)
	require.NotContains(t, set.Errors, "key")
	require.Equal(t,
		[]config.UnparsedLabFile{{Name: "2024", Path: "config.yml (inline)", Inline: true, Key: "key"}}, set.Unparsed)
}

func TestResolveLabSet_UnparsedStemDoesNotBlockHealthyLabOfThatName(t *testing.T) {
	dir := t.TempDir()
	// alpha.yaml cannot be parsed and names no lab, so its stem is the only
	// name it has. zeta.yaml really is the lab "alpha".
	broken := writeLabFileRaw(t, dir, "alpha.yaml", "mode: nested\n  topology: [\n")
	writeLabFileRaw(t, dir, "zeta.yaml", "name: alpha\nmode: nested\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

	require.Contains(t, set.Valid, "alpha", "errors: %v", set.Errors)
	require.NotContains(t, set.Errors, "alpha")
	require.NotContains(t, set.Invalid, "alpha")

	// The broken file is still reported, under a name no lab can have.
	require.Len(t, set.Unparsed, 1)
	require.Equal(t, broken, set.Unparsed[0].Path)
	require.Equal(t, "alpha (unparsed file)", set.Unparsed[0].Name)
	labErr, ok := set.Errors["alpha (unparsed file)"]
	require.True(t, ok, "errors: %v", set.Errors)
	require.Equal(t, []string{broken}, labErr.Sources)
	require.NotContains(t, labErr.Error(), "duplicate")
}

func TestLabProvenance_UnparsedStemDoesNotHideHealthyLab(t *testing.T) {
	dir := t.TempDir()
	writeLabFileRaw(t, dir, "alpha.yaml", "mode: nested\n  topology: [\n")
	healthy := writeLabFileRaw(t, dir, "zeta.yaml", "name: alpha\nmode: nested\n")
	path := filepath.Join(dir, "config.yml")
	require.NoError(t, os.WriteFile(path, []byte("labs_dir: labs.d\n"), 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)

	got, err := config.LabProvenance(cfg, path, "alpha")
	require.NoError(t, err)
	require.Equal(t, healthy, got)
}

func TestResolveLabSet_UnparsedFileNamedByLineFallback_CollisionIsARealDuplicate(t *testing.T) {
	dir := t.TempDir()
	broken := writeLabFileRaw(t, dir, "one.yaml", "name: \"shared\"\nmode: nested\n  topology: [\n")
	healthy := writeLabFileRaw(t, dir, "two.yaml", "name: shared\nmode: nested\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

	labErr, ok := set.Errors["shared"]
	require.True(t, ok, "errors: %v", set.Errors)
	require.Equal(t, []string{broken, healthy}, labErr.Sources)
	require.Contains(t, labErr.Error(), `duplicate lab "shared"`)
	require.NotContains(t, set.Valid, "shared")
	require.Equal(t, []config.UnparsedLabFile{{Name: "shared", Path: broken}}, set.Unparsed)
}

func TestResolveLabSet_NameRecoveredFromUnparsableYAML(t *testing.T) {
	for name, line := range map[string]string{
		"plain":      "name: recovered\n",
		"double":     "name: \"recovered\"\n",
		"single":     "name: 'recovered'\n",
		"commented":  "name: recovered # the lab\n",
		"extraSpace": "name:    recovered\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeLabFileRaw(t, dir, "stem.yaml", line+"mode: [nested\n")
			set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

			require.Contains(t, set.Errors, "recovered", "errors: %v", set.Errors)
			require.NotContains(t, set.Errors, "stem")
		})
	}
}

func TestResolveLabSet_NameLineOnlyCountsAtTopLevel(t *testing.T) {
	dir := t.TempDir()
	writeLabFileRaw(t, dir, "stem.yaml", "mode: [nested\nnetwork:\n  name: nested-key\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

	require.Contains(t, set.Errors, "stem")
	require.NotContains(t, set.Errors, "nested-key")
}

func TestLoad_InlineLabErrorQuotesNoNeighboringConfigLines(t *testing.T) {
	dir := t.TempDir()
	set := resolveRawConfig(t, dir,
		"default_user_password: SUPERSECRET-PW\ncontexts:\n  home:\n    token: SECRET-TOKEN\n"+
			"labs:\n  bad:\n    topology: 3\n  other:\n    mode: nested\n")

	labErr, ok := set.Errors["bad"]
	require.True(t, ok, "errors: %v", set.Errors)
	msg := labErr.Error()
	assert.NotContains(t, msg, "SUPERSECRET-PW")
	assert.NotContains(t, msg, "SECRET-TOKEN")
	assert.NotContains(t, msg, "mode: nested")
	assert.Contains(t, msg, "where mapping is expected", "the cause stays")
	assert.Regexp(t, `\[\d+:\d+\]`, msg, "the line and column stay")
}

func TestResolveLabSet_LabFileErrorKeepsItsSourceSnippet(t *testing.T) {
	dir := t.TempDir()
	writeLabFileRaw(t, dir, "typo.yaml", "name: typo\nmode: nested\nnetwork:\n  vxlan_tg: 5\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

	require.Contains(t, set.Errors, "typo")
	require.Contains(t, set.Errors["typo"].Error(), "vxlan_tg: 5")
}

func TestResolveLabSet_EmptyLabFile_IsUnparsed(t *testing.T) {
	dir := t.TempDir()
	path := writeLabFileRaw(t, dir, "hollow.yaml", "# nothing here yet\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\n")

	require.Contains(t, set.Errors, "hollow")
	require.Equal(t, []config.UnparsedLabFile{{Name: "hollow", Path: path}}, set.Unparsed)
}

func TestResolveLabSet_NullInlineLab_IsUnparsed(t *testing.T) {
	dir := t.TempDir()
	set := resolveRawConfig(t, dir, "labs:\n  ghost: null\n  good:\n    mode: nested\n")

	require.Contains(t, set.Errors, "ghost")
	require.Contains(t, set.Valid, "good")
	require.Equal(t,
		[]config.UnparsedLabFile{{Name: "ghost", Path: "config.yml (inline)", Inline: true, Key: "ghost"}}, set.Unparsed)
}

func TestUnparsedLabFile_Describe(t *testing.T) {
	file := config.UnparsedLabFile{Name: "x", Path: "/labs.d/x.yaml"}
	assert.Equal(t, "lab file /labs.d/x.yaml", file.Describe())

	inline := config.UnparsedLabFile{Name: "x", Path: "config.yml (inline)", Inline: true, Key: "k"}
	assert.Equal(t, `inline lab entry "k" in config.yml`, inline.Describe())
}

func TestResolveLabSet_DuplicateInlineNames_SourcesNameTheInlineKeys(t *testing.T) {
	dir := t.TempDir()
	set := resolveRawConfig(t, dir,
		"labs:\n  a:\n    name: same\n    mode: nested\n  b:\n    name: same\n    mode: nested\n")

	labErr, ok := set.Errors["same"]
	require.True(t, ok, "errors: %v", set.Errors)
	require.Equal(t, []string{`config.yml (inline, key "a")`, `config.yml (inline, key "b")`}, labErr.Sources)
	require.Contains(t, labErr.Error(), `config.yml (inline, key "a") and config.yml (inline, key "b")`)
	require.Equal(t, "config.yml (inline)", set.Provenance["same"], "provenance keeps its plain label")
}

func TestResolveLabSet_UnparsedIsSortedByPathThenName(t *testing.T) {
	dir := t.TempDir()
	// Created out of order. Two inline entries share a path and differ by
	// name, and absolute paths sort before the inline label.
	pb := writeLabFileRaw(t, dir, "b.yaml", "mode: [nested\n")
	pa := writeLabFileRaw(t, dir, "a.yaml", "mode: [nested\n")
	set := resolveRawConfig(t, dir, "labs_dir: labs.d\nlabs:\n  zz: null\n  aa: null\n")

	got := make([]string, len(set.Unparsed))
	for i, u := range set.Unparsed {
		got[i] = u.Path + "|" + u.Name
	}
	require.Equal(t, []string{
		pa + "|a",
		pb + "|b",
		"config.yml (inline)|aa",
		"config.yml (inline)|zz",
	}, got)
}
