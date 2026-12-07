package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// runConfigCmd executes `pmx --config <cfgPath> config <args...>` through the
// real root command, so PersistentPreRunE wires Deps and applies the
// noClient annotation exactly as production does. It mirrors the run()
// helper in internal/cli/initcmd/init_test.go, adapted to this package's
// (not-yet-wired-under-"lab") newConfigCmd().
func runConfigCmd(t *testing.T, cfgPath string, args ...string) (string, error) {
	t.Helper()

	t.Setenv("PMX_OUTPUT", "table")
	t.Setenv("PMX_NODE", "")
	t.Setenv("PMX_CONTEXT", "")

	root, cleanup := cli.NewRootCmd("pmx")
	defer cleanup()
	root.SetContext(context.Background())
	root.AddCommand(newConfigCmd())

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)

	full := append([]string{"--config", cfgPath, "config"}, args...)
	root.SetArgs(full)
	err := root.Execute()
	return buf.String(), err
}

// writeConfigCmdYAML writes cfg (marshalled) as a 0600 config.yml under
// t.TempDir()/config.yml and returns its path, for tests that need a real
// on-disk config the production loader (not writeConfig/SaveForce, which
// this package's resolve_test.go already provides) still reads correctly
// through the full root command flow.
func writeConfigCmdYAML(t *testing.T, cfg *config.Config) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	require.NoError(t, config.SaveForce(path, cfg))
	return path
}

func TestConfigInit_CreatesLabsDirAndExample(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{})

	out, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)

	labsDir := filepath.Join(filepath.Dir(cfgPath), "labs.d")
	examplePath := filepath.Join(labsDir, "example.yaml")

	dirInfo, statErr := os.Stat(labsDir)
	require.NoError(t, statErr)
	assert.True(t, dirInfo.IsDir())
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	fileInfo, statErr := os.Stat(examplePath)
	require.NoError(t, statErr)
	assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())

	assert.Contains(t, out, examplePath)
	// labs_dir absent from config.yml: the guidance line must be printed.
	assert.Contains(t, out, "labs_dir: labs.d/")
	assert.Contains(t, out, cfgPath)
}

func TestConfigInit_NoGuidanceLineWhenLabsDirAlreadySet(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	out, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)
	assert.NotContains(t, out, "Add `labs_dir:")
}

func TestConfigInit_RefusesOverwriteWithoutForce(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{})

	_, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "init")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
}

func TestConfigInit_ForceOverwrites(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{})

	_, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)

	out, err := runConfigCmd(t, cfgPath, "init", "--force")
	require.NoError(t, err)
	assert.Contains(t, out, "example.yaml")
}

// TestConfigInit_ExampleDocumentsNewNetworkFields is P1-T11's own acceptance
// case: `pmx lab config init`'s rendered example.yaml must document the
// three new LabNetwork fields (vnets, host_nics, nested_network), not just
// carry them silently in the struct.
func TestConfigInit_ExampleDocumentsNewNetworkFields(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{})

	_, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)

	examplePath := filepath.Join(filepath.Dir(cfgPath), "labs.d", "example.yaml")
	data, err := os.ReadFile(examplePath)
	require.NoError(t, err)

	content := string(data)
	assert.Contains(t, content, "vnets:")
	assert.Contains(t, content, "host_nics:")
	assert.Contains(t, content, "nested_network:")
	assert.Contains(t, content, "bonds:")
	assert.Contains(t, content, "vlan_zone:")
}

// TestConfigInit_ExampleNewNetworkFieldsRoundTrip confirms the example lab's
// new-field example values are not just rendered as text but parse back
// correctly through the real ResolveLabs path.
func TestConfigInit_ExampleNewNetworkFieldsRoundTrip(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "init")
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["example"]
	require.NotNil(t, got)
	require.Len(t, got.Network.Vnets, 2)
	assert.Equal(t, "examplst", got.Network.Vnets[0].ID)
	require.Len(t, got.Network.HostNICs, 5)
	assert.Equal(t, 1, got.Network.HostNICs[0].Index)
	require.Len(t, got.Network.NestedNetwork.Bonds, 3)
	require.NotNil(t, got.Network.NestedNetwork.VlanZone)
	assert.Equal(t, "clivlan", got.Network.NestedNetwork.VlanZone.ZoneName)
	require.Len(t, got.Network.NestedNetwork.VlanZone.Vnets, 4)

	assert.Empty(t, config.ValidateNestedNetwork("example", got.Network.NestedNetwork),
		"the shipped example must itself be a valid nested_network plan")
}

