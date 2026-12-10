package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// collidingPair returns goodInline plus two labs, pvecpi-az2 and pvecpi-az3, that
// both derive the vnet ID "pvecpiaz" and have no other problem.
func collidingPair() map[string]*config.Lab {
	labs := goodInline()
	labs["pvecpi-az2"] = &config.Lab{Mode: "nested"}
	labs["pvecpi-az3"] = &config.Lab{Mode: "nested"}
	return labs
}

func TestResolveLabSet_VnetCollision_ReportsStructuredData(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	set, err := config.ResolveLabSet(&config.Config{Labs: collidingPair()}, configPath)
	require.NoError(t, err)
	requireGoodLabResolves(t, set)

	want := config.VnetIDCollision{
		ID: "pvecpiaz",
		Uses: []config.VnetIDUse{
			{Lab: "pvecpi-az2", ID: "pvecpiaz", Position: "network.vnet_id"},
			{Lab: "pvecpi-az3", ID: "pvecpiaz", Position: "network.vnet_id"},
		},
	}
	require.Equal(t, []config.VnetIDCollision{want}, set.VnetIDCollisions)
	require.Equal(t, []string{"pvecpi-az2", "pvecpi-az3"}, want.Labs())
	require.Equal(t, []string{"pvecpi-az3"}, want.OtherLabs("pvecpi-az2"))

	for _, name := range []string{"pvecpi-az2", "pvecpi-az3"} {
		labErr, ok := set.Errors[name]
		require.True(t, ok, name)
		require.Equal(t, []config.VnetIDCollision{want}, labErr.VnetIDCollisions, name)
		require.Equal(t, []string{want.Issue()}, labErr.Issues, name)
		require.Contains(t, set.Invalid, name, "a colliding lab stays in Invalid so cross-lab checks keep counting it")
		require.Contains(t, set.Colliding, name, "a lab whose only problem is the collision is usable by safe verbs")
		require.Same(t, set.Invalid[name], set.Colliding[name])
		require.NotContains(t, set.Valid, name)
	}
}

func TestResolveLabSet_VnetCollisionPlusOtherIssue_StaysFullyMisconfigured(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	labs := collidingPair()
	labs["pvecpi-az3"].Topology = config.LabTopology{Nodes: 9}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs}, configPath)
	require.NoError(t, err)

	require.Contains(t, set.Colliding, "pvecpi-az2", "the lab with only the collision is still usable by safe verbs")
	require.NotContains(t, set.Colliding, "pvecpi-az3", "a collision plus another issue stays fully misconfigured")
	require.Contains(t, set.Errors, "pvecpi-az3")
	require.Contains(t, set.Invalid, "pvecpi-az3")
	require.Len(t, set.Errors["pvecpi-az3"].VnetIDCollisions, 1)
	require.Greater(t, len(set.Errors["pvecpi-az3"].Issues), 1)
}

func TestResolveLabSet_VnetCollisionWithinOneLab_StaysFullyMisconfigured(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	labs := goodInline()
	labs["wayne"] = &config.Lab{
		Mode:    "nested",
		Network: config.LabNetwork{VnetID: "wayne", Vnets: []config.LabVnet{{ID: "other"}}},
	}
	labs["alice"] = &config.Lab{
		Mode:    "nested",
		Network: config.LabNetwork{VnetID: "alice", Vnets: []config.LabVnet{{ID: "alice"}, {ID: "wayne"}}},
	}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs}, configPath)
	require.NoError(t, err)

	// alice names "alice" twice herself, so she stays fully misconfigured;
	// wayne only shares "wayne" with alice, so he is usable by safe verbs.
	require.NotContains(t, set.Colliding, "alice")
	require.Contains(t, set.Colliding, "wayne")
	require.Len(t, set.VnetIDCollisions, 2)
}

func TestResolveLabSet_VnetCollisionWithShadowedDuplicate(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)
	writeLabFileRaw(t, dir, "dup.yaml", "name: zeta\nmode: nested\nnetwork:\n  vnet_id: shared\n")

	labs := goodInline()
	labs["zeta"] = &config.Lab{Mode: "nested"}
	labs["omega"] = &config.Lab{Mode: "nested", Network: config.LabNetwork{VnetID: "shared"}}
	set, err := config.ResolveLabSet(&config.Config{Labs: labs, LabsDir: "labs.d"}, configPath)
	require.NoError(t, err)

	require.NotContains(t, set.Colliding, "zeta", "a duplicated name keeps today's handling")
	require.Contains(t, set.Errors, "zeta")
	require.Contains(t, set.Colliding, "omega")
	require.Equal(t, []string{"zeta"}, set.Errors["omega"].VnetIDCollisions[0].OtherLabs("omega"))
}

func TestResolveLabSet_NoCollision_CollidingEmpty(t *testing.T) {
	dir := t.TempDir()
	configPath := writeConfigFile(t, dir, "config.yml", 0o600)

	set, err := config.ResolveLabSet(&config.Config{Labs: goodInline()}, configPath)
	require.NoError(t, err)
	require.Empty(t, set.Colliding)
	require.Empty(t, set.VnetIDCollisions)
	require.Nil(t, set.Errors["good"])
}

func TestVnetIDCollision_Issue(t *testing.T) {
	c := config.VnetIDCollision{
		ID: "pvecpiaz",
		Uses: []config.VnetIDUse{
			{Lab: "pvecpi-az2", ID: "pvecpiaz", Position: "network.vnet_id"},
			{Lab: "pvecpi-az3", ID: "pvecpiaz", Position: "network.vnets[0].id"},
		},
	}
	require.Equal(t,
		`vnet ID "pvecpiaz" is used by lab "pvecpi-az2" network.vnet_id and lab "pvecpi-az3" network.vnets[0].id; `+
			`PVE vnet IDs are unique cluster-wide, so change network.vnet_id or network.vnets[].id on all but one of them`,
		c.Issue())
	require.Equal(t, []string{"pvecpi-az2", "pvecpi-az3"}, c.OtherLabs("nobody"),
		"OtherLabs of a lab not involved lists every lab")
}
