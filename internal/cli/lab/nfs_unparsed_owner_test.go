package lab

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/exec"
)

// --- NFS member whose export owner cannot be parsed ---------------------------

// unparsableOwnerConfig writes member pvecpiaz2, which aliases the export of
// pvecpi, beside a pvecpi.yaml lab file that cannot be parsed. It returns the
// config path and that file's path.
func unparsableOwnerConfig(t *testing.T) (cfgPath, ownerFile string) {
	t.Helper()
	_, member := aliasTestLabs()
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpiaz2": member}},
		map[string]string{"pvecpi.yaml": brokenLabFileBody})
	return cfgPath, filepath.Join(labsDir, "pvecpi.yaml")
}

func TestNfsDetach_MemberOfUnparsableOwner_DetachesWithoutTouchingTheACL(t *testing.T) {
	cfgPath, ownerFile := unparsableOwnerConfig(t)
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "pvecpiaz2", "--dry-run")
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "pvesm remove nfs-images")
	assert.Contains(t, stdout, "skip (rw ACL left as it was")
	assert.NotContains(t, stdout, "zfs set sharenfs")
	assert.Contains(t, stderr, "lab file "+ownerFile)
	assert.NotContains(t, stderr, "no usable mgmt subnet", "the unreadable owner is not reported as a member without a subnet")
	assert.Empty(t, fake.Calls)
}

func TestNfsStatus_MemberOfUnparsableOwner_ShowsWhatItCanAndNotes(t *testing.T) {
	cfgPath, ownerFile := unparsableOwnerConfig(t)
	cmd, _ := buildGuestSSHCmd(t, cfgPath, newNfsCmd())
	cli.GetDeps(cmd).Runner = exec.Fake(exec.FakeResponse{Stdout: samplePvesmStatus})

	stdout, stderr, err := runGuestCmdSplit(cmd, "status", "pvecpiaz2")
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "nfs-images")
	assert.Contains(t, stdout, "export owner")
	assert.Contains(t, stdout, "pvecpi, pvecpiaz2")
	assert.Contains(t, stderr, `this lab's NFS export owner "pvecpi" could not be parsed`)
	assert.Contains(t, stderr, "lab file "+ownerFile)
}

func TestNfsAttach_MemberOfUnparsableOwner_StillRefuses(t *testing.T) {
	cfgPath, _ := unparsableOwnerConfig(t)
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	_, _, err := runGuestCmdSplit(cmd, "attach", "pvecpiaz2", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, `storage.nfs_export names lab "pvecpi", which is misconfigured`)
	assert.Empty(t, fake.Calls)
}

// --- owner detach while an unrelated lab entry cannot be parsed --------------

func TestNfsDetach_SoloOwnerWithUnparsableEntry_ProceedsWithWarning(t *testing.T) {
	lab := multiNodeTestLab("wayne", 1, "")
	cfgPath, labsDir := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	stdout, stderr, err := runGuestCmdSplit(cmd, "detach", "wayne", "--dry-run")
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "pvesm remove nfs-images")
	assert.NotContains(t, stdout, "sharenfs", "an owner detach makes no server-side change")
	assert.Equal(t, 1, strings.Count(stderr, "warning:"), "stderr: %s", stderr)
	assert.Contains(t, stderr, "lab file "+filepath.Join(labsDir, "gamma.yaml"))
	assert.Contains(t, stderr, "do not destroy tank/nfs/labs/wayne")
	assert.Empty(t, fake.Calls)
}

func TestNfsDetach_SharedOwnerWithUnparsableEntry_StillRefuses(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	_, _, err := runGuestCmdSplit(cmd, "detach", "pvecpi", "--dry-run")
	require.Error(t, err)
	assert.ErrorContains(t, err, "still shared by pvecpiaz2")
	assert.Empty(t, fake.Calls)
}

// --- note timing and tense --------------------------------------------------------

func TestNfsDetach_NotesPrintBeforeThePromptAndStayTrueOnAbort(t *testing.T) {
	owner, member := aliasTestLabs()
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"pvecpi": owner, "pvecpiaz2": member}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, fake := buildGuestSSHCmd(t, cfgPath, newNfsCmd())
	cmd.SetIn(strings.NewReader("n\n"))

	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"detach", "pvecpiaz2"})
	require.NoError(t, cmd.Execute())

	text := out.String()
	note := strings.Index(text, "note: pmx leaves the rw ACL of tank/nfs/labs/pvecpi/images and "+
		"tank/nfs/labs/pvecpi/backup as it is")
	require.GreaterOrEqual(t, note, 0, "output: %s", text)
	assert.Less(t, note, strings.Index(text, "[y/N]"), "the note comes before the prompt: %s", text)
	assert.Contains(t, text, "Aborted.")
	assert.NotContains(t, text, "left the rw ACL")
	assert.Empty(t, fake.Calls)
}

func TestNfsAttach_DryRun_NoteDoesNotClaimAWrite(t *testing.T) {
	lab := multiNodeTestLab("wayne", 1, "")
	cfgPath, _ := writeConfigWithLabFiles(t,
		&config.Config{Labs: map[string]*config.Lab{"wayne": lab}},
		map[string]string{"gamma.yaml": brokenLabFileBody})
	cmd, _ := buildGuestSSHCmd(t, cfgPath, newNfsCmd())

	_, stderr, err := runGuestCmdSplit(cmd, "attach", "wayne", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stderr, "note: pmx keeps every existing entry in the rw ACL of tank/nfs/labs/wayne/images")
	assert.NotContains(t, stderr, "kept every existing entry")
}