// TestConfigAdd_ZeroValueNewNetworkFieldsRoundTrip confirms `config add` (no
// flags exist yet for vnets/host_nics/nested_network) writes a file whose
// new fields stay nil/zero-value after a full write-then-resolve round
// trip — the "absent means today's shape, unchanged" backward-compat rule
// applied to config add's own output, not just a hand-authored file.
func TestConfigAdd_ZeroValueNewNetworkFieldsRoundTrip(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "xi", "--vxlan-tag", "5020", "--cidr", "10.121.0.0/16")
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["xi"]
	require.NotNil(t, got)
	assert.Nil(t, got.Network.Vnets)
	assert.Nil(t, got.Network.HostNICs)
	assert.Equal(t, config.LabNestedNetwork{}, got.Network.NestedNetwork)
}

// TestConfigScaffolds_WriteZoneKeys covers both scaffolds writing the lab's
// SDN zone explicitly: the zone is per-lab config, not fixed architecture,
// so a generated file must name the zone it joins rather than leaving the
// reader to infer the default. zone_peers stays out of both: it is
// meaningful only for a "vxlan" zone, and the template documents it in a
// comment.
func TestConfigScaffolds_WriteZoneKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		file string
	}{
		{"init", []string{"init"}, "example.yaml"},
		{"add", []string{"add", "zed", "--vxlan-tag", "5030", "--cidr", "10.130.0.0/16"}, "zed.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

			_, err := runConfigCmd(t, cfgPath, tc.args...)
			require.NoError(t, err)

			data, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "labs.d", tc.file))
			require.NoError(t, err)

			content := string(data)
			assert.Contains(t, content, "\n  zone_name: \""+config.DefaultZoneName+"\"")
			assert.Contains(t, content, "\n  zone_type: \""+config.DefaultZoneType+"\"")
			assert.NotContains(t, content, "\n  zone_peers:")

			cfg, err := config.Load(cfgPath)
			require.NoError(t, err)
			labs, err := config.ResolveLabs(cfg, cfgPath)
			require.NoError(t, err)

			got := labs[strings.TrimSuffix(tc.file, ".yaml")]
			require.NotNil(t, got)
			assert.Equal(t, config.DefaultZoneName, got.Network.ZoneName)
			assert.Equal(t, config.DefaultZoneType, got.Network.ZoneType)
			assert.Empty(t, got.Network.EffectiveZonePeers())
		})
	}
}

// TestValidateConfigAddLab_NestedNetworkHardError_Refuses is a direct
// unit-level check of the wiring the CLI-level tests above cannot exercise
// (config add has no flags yet that populate nested_network): a hard-error
// nested_network issue (too few NICs on a bond) must refuse the write.
func TestValidateConfigAddLab_NestedNetworkHardError_Refuses(t *testing.T) {
	lab := configSchemaDefaultLab("nestbad")
	lab.Network.VxlanTag = 5021
	lab.Network.CIDR = "10.122.0.0/16"
	lab.Network.NestedNetwork = config.LabNestedNetwork{
		Bonds: []config.LabNestedBond{
			{Name: "bond0", NICs: []string{"nic0"}, Mode: config.NestedBondModeActiveBackup, Bridge: "vmbr0"},
		},
	}

	err := validateConfigAddLab(lab)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nested network plan is incoherent")
	assert.Contains(t, err.Error(), "need at least 2")
}

// TestValidateConfigAddLab_NestedNetworkWarningOnly_DoesNotRefuse confirms
// a warning-class nested_network issue (D-04's 802.3ad non-functionality
// note) does not block the write — only hard errors do.
func TestValidateConfigAddLab_NestedNetworkWarningOnly_DoesNotRefuse(t *testing.T) {
	lab := configSchemaDefaultLab("nestwarn")
	lab.Network.VxlanTag = 5022
	lab.Network.CIDR = "10.123.0.0/16"
	lab.Network.NestedNetwork = config.LabNestedNetwork{
		Bonds: []config.LabNestedBond{
			{Name: "bond0", NICs: []string{"nic0", "nic1"}, Mode: config.NestedBondMode8023ad, Bridge: "vmbr0"},
		},
	}

	require.NoError(t, validateConfigAddLab(lab))
}

