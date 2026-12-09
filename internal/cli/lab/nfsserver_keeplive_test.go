package lab

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/exec"
)

// --- keep-live refusal names its cause -------------------------------------------

func TestNfsEnsureLabRwSharenfs_RefusalNamesTheReason(t *testing.T) {
	deps := &cli.Deps{
		Runner: exec.Fake(exec.FakeResponse{ExitCode: 1, Stderr: "cannot open dataset"}),
		Ctx:    &config.Context{Host: "host", SSH: config.SSHBlock{User: "root", Port: 22}},
	}
	_, _, err := nfsEnsureLabRwSharenfs(deps, "host", "tank/nfs/labs/x/images", []string{"10.10.1.0/24"},
		"a misconfigured member's subnet cannot be resolved")
	require.Error(t, err)
	assert.ErrorContains(t, err, "while a misconfigured member's subnet cannot be resolved")
	assert.NotContains(t, err.Error(), "parsed")
}

func TestNfsAttach_MisconfiguredMemberWithoutSubnet_UnreadableACL_RefusalNamesThatMember(t *testing.T) {
	cfgPath, _ := writeConfigWithLabFiles(t, &config.Config{Labs: subnetlessMemberLabs()}, nil)
	fake := exec.Fake(
		exec.FakeResponse{},               // zfs list images: exists
		exec.FakeResponse{},               // zfs list backup: exists
		exec.FakeResponse{Stdout: "200G"}, // zfs get quota: already right
		exec.FakeResponse{ExitCode: 1, Stderr: "cannot open dataset"}, // zfs get sharenfs images
	)

	_, _, err := runACLTestAttach(t, cfgPath, fake)
	require.Error(t, err)
	assert.ErrorContains(t, err, "misconfigured member's subnet cannot be resolved")
	assert.NotContains(t, err.Error(), "cannot be parsed")
}
