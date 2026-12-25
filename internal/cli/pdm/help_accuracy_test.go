package pdm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHelp_CephFlagsUpdateSaysItBlocks(t *testing.T) {
	require.Contains(t, newCephFlagsUpdateCmd().Long, "blocks until it finishes unless --async is set. ")
}