func TestConfigInit_LabsDirFlagOverridesDefault(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{})
	custom := filepath.Join(filepath.Dir(cfgPath), "custom-labs")

	_, err := runConfigCmd(t, cfgPath, "init", "--labs-dir", custom)
	require.NoError(t, err)

	_, statErr := os.Stat(filepath.Join(custom, "example.yaml"))
	require.NoError(t, statErr)
}

func TestConfigAdd_WritesFileThatReResolvesWithFlagValues(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	out, err := runConfigCmd(t, cfgPath, "add", "wayne",
		"--vnet-id", "wayne",
		"--vxlan-tag", "5001",
		"--cidr", "10.108.0.0/16",
		"--vcpu", "24",
		"--memory-max-gb", "128",
		"--data-disk-gb", "800",
		"--refquota-gb", "880",
		"--owner", "wayne@pve",
		"--pool", "lab-wayne",
		"--role", "PVEVMUser",
		"--mode", "nested",
	)
	require.NoError(t, err)

	labsDir := filepath.Join(filepath.Dir(cfgPath), "labs.d")
	wantPath := filepath.Join(labsDir, "wayne.yaml")
	assert.Contains(t, out, wantPath)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["wayne"]
	require.NotNil(t, got)
	assert.Equal(t, "wayne", got.Network.VnetID)
	assert.Equal(t, 5001, got.Network.VxlanTag)
	assert.Equal(t, "10.108.0.0/16", got.Network.CIDR)
	assert.Equal(t, 24, got.Compute.VCPU)
	assert.Equal(t, 128, got.Compute.Memory.MaxGB)
	assert.Equal(t, 800, got.Storage.DataDiskGB)
	assert.Equal(t, 880, got.Storage.RefquotaGB)
	assert.Equal(t, "wayne@pve", got.Owner)
	assert.Equal(t, "lab-wayne", got.Access.Pool)
	assert.Equal(t, "PVEVMUser", got.Access.Role)
	assert.Equal(t, "nested", got.Mode)
}

func TestConfigAdd_AppliesSchemaDefaultsWhenFlagsOmitted(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "gamma",
		"--vxlan-tag", "5002",
		"--cidr", "10.109.0.0/16",
	)
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["gamma"]
	require.NotNil(t, got)
	assert.Equal(t, "gamma", got.Network.VnetID, "vnet-id defaults to the lab name")
	assert.Equal(t, "lab-gamma", got.Access.Pool, "pool defaults to lab-<name>")
	assert.Equal(t, configDefaultVCPU, got.Compute.VCPU)
	assert.Equal(t, configDefaultMemoryMaxGB, got.Compute.Memory.MaxGB)
	assert.Equal(t, configDefaultDataDiskGB, got.Storage.DataDiskGB)
	assert.Equal(t, configDefaultRefquotaGB, got.Storage.RefquotaGB)
	assert.Equal(t, configDefaultAccessRole, got.Access.Role)
	assert.Equal(t, configDefaultMode, got.Mode)
}

func TestConfigAdd_TopologyFlags_RoundTrip(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "ceph",
		"--vxlan-tag", "5040", "--cidr", "10.140.0.0/16",
		"--nodes", "3", "--qdevice", "never",
		"--osd-disks", "2", "--osd-disk-gb", "100",
	)
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["ceph"]
	require.NotNil(t, got)
	assert.Equal(t, 3, config.EffectiveTopologyNodes(got.Topology))
	assert.Equal(t, config.QdeviceNever, got.Topology.Qdevice)
	assert.Equal(t, 2, config.OSDDiskCount(got.Storage))
	assert.Equal(t, 100, config.OSDDiskSizeGB(got.Storage))
	assert.Equal(t, "virtio-scsi-single", got.Storage.Controller)
}

func TestConfigAdd_TopologyOnly_NoOSDFlags(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "trio",
		"--vxlan-tag", "5041", "--cidr", "10.141.0.0/16",
		"--nodes", "3", "--qdevice", "never",
	)
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "labs.d", "trio.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "\n  osd_disks:")

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["trio"]
	require.NotNil(t, got)
	assert.Equal(t, 3, config.EffectiveTopologyNodes(got.Topology))
	assert.Equal(t, config.QdeviceNever, got.Topology.Qdevice)
	assert.Nil(t, got.Storage.OSDDisks)
}

