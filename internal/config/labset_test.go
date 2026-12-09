package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// writeLabFileRaw writes body to dir/labs.d/<file> and returns its path.
func writeLabFileRaw(t *testing.T, dir, file, body string) string {
	t.Helper()
	path := filepath.Join(dir, "labs.d", file)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// requireGoodLabResolves asserts the healthy lab "good" resolved as valid
// and carries no per-lab error, whatever else in the config is broken.
func requireGoodLabResolves(t *testing.T, set *config.LabSet) {
	t.Helper()
	require.Contains(t, set.Valid, "good")
	require.Equal(t, "good", set.Valid["good"].Name)
	require.NotContains(t, set.Errors, "good")
	require.NotContains(t, set.Invalid, "good")
}

func goodInline() map[string]*config.Lab {
	return map[string]*config.Lab{"good": {Mode: "nested"}}
}

func TestResolveLabSet_ParseErrorFile_NamedFromNameLine_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	badFile := writeLabFileRaw(t, dir, "broken.yaml", "name: broken-by-key\nmode: [nested\n")

	set, err := config.ResolveLabSet(&config.Config{Labs: goodInline(), LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	// The generic probe cannot read a file with a YAML syntax error, so the
	// lab is named from its top-level name line, read as text.
	labErr, ok := set.Errors["broken-by-key"]
	require.True(t, ok, "errors: %v", set.Errors)
	require.Equal(t, []string{badFile}, labErr.Sources)
	require.Contains(t, labErr.Error(), `lab "broken-by-key"`)
	require.Contains(t, labErr.Error(), badFile)
	require.Contains(t, labErr.Error(), "not valid YAML")
	require.NotContains(t, set.Invalid, "broken-by-key")
	require.Equal(t, []config.UnparsedLabFile{{Name: "broken-by-key", Path: badFile}}, set.Unparsed)
}

func TestResolveLabSet_StrictUnknownKey_NamedFromNameKey_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	typoFile := writeLabFileRaw(t, dir, "typo.yaml", "name: typo-lab\nmode: nested\nnetwork:\n  vxlan_tg: 5\n")

	set, err := config.ResolveLabSet(&config.Config{Labs: goodInline(), LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	labErr, ok := set.Errors["typo-lab"]
	require.True(t, ok, "the probe reads the name key, so the error is filed under it: %v", set.Errors)
	require.Contains(t, labErr.Error(), typoFile)
	require.Contains(t, labErr.Error(), "vxlan_tg")
	require.Equal(t, []config.UnparsedLabFile{{Name: "typo-lab", Path: typoFile}}, set.Unparsed)
}

func TestResolveLabSet_EmptyFile_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	emptyFile := writeLabFileRaw(t, dir, "hollow.yaml", "# nothing here yet\n")

	set, err := config.ResolveLabSet(&config.Config{Labs: goodInline(), LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	labErr, ok := set.Errors["hollow"]
	require.True(t, ok)
	require.Contains(t, labErr.Error(), emptyFile)
	require.Contains(t, labErr.Error(), "is empty")
	// An empty file may be mid-edit, so pmx cannot know what it will use,
	// and it is reported as a file of unknown content.
	require.Equal(t, []config.UnparsedLabFile{{Name: "hollow", Path: emptyFile}}, set.Unparsed)
}

func TestResolveLabSet_NilInlineLab_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	labs := goodInline()
	labs["ghost"] = nil
	set, err := config.ResolveLabSet(&config.Config{Labs: labs}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	labErr, ok := set.Errors["ghost"]
	require.True(t, ok)
	require.Equal(t, []string{"config.yml (inline)"}, labErr.Sources)
	require.Contains(t, labErr.Error(), "config.yml (inline)")
}

func TestResolveLabSet_DuplicateName_MarksNameInError_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	dupFile := writeLabFileRaw(t, dir, "zeta.yaml", "mode: nested\nstorage:\n  refquota_gb: 77\n")

	labs := goodInline()
	labs["zeta"] = &config.Lab{Mode: "nested"}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs, LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	labErr, ok := set.Errors["zeta"]
	require.True(t, ok)
	require.Equal(t, []string{`config.yml (inline, key "zeta")`, dupFile}, labErr.Sources)
	require.Contains(t, labErr.Error(), `duplicate lab "zeta"`)
	require.Contains(t, labErr.Error(), `config.yml (inline, key "zeta")`)
	require.Contains(t, labErr.Error(), dupFile)

	// Both definitions parsed: the first stays visible as an invalid lab and
	// the second as a shadowed one, so cross-lab checks still count both.
	require.Contains(t, set.Invalid, "zeta")
	require.NotContains(t, set.Valid, "zeta")
	require.Len(t, set.Shadowed, 1)
	require.Equal(t, "zeta", set.Shadowed[0].Name)
	require.Equal(t, 77, set.Shadowed[0].Storage.RefquotaGB)
	require.Equal(t, "config.yml (inline)", set.Provenance["zeta"])
}

func TestResolveLabSet_VnetCollision_MarksEveryLabInvolved_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	labs := goodInline()
	labs["collideaaa1"] = &config.Lab{Mode: "nested"}
	labs["collideaaa2"] = &config.Lab{Mode: "nested"}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	for _, name := range []string{"collideaaa1", "collideaaa2"} {
		labErr, ok := set.Errors[name]
		require.True(t, ok, name)
		require.Contains(t, labErr.Error(), `vnet ID "collidea"`)
		require.Contains(t, labErr.Error(), `lab "collideaaa1" network.vnet_id`)
		require.Contains(t, labErr.Error(), `lab "collideaaa2" network.vnet_id`)
		require.Contains(t, set.Invalid, name)
	}
}

func TestResolveLabSet_ValidationIssue_AttachesToItsLab_OtherLabStillResolves(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	labs := goodInline()
	labs["wayne"] = &config.Lab{
		Mode:     "nested",
		Topology: config.LabTopology{Nodes: 9},
		Storage:  config.LabStorage{OSDDisks: &config.LabOSDDisks{Count: 2}, Controller: "virtio-scsi-single"},
	}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	labErr, ok := set.Errors["wayne"]
	require.True(t, ok)
	require.Equal(t, []string{"config.yml (inline)"}, labErr.Sources)
	require.GreaterOrEqual(t, len(labErr.Issues), 2, "every issue is listed: %v", labErr.Issues)
	joined := strings.Join(labErr.Issues, "\n")
	require.Contains(t, joined, "topology.nodes 9 is out of range")
	require.Contains(t, joined, "storage.osd_disks.size_gb is required")
	for _, issue := range labErr.Issues {
		require.False(t, strings.HasPrefix(issue, `lab "wayne": `),
			"the lab name heads the error once, not every issue: %q", issue)
	}
	require.Contains(t, set.Invalid, "wayne")
	require.NotContains(t, set.Valid, "wayne")
}

func TestResolveLabSet_HardErrors(t *testing.T) {
	t.Run("nil config", func(t *testing.T) {
		_, err := config.ResolveLabSet(nil, "/tmp/config.yml")
		require.ErrorContains(t, err, "config is nil")
	})

	t.Run("malformed include glob", func(t *testing.T) {
		dir := t.TempDir()
		configPath := writeConfigFile(t, dir, "config.yml", 0o600)
		_, err := config.ResolveLabSet(&config.Config{Labs: goodInline(), Include: []string{"[bad"}}, configPath)
		require.ErrorContains(t, err, `"[bad"`)
	})

	t.Run("group-readable config with a password", func(t *testing.T) {
		dir := t.TempDir()
		configPath := writeConfigFile(t, dir, "config.yml", 0o644)
		_, err := config.ResolveLabSet(
			&config.Config{Labs: goodInline(), DefaultUserPassword: "s3cret-test!"}, configPath)
		require.ErrorContains(t, err, "chmod 0600")
	})
}

func TestResolveLabSet_ParsedAndSortedErrors(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	writeLabFileRaw(t, dir, "zz-broken.yaml", "mode: [nested\n")

	labs := goodInline()
	labs["bad-topo"] = &config.Lab{Mode: "nested", Topology: config.LabTopology{Nodes: 9}}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs, LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)

	parsed := set.Parsed()
	require.Contains(t, parsed, "good")
	require.Contains(t, parsed, "bad-topo")
	require.NotContains(t, parsed, "zz-broken")

	sorted := set.SortedErrors()
	require.Len(t, sorted, 2)
	require.Equal(t, "bad-topo", sorted[0].Name)
	require.Equal(t, "zz-broken", sorted[1].Name)

	require.ErrorContains(t, set.Err(), `lab "bad-topo"`)
	require.ErrorContains(t, set.Err(), `lab "zz-broken"`)
}

func TestLabConfigError_RendersNameSourceAndOneIssuePerLine(t *testing.T) {
	err := &config.LabConfigError{
		Name:    "beta",
		Sources: []string{"/home/me/.config/pmx/labs.d/beta.yaml"},
		Issues:  []string{"topology.nodes 9 is out of range [1, 5]", "first line\nsecond line"},
	}

	want := `lab "beta" in /home/me/.config/pmx/labs.d/beta.yaml is misconfigured:` + "\n" +
		"  - topology.nodes 9 is out of range [1, 5]\n" +
		"  - first line\n" +
		"    second line"
	require.Equal(t, want, err.Error())

	dup := &config.LabConfigError{Name: "z", Sources: []string{"config.yml (inline)", "/x/z.yaml"}, Issues: []string{"x"}}
	require.Contains(t, dup.Error(), `lab "z" in config.yml (inline) and /x/z.yaml is misconfigured:`)
}

func TestLabProvenance_BrokenSiblingFileDoesNotFail(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	writeLabFileRaw(t, dir, "broken.yaml", "mode: [nested\n")
	goodFile := writeLabFileRaw(t, dir, "fine.yaml", "mode: nested\n")

	got, err := config.LabProvenance(&config.Config{LabsDir: "labs.d"}, configPath, "fine")
	require.NoError(t, err)
	require.Equal(t, goodFile, got)
}
