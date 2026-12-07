package config_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// TestCapacityReservationGB_MatchesEffectiveRefquotaForValidLabs pins that
// the bounded form changes nothing for a lab that passes validation.
func TestCapacityReservationGB_MatchesEffectiveRefquotaForValidLabs(t *testing.T) {
	for _, lab := range []*config.Lab{
		{},
		{Topology: config.LabTopology{Nodes: 3}},
		{Topology: config.LabTopology{Nodes: 5}, Storage: config.LabStorage{OSDDisks: &config.LabOSDDisks{Count: 2, SizeGB: 100}}},
		{Storage: config.LabStorage{RefquotaGB: 1150}},
	} {
		assert.Equal(t, int64(config.EffectiveRefquotaGB(lab)), config.CapacityReservationGB(lab))
	}
}

// TestCapacityReservationGB_BoundsMisconfiguredLabs covers the values a lab
// that fails validation can still carry: a node count far past the topology
// maximum (which must not drive the per-node loop), negative OSD figures,
// and OSD figures whose product overflows.
func TestCapacityReservationGB_BoundsMisconfiguredLabs(t *testing.T) {
	capped := &config.Lab{Topology: config.LabTopology{Nodes: math.MaxInt}}
	assert.Equal(t, int64(config.MaxTopologyNodes*config.DefaultClusterRefquotaPerNodeGB),
		config.CapacityReservationGB(capped), "the node count is capped at the topology maximum")

	negative := &config.Lab{Storage: config.LabStorage{OSDDisks: &config.LabOSDDisks{Count: -4, SizeGB: 100}}}
	assert.Equal(t, int64(config.DefaultSingleRefquotaGB), config.CapacityReservationGB(negative))

	negativeBoth := &config.Lab{Storage: config.LabStorage{OSDDisks: &config.LabOSDDisks{Count: -4, SizeGB: -100}}}
	assert.Equal(t, int64(config.DefaultSingleRefquotaGB), config.CapacityReservationGB(negativeBoth),
		"two negative factors must not multiply into a positive reservation")

	huge := &config.Lab{
		Topology: config.LabTopology{Nodes: 5},
		Storage:  config.LabStorage{OSDDisks: &config.LabOSDDisks{Count: math.MaxInt, SizeGB: math.MaxInt}},
	}
	assert.Equal(t, int64(math.MaxInt64), config.CapacityReservationGB(huge), "an overflowing product saturates")
}

func TestSaturatingAddGB(t *testing.T) {
	assert.Equal(t, int64(5), config.SaturatingAddGB(2, 3))
	assert.Equal(t, int64(3), config.SaturatingAddGB(-2, 3), "a negative size counts as 0")
	assert.Equal(t, int64(math.MaxInt64), config.SaturatingAddGB(math.MaxInt64, 1))
	assert.Equal(t, int64(math.MaxInt64), config.SaturatingAddGB(math.MaxInt64-1, math.MaxInt64-1))
}

// TestResolveLabSet_ShadowedDefinitionVnetCollision_MarksOtherLab covers a
// duplicated lab name whose later definition takes another lab's vnet ID.
// That later definition is shadowed, yet the collision must still be found,
// so the other lab is marked too.
func TestResolveLabSet_ShadowedDefinitionVnetCollision_MarksOtherLab(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	writeLabFileRaw(t, dir, "zeta.yaml", "mode: nested\nnetwork:\n  vnet_id: labomega\n")

	labs := goodInline()
	labs["zeta"] = &config.Lab{Mode: "nested"}
	labs["omega"] = &config.Lab{Mode: "nested", Network: config.LabNetwork{VnetID: "labomega"}}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs, LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	omegaErr, ok := set.Errors["omega"]
	require.True(t, ok, "errors: %v", set.Errors)
	require.Contains(t, omegaErr.Error(), `vnet ID "labomega"`)
	require.Contains(t, omegaErr.Error(), `lab "zeta" network.vnet_id`)
	require.Contains(t, set.Errors["zeta"].Error(), `vnet ID "labomega"`)
}

// TestResolveLabSet_ShadowedDefinitionSameVnet_NoExtraCollision covers the
// ordinary duplicate, whose two definitions derive the same vnet ID. The
// duplicate error already explains that overlap, so no collision is added.
func TestResolveLabSet_ShadowedDefinitionSameVnet_NoExtraCollision(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	writeLabFileRaw(t, dir, "zeta.yaml", "mode: nested\n")

	labs := goodInline()
	labs["zeta"] = &config.Lab{Mode: "nested"}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs, LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)
	require.NotContains(t, set.Errors["zeta"].Error(), "vnet ID")
}