// TestConfigAdd_DerivedRefquotaCoversOSDDisks is P9's own acceptance case:
// leaving --refquota-gb unset while adding a multi-node lab with OSD disks
// must not persist the flat 480G schema default (configSchemaDefaultLab),
// which under-provisions a multi-node + OSD lab enough to hit ENOSPC mid
// `pmx lab create` (create.go's dataset -o refquota=... comes straight from
// this written value). The written refquota_gb must instead be
// config.EffectiveRefquotaGB's derived total: 3 nodes * 264G/node +
// 3 nodes * 2 disks * 100G/disk = 792 + 600 = 1392.
func TestConfigAdd_DerivedRefquotaCoversOSDDisks(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "sizing",
		"--vxlan-tag", "5042", "--cidr", "10.142.0.0/16",
		"--nodes", "3", "--osd-disks", "2", "--osd-disk-gb", "100",
	)
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)

	got := labs["sizing"]
	require.NotNil(t, got)
	assert.Equal(t, 1392, got.Storage.RefquotaGB)
}

func TestConfigAdd_InvalidNodes_RefusedBeforeWrite(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "badnodes",
		"--vxlan-tag", "5043", "--cidr", "10.143.0.0/16", "--nodes", "7")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nodes")

	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "badnodes.yaml"))
	assert.True(t, os.IsNotExist(statErr), "invalid topology must refuse before any write")
}

func TestConfigAdd_InvalidQdevice_Refused(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "badqdev",
		"--vxlan-tag", "5044", "--cidr", "10.144.0.0/16", "--qdevice", "sometimes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "qdevice")

	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "badqdev.yaml"))
	assert.True(t, os.IsNotExist(statErr), "invalid topology must refuse before any write")
}

func TestConfigAdd_OSDDisksWithoutSize_Refused(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "badosd",
		"--vxlan-tag", "5045", "--cidr", "10.145.0.0/16", "--osd-disks", "2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "osd_disks.size_gb")

	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "badosd.yaml"))
	assert.True(t, os.IsNotExist(statErr), "invalid storage must refuse before any write")
}

func TestConfigAdd_RefusesExistingFileWithoutForce(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "delta", "--vxlan-tag", "5003", "--cidr", "10.110.0.0/16")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "add", "delta", "--vxlan-tag", "5003", "--cidr", "10.110.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already")
}

func TestConfigAdd_RefusesAlreadyResolvingInlineName(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{
		LabsDir: "labs.d",
		Labs: map[string]*config.Lab{
			"epsilon": {Mode: "nested"},
		},
	})

	_, err := runConfigCmd(t, cfgPath, "add", "epsilon", "--vxlan-tag", "5004", "--cidr", "10.111.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already resolves")

	// The file must not have been written since the refusal fired first.
	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "epsilon.yaml"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestConfigAdd_ForceWritesDespiteExistingFile(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "zeta", "--vxlan-tag", "5005", "--cidr", "10.112.0.0/16")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "add", "zeta",
		"--vxlan-tag", "5005", "--cidr", "10.112.0.0/16", "--vcpu", "32", "--force")
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)
	assert.Equal(t, 32, labs["zeta"].Compute.VCPU)
}

func TestConfigAdd_RejectsPeppiPatternInName(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "peppiprd",
		"--vnet-id", "peppi01", "--vxlan-tag", "5006", "--cidr", "10.113.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "peppi guard")
	assert.Contains(t, err.Error(), "peppiprd")

	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "peppiprd.yaml"))
	assert.True(t, os.IsNotExist(statErr), "guard refusal must fire before any write")
}

func TestConfigAdd_RejectsPeppiPatternInVnetID(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "eta",
		"--vnet-id", "peppivn0", "--vxlan-tag", "5007", "--cidr", "10.114.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "peppi guard")
}

func TestConfigAdd_RejectsPeppiPatternInPool(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "iota",
		"--pool", "team-peppiprd-pool",
		"--vxlan-tag", "5009", "--cidr", "10.117.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "peppi guard")

	_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "iota.yaml"))
	assert.True(t, os.IsNotExist(statErr), "guard refusal must fire before any write")
}

func TestConfigAdd_RequiresVxlanTag(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "theta", "--cidr", "10.116.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vxlan-tag")
}

func TestConfigAdd_RequiresCIDR(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "iota", "--vxlan-tag", "5009")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cidr")
}

func TestConfigAdd_RejectsInvalidCIDR(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "kappa", "--vxlan-tag", "5011", "--cidr", "not-a-cidr")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid")
}

