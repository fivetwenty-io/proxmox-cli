package lab

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// --- naming a lab whose entry cannot be parsed -------------------------------------

func TestResolveLab_NotFound_AppendsEachUnparsableEntrysError(t *testing.T) {
	cfgPath, labsDir := writeConfigWithLabFiles(t, &config.Config{},
		map[string]string{"other.yaml": "mode: [nested\n"})
	cmd := newCmdWithDeps(t, cfgPath)

	_, err := resolveLab(cmd, "wayne")
	require.Error(t, err)
	assert.ErrorContains(t, err, `lab "wayne" not found`)
	assert.ErrorContains(t, err, filepath.Join(labsDir, "other.yaml"))
	assert.ErrorContains(t, err, "is misconfigured")
}

func TestResolveLab_NotFound_NoUnparsableEntry_Unchanged(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t, &config.Config{}, nil)
	cmd := newCmdWithDeps(t, cfgPath)

	_, err := resolveLab(cmd, "wayne")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "could not be parsed")
}

// --- describing inline entries ------------------------------------------------------

func TestNoteUnparsedLabFiles_DescribesInlineEntry(t *testing.T) {
	var b strings.Builder
	noteUnparsedLabFiles(&b, &config.LabSet{Unparsed: []config.UnparsedLabFile{
		{Name: "a", Path: "config.yml (inline)", Inline: true, Key: "a"},
	}}, "the check could not see it")
	assert.Contains(t, b.String(), `note: left out inline lab entry "a" in config.yml because it could not be parsed`)
	assert.NotContains(t, b.String(), "lab file config.yml")
}
