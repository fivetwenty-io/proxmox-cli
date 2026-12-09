package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// inlineTypeErrorConfig holds a healthy inline lab, an inline lab whose
// topology.nodes is not a number, and a context, so a test can see that only
// the broken lab is affected.
const inlineTypeErrorConfig = `current-context: home
contexts:
  home:
    host: pve.example.test
labs:
  good:
    mode: nested
    topology:
      nodes: 2
  bad:
    mode: nested
    topology:
      nodes: abc
`

func writeRawConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestLoad_InlineLabTypeError_LoadsAndBecomesThatLabsError(t *testing.T) {
	path := writeRawConfig(t, inlineTypeErrorConfig)

	cfg, err := config.Load(path)
	require.NoError(t, err, "one bad inline lab must not fail the whole config load")
	assert.Equal(t, "home", cfg.CurrentContext)
	assert.Contains(t, cfg.Contexts, "home")

	set, err := config.ResolveLabSet(cfg, path)
	require.NoError(t, err)
	require.Contains(t, set.Valid, "good")
	assert.Equal(t, 2, set.Valid["good"].Topology.Nodes)

	labErr, ok := set.Errors["bad"]
	require.True(t, ok, "errors: %v", set.Errors)
	assert.Contains(t, labErr.Error(), `lab "bad" in config.yml (inline) is misconfigured`)
	assert.Contains(t, labErr.Error(), "[13:14]", "the error carries the line and column in config.yml")
	assert.Contains(t, labErr.Error(), "cannot unmarshal string")
	assert.NotContains(t, set.Invalid, "bad")
	assert.Equal(t, []config.UnparsedLabFile{{Name: "bad", Path: "config.yml (inline)", Inline: true, Key: "bad"}}, set.Unparsed)
}

func TestLoad_InlineLab_StaysPermissiveAboutUnknownKeys(t *testing.T) {
	path := writeRawConfig(t, "labs:\n  good:\n    mode: nested\n    some_future_key: 1\n")

	cfg, err := config.Load(path)
	require.NoError(t, err)
	set, err := config.ResolveLabSet(cfg, path)
	require.NoError(t, err)
	assert.Contains(t, set.Valid, "good", "an unknown inline key is still ignored, as before")
	assert.Empty(t, set.Errors)
}

func TestLoad_ErrorOutsideLabs_StillFailsTheLoad(t *testing.T) {
	path := writeRawConfig(t, "contexts: [not, a, map]\nlabs:\n  good:\n    mode: nested\n")

	_, err := config.Load(path)
	require.Error(t, err)
}

func TestLoad_InlineLabsNotAMapping_StillFailsTheLoad(t *testing.T) {
	path := writeRawConfig(t, "labs: [a, b]\n")

	_, err := config.Load(path)
	require.Error(t, err)
}

func TestLoad_InlineLabAnchorsStillResolve(t *testing.T) {
	path := writeRawConfig(t,
		"labs:\n  one:\n    mode: nested\n    topology: &topo\n      nodes: 3\n  two:\n    mode: nested\n    topology: *topo\n")

	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Contains(t, cfg.Labs, "two")
	assert.Equal(t, 3, cfg.Labs["two"].Topology.Nodes)
}

func TestSave_KeepsAnInlineLabThatFailedToDecode(t *testing.T) {
	path := writeRawConfig(t, inlineTypeErrorConfig)
	cfg, err := config.Load(path)
	require.NoError(t, err)

	cfg.CurrentContext = "home"
	require.NoError(t, config.SaveForce(path, cfg))

	data, err := os.ReadFile(path) //nolint:gosec // test temp file
	require.NoError(t, err)
	assert.Contains(t, string(data), "nodes: abc", "the broken entry is written back unchanged")

	reloaded, err := config.Load(path)
	require.NoError(t, err)
	set, err := config.ResolveLabSet(reloaded, path)
	require.NoError(t, err)
	assert.Contains(t, set.Valid, "good")
	assert.Contains(t, set.Errors, "bad", "the broken entry is still reported after a save")
}

func TestSave_InlineLabWithoutRawValue_FailsAndWritesNothing(t *testing.T) {
	path := writeRawConfig(t, "current-context: home\n")
	cfg := &config.Config{Labs: config.LabMap{"bad": config.NewUndecodedLabForTest(assert.AnError)}}

	err := config.SaveForce(path, cfg)
	require.Error(t, err)
	assert.ErrorContains(t, err, `"bad"`)

	data, rerr := os.ReadFile(path) //nolint:gosec // test temp file
	require.NoError(t, rerr)
	assert.Equal(t, "current-context: home\n", string(data), "nothing is written")
}