func TestConfigAdd_RejectsVnetIDTooLong(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "lambda",
		"--vnet-id", "waytoolongvnetid", "--vxlan-tag", "5012", "--cidr", "10.117.0.0/16")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vnet-id")
}

// configAddResolvedVnetID reloads the config at cfgPath and returns the
// resolved vnet ID of the named lab, so a test can check what `config add`
// wrote through the same loader every other verb uses.
func configAddResolvedVnetID(t *testing.T, cfgPath, lab string) string {
	t.Helper()
	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	labs, err := config.ResolveLabs(cfg, cfgPath)
	require.NoError(t, err)
	require.Contains(t, labs, lab)
	return labs[lab].Network.VnetID
}

// TestConfigAdd_DerivesValidVnetIDFromName covers the lab names that used to
// write an invalid default: a hyphenated name and a name longer than 8
// characters. Each must derive a valid ID, drop the disallowed characters,
// truncate, and write it into the lab file.
func TestConfigAdd_DerivesValidVnetIDFromName(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"art-az1", "artaz1"},
		{"pve-cpi", "pvecpi"},
		{"wayneeseguin", "wayneese"},
		{"a-very-long-lab-name", "averylon"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

			_, err := runConfigCmd(t, cfgPath, "add", tc.name,
				"--vxlan-tag", strconv.Itoa(5100+i), "--cidr", "10.140.0.0/16")
			require.NoError(t, err)

			got := configAddResolvedVnetID(t, cfgPath, tc.name)
			assert.Equal(t, tc.want, got)
			assert.True(t, config.ValidVnetID(got))
		})
	}
}

// TestConfigAdd_DerivedVnetIDCollidesWithAnotherLab_NamesFlag covers two lab
// names that derive the same vnet ID ("art-az1" and "artaz1" both give
// "artaz1"): the second add must refuse, name the lab that holds the ID, and
// name --vnet-id, and passing --vnet-id must then succeed.
func TestConfigAdd_DerivedVnetIDCollidesWithAnotherLab_NamesFlag(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "art-az1", "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "add", "artaz1", "--vxlan-tag", "5112", "--cidr", "10.212.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, "--vnet-id")
	assert.ErrorContains(t, err, `"artaz1"`)
	assert.ErrorContains(t, err, `"art-az1"`)

	labsDir := filepath.Join(filepath.Dir(cfgPath), "labs.d")
	_, statErr := os.Stat(filepath.Join(labsDir, "artaz1.yaml"))
	assert.True(t, os.IsNotExist(statErr), "a refused add must not write the lab file")

	_, err = runConfigCmd(t, cfgPath, "add", "artaz1",
		"--vnet-id", "artaz9", "--vxlan-tag", "5112", "--cidr", "10.212.0.0/16")
	require.NoError(t, err)
	assert.Equal(t, "artaz9", configAddResolvedVnetID(t, cfgPath, "artaz1"))
}

// TestConfigAdd_ExplicitVnetIDCollides_NamesFlag covers an explicit --vnet-id
// that another lab already uses: the refusal points at --vnet-id as the
// source, not at the lab name.
func TestConfigAdd_ExplicitVnetIDCollides_NamesFlag(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "first", "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "add", "second",
		"--vnet-id", "first", "--vxlan-tag", "5112", "--cidr", "10.212.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, "from --vnet-id")
	assert.ErrorContains(t, err, `lab "first"`)
}

