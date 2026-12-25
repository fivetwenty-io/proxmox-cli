package pdm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHelp_MigrationsListsOnlyRunningTasks(t *testing.T) {
	cmd := newRemoteTaskMigrationsCmd()
	require.Contains(t, cmd.Short, "running")
	require.Contains(t, cmd.Long, "running")
	require.Contains(t, cmd.Long, "pdm remote task ls")
}

func TestHelp_CephFlagsUpdateSaysItBlocks(t *testing.T) {
	require.Contains(t, newCephFlagsUpdateCmd().Long, "blocks until it finishes unless --async is set. ")
}

func TestHelp_TopEntitiesGuestIOIgnoresTimeframe(t *testing.T) {
	require.Contains(t, newResourceTopEntitiesCmd().Long,
		"guest I/O rankings always use daily history and ignore --timeframe")
}