// TestConfigAdd_VnetIDCollidesWithAnotherLabsExtraVnet covers a new lab whose
// primary vnet ID equals an extra network.vnets[] ID of an existing lab.
// PVE's vnet namespace is cluster-wide, so config add refuses it, naming the
// lab and the key that holds the ID, and writes no lab file. The lab name
// "pvecpist" derives the ID with no --vnet-id, and an explicit --vnet-id is
// refused the same way.
func TestConfigAdd_VnetIDCollidesWithAnotherLabsExtraVnet(t *testing.T) {
	existing := &config.Lab{Mode: "nested", Network: config.LabNetwork{
		Vnets: []config.LabVnet{{ID: "pvecpist"}},
	}}

	for name, args := range map[string][]string{
		"derived from the lab name": {"add", "pvecpist"},
		"explicit --vnet-id":        {"add", "other", "--vnet-id", "pvecpist"},
	} {
		t.Run(name, func(t *testing.T) {
			cfgPath := writeConfigCmdYAML(t, &config.Config{
				LabsDir: "labs.d",
				Labs:    map[string]*config.Lab{"pve-cpi": existing},
			})

			full := append(args, "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
			_, err := runConfigCmd(t, cfgPath, full...)
			require.Error(t, err)
			assert.ErrorContains(t, err, `vnet ID "pvecpist"`)
			assert.ErrorContains(t, err, `lab "pve-cpi"`)
			assert.ErrorContains(t, err, "network.vnets[0].id")
			assert.ErrorContains(t, err, "--vnet-id")

			entries, readErr := os.ReadDir(filepath.Join(filepath.Dir(cfgPath), "labs.d"))
			if readErr == nil {
				assert.Empty(t, entries, "no lab file is written")
			}
		})
	}
}

// TestConfigVnetIDCollision_WithinTheNewLab covers a lab definition whose own
// extra vnet repeats its primary ID, which no other lab is involved in.
func TestConfigVnetIDCollision_WithinTheNewLab(t *testing.T) {
	lab := &config.Lab{Network: config.LabNetwork{
		VnetID: "wayne",
		Vnets:  []config.LabVnet{{ID: "storage"}, {ID: "wayne"}},
	}}

	err := configVnetIDCollision(nil, nil, "wayne", lab, false)
	require.Error(t, err)
	assert.ErrorContains(t, err, `vnet ID "wayne" is named twice by this lab`)
	assert.ErrorContains(t, err, "network.vnets[1].id")

	lab.Network.Vnets[1].ID = "work"
	require.NoError(t, configVnetIDCollision(nil, nil, "wayne", lab, false))
}

// TestConfigAdd_ForceRewriteOfSameLabIsNotACollision covers re-adding a lab
// with --force: the lab's own existing vnet ID is not another lab's.
func TestConfigAdd_ForceRewriteOfSameLabIsNotACollision(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "art-az1", "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
	require.NoError(t, err)

	_, err = runConfigCmd(t, cfgPath, "add", "art-az1", "--force", "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
	require.NoError(t, err)
	assert.Equal(t, "artaz1", configAddResolvedVnetID(t, cfgPath, "art-az1"))
}

// TestConfigAdd_NameWithNoDerivableVnetID_NamesFlag covers a lab name that
// leaves fewer than 2 usable characters: there is no valid default, so the
// error names --vnet-id and states the rule, and --vnet-id then works.
func TestConfigAdd_NameWithNoDerivableVnetID_NamesFlag(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "1-2", "--vxlan-tag", "5120", "--cidr", "10.150.0.0/16")
	require.Error(t, err)
	assert.ErrorContains(t, err, "--vnet-id")
	assert.ErrorContains(t, err, config.VnetIDRule)

	_, err = runConfigCmd(t, cfgPath, "add", "1-2",
		"--vnet-id", "lab12", "--vxlan-tag", "5120", "--cidr", "10.150.0.0/16")
	require.NoError(t, err)
	assert.Equal(t, "lab12", configAddResolvedVnetID(t, cfgPath, "1-2"))
}

// TestConfigAdd_ExplicitVnetIDValid_Kept covers an explicit --vnet-id on a
// lab whose name would derive something else: the explicit value wins
// verbatim.
func TestConfigAdd_ExplicitVnetIDValid_Kept(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "art-az1",
		"--vnet-id", "artaz1x", "--vxlan-tag", "5111", "--cidr", "10.211.0.0/16")
	require.NoError(t, err)
	assert.Equal(t, "artaz1x", configAddResolvedVnetID(t, cfgPath, "art-az1"))
}

// TestConfigAdd_InvalidExplicitVnetID_NamesFlagAndRule covers each way an
// explicit --vnet-id can break PVE's rule: a hyphen, a leading digit, one
// character, and more than 8 characters. The error names the flag, quotes the
// value, and states the rule, and no lab file is written.
func TestConfigAdd_InvalidExplicitVnetID_NamesFlagAndRule(t *testing.T) {
	for _, bad := range []string{"art-az1", "1abc", "a", "waytoolongvnetid", "ab_cd"} {
		t.Run(bad, func(t *testing.T) {
			cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

			_, err := runConfigCmd(t, cfgPath, "add", "wayne",
				"--vnet-id", bad, "--vxlan-tag", "5130", "--cidr", "10.160.0.0/16")
			require.Error(t, err)
			assert.ErrorContains(t, err, "--vnet-id "+strconv.Quote(bad))
			assert.ErrorContains(t, err, config.VnetIDRule)

			_, statErr := os.Stat(filepath.Join(filepath.Dir(cfgPath), "labs.d", "wayne.yaml"))
			assert.True(t, os.IsNotExist(statErr))
		})
	}
}

func TestConfigAdd_RejectsNonPositiveVCPU(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "mu",
		"--vxlan-tag", "5013", "--cidr", "10.118.0.0/16", "--vcpu", "0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vcpu")
}

func TestConfigAdd_NeverWritesPasswordKey(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{
		LabsDir:             "labs.d",
		DefaultUserPassword: fakeDefaultUserPassword,
	})

	_, err := runConfigCmd(t, cfgPath, "add", "nu", "--vxlan-tag", "5014", "--cidr", "10.119.0.0/16")
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), "labs.d", "nu.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, strings.ToLower(string(data)), "password")
	assert.NotContains(t, string(data), fakeDefaultUserPassword)
}

func TestConfigShow_InlineLab_ProvenanceIsInline(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{
		Labs: map[string]*config.Lab{
			"alpha": cleanLab("alpha"),
		},
	})

	out, err := runConfigCmd(t, cfgPath, "show", "alpha")
	require.NoError(t, err)
	assert.Contains(t, out, "config.yml (inline)")
	assert.Contains(t, out, "labalpha")
}

// TestConfigShow_ZoneNameTooLong_Refused covers `config show` against a lab
// whose zone_name is one character past PVE's eight-character SDN zone ID
// limit: it is refused with the field and the rule, not printed as if valid.
func TestConfigShow_ZoneNameTooLong_Refused(t *testing.T) {
	lab := cleanLab("alpha")
	lab.Network.ZoneName = "labsvxlan"
	lab.Network.ZoneType = "vxlan"
	cfgPath := writeConfigCmdYAML(t, &config.Config{Labs: map[string]*config.Lab{"alpha": lab}})

	_, err := runConfigCmd(t, cfgPath, "show", "alpha")
	require.Error(t, err)
	assert.ErrorContains(t, err, "network.zone_name")
	assert.ErrorContains(t, err, `"labsvxlan"`)
	assert.ErrorContains(t, err, "2-8 characters")
}

func TestConfigShow_FileLab_ProvenanceNamesFile(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{LabsDir: "labs.d"})

	_, err := runConfigCmd(t, cfgPath, "add", "omicron", "--vxlan-tag", "5015", "--cidr", "10.120.0.0/16")
	require.NoError(t, err)

	wantPath := filepath.Join(filepath.Dir(cfgPath), "labs.d", "omicron.yaml")
	out, err := runConfigCmd(t, cfgPath, "show", "omicron")
	require.NoError(t, err)
	assert.Contains(t, out, wantPath)
}

func TestConfigShow_UnknownName_HelpfulError(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{
		Labs: map[string]*config.Lab{
			"alpha": cleanLab("alpha"),
		},
	})

	_, err := runConfigCmd(t, cfgPath, "show", "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"missing" not found`)
	assert.Contains(t, err.Error(), "alpha")
}

func TestConfigShow_OutputJSON_RendersValidJSON(t *testing.T) {
	cfgPath := writeConfigCmdYAML(t, &config.Config{
		Labs: map[string]*config.Lab{
			"alpha": cleanLab("alpha"),
		},
	})

	out, err := runConfigCmdWithOutput(t, cfgPath, "json", "show", "alpha")
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &decoded), "output must be valid JSON: %s", out)
}

// runConfigCmdWithOutput is runConfigCmd extended with an explicit
// --output/-o value, for the one test that must assert against a specific
// non-default render format.
func runConfigCmdWithOutput(t *testing.T, cfgPath, format string, args ...string) (string, error) {
	t.Helper()

	t.Setenv("PMX_OUTPUT", "table")
	t.Setenv("PMX_NODE", "")
	t.Setenv("PMX_CONTEXT", "")

	root, cleanup := cli.NewRootCmd("pmx")
	defer cleanup()
	root.SetContext(context.Background())
	root.AddCommand(newConfigCmd())

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)

	full := append([]string{"--config", cfgPath, "--output", format, "config"}, args...)
	root.SetArgs(full)
	err := root.Execute()
	return buf.String(), err
}
