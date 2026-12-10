package lab

import (
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/peppi"
)

// configDefaultLabsDirName is the labs_dir basename used when neither
// --labs-dir nor config.yml's labs_dir key supplies one, resolved relative
// to the config file's own directory.
const configDefaultLabsDirName = "labs.d"

// Schema defaults applied by `pmx lab config add` before flag overrides.
// These mirror the standard per-member lab shape, not the "pmx" or
// "pipelines" outliers.
const (
	configDefaultMode        = "nested"
	configDefaultVCPU        = 16
	configDefaultMemoryMinGB = 32
	configDefaultMemoryMaxGB = 96
	configDefaultOSDiskGB    = 64
	configDefaultDataDiskGB  = 400
	configDefaultRefquotaGB  = 480
	configDefaultAccessRole  = "PVEVMUser"
)

// newConfigCmd builds the `pmx lab config` parent command and its
// init/add/show sub-commands. Every sub-command is local-only: they read
// and write config.yml and labs_dir files but never build or call a
// Proxmox API client (see each sub-command's noClient annotation).
func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Scaffold, write, and inspect local lab definition files",
		Long: "Manage the lab definitions `pmx lab` resolves against:\n\n" +
			"  * init   scaffold a labs_dir with a commented example\n" +
			"  * add    write a new lab definition from flags\n" +
			"  * show   inspect a resolved lab and where it came from\n\n" +
			"Every sub-command here operates on the local filesystem and config.yml only. " +
			"None of them build or call a Proxmox API client.",
	}
	cmd.AddCommand(newConfigInitCmd(), newConfigAddCmd(), newConfigShowCmd())
	return cmd
}

// configResolveLabsDir resolves the effective labs_dir for the init/add
// sub-commands: an explicit --labs-dir flag wins, then the config file's own
// labs_dir key, then configDefaultLabsDirName. A relative result is resolved
// against the directory containing the active config file, matching
// config.ResolveLabSet's own glob-resolution base.
func configResolveLabsDir(deps *cli.Deps, flagValue string) string {
	dir := flagValue
	if dir == "" {
		dir = deps.Cfg.LabsDir
	}
	if dir == "" {
		dir = configDefaultLabsDirName
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(filepath.Dir(deps.ConfigPath), dir)
}

// configSchemaDefaultLab returns a Lab named name populated with the config
// add schema defaults documented above. Fields with no sensible fleet-wide
// default (network.vxlan_tag, network.cidr, dns.zone, network.mgmt) are left
// at their zero value: vxlan_tag and cidr are required overrides (see
// validateConfigAddLab), while dns.zone and network.mgmt have no add flag at
// all and are left for the operator to fill in by hand afterward.
func configSchemaDefaultLab(name string) *config.Lab {
	return &config.Lab{
		Name: name,
		Mode: configDefaultMode,
		Network: config.LabNetwork{
			// DeriveVnetID is the same derivation the config loader applies to a
			// lab that leaves network.vnet_id unset, so a lab written here
			// without --vnet-id resolves to the same ID either way. It is ""
			// when the name holds no usable characters, which
			// validateConfigAddLab turns into an error naming --vnet-id.
			VnetID:    config.DeriveVnetID(name),
			VnetAlias: "lab-" + name,
			// ZoneName/ZoneType are written explicitly, at the same values
			// EffectiveZoneName/EffectiveZoneType would resolve them to, so a
			// generated lab file states which zone it joins instead of leaving
			// it to a default the reader has to know. ZonePeers stays unset:
			// it is meaningful only for a "vxlan" zone.
			ZoneName: config.DefaultZoneName,
			ZoneType: config.DefaultZoneType,
			MTU:      1450,
		},
		Compute: config.LabCompute{
			VCPU:     configDefaultVCPU,
			CPUType:  "host",
			NUMA:     true,
			Machine:  "q35",
			Firmware: "ovmf",
			Memory: config.LabMemory{
				MinGB: configDefaultMemoryMinGB,
				MaxGB: configDefaultMemoryMaxGB,
			},
		},
		Storage: config.LabStorage{
			Pool:       "tank",
			OSDiskGB:   configDefaultOSDiskGB,
			DataDiskGB: configDefaultDataDiskGB,
			RefquotaGB: configDefaultRefquotaGB,
			Controller: "virtio-scsi-single",
			IOThread:   true,
			Discard:    true,
			SSD:        true,
		},
		Provisioning: config.LabProvisioning{
			Mode:           "answer-toml",
			AnswerTemplate: "templates/answer.toml.tmpl",
		},
		Access: config.LabAccess{
			Realm: "pve",
			Pool:  "lab-" + name,
			Role:  configDefaultAccessRole,
		},
	}
}

// configExampleLab returns a fully-populated Lab, documenting every lab schema
// field with realistic example values, for `pmx lab config init` to
// render into labs_dir/example.yaml. It intentionally does not correspond to
// any real lab assignment.
func configExampleLab() *config.Lab {
	return &config.Lab{
		Name:  "example",
		Mode:  "nested",
		Owner: "member@pve",
		Network: config.LabNetwork{
			VnetID:    "example",
			VnetAlias: "lab-example",
			// The zone keys are shown at their defaults rather than at a
			// vxlan zone's values: "labs"/"simple" is the deployed shape, and
			// zone_peers — meaningful only for a "vxlan" zone — is documented
			// by the template's comment instead, since rendering it beside
			// zone_type "simple" would describe a lab that cannot exist.
			ZoneName: config.DefaultZoneName,
			ZoneType: config.DefaultZoneType,
			VxlanTag: 5001,
			CIDR:     "10.108.0.0/16",
			Mgmt: config.LabMgmt{
				Subnet:  "10.108.0.0/24",
				HostIP:  "10.108.0.10",
				Gateway: "10.108.0.1",
			},
			BoshBloc: "10.108.16.0/20",
			MTU:      1450,
			// Vnets/HostNICs/NestedNetwork document the multi-bond nested
			// topology fields (P1-T11): two extra outer vnets (storage,
			// workload), the qm NICs that attach to them, and the matching
			// in-guest bonds plus an inner client-VLAN zone on the
			// vlan-aware workload bridge. A lab with none of these keys set
			// still resolves exactly as it does today (single NIC, no
			// bonds) — this example exists to document the shape, not to
			// imply it is required.
			Vnets: []config.LabVnet{
				{ID: "examplst", Alias: "lab-example-storage", Tag: 5002,
					CIDR: "10.108.32.0/24", Gateway: "10.108.32.1", Purpose: "storage"},
				{ID: "examplwk", Alias: "lab-example-workload", Tag: 5003, Purpose: "workload"},
			},
			HostNICs: []config.LabHostNIC{
				{Index: 1, VnetID: "example"},  // bond0 2nd member (mgmt)
				{Index: 2, VnetID: "examplst"}, // bond1 1st member (storage)
				{Index: 3, VnetID: "examplst"}, // bond1 2nd member
				{Index: 4, VnetID: "examplwk"}, // bond2 1st member (workload)
				{Index: 5, VnetID: "examplwk"}, // bond2 2nd member
			},
			NestedNetwork: config.LabNestedNetwork{
				Bonds: []config.LabNestedBond{
					{Name: "bond0", NICs: []string{"nic0", "nic1"},
						Mode: config.NestedBondModeActiveBackup, Primary: "nic0", Bridge: "vmbr0"},
					{Name: "bond1", NICs: []string{"nic2", "nic3"},
						Mode: config.NestedBondModeActiveBackup, Primary: "nic2", Bridge: "vmbr1"},
					{Name: "bond2", NICs: []string{"nic4", "nic5"},
						Mode: config.NestedBondModeActiveBackup, Primary: "nic4", Bridge: "vmbr2", VlanAware: true},
				},
				VlanZone: &config.LabNestedVlanZone{
					Bridge:   "vmbr2",
					ZoneName: "clivlan",
					Vnets: []config.LabNestedVlanVnet{
						{ID: "cli40", Alias: "client-vlan40", Tag: 40, CIDR: "10.61.136.0/24", Gateway: "10.61.136.1"},
						{ID: "cli38", Alias: "client-vlan38", Tag: 38, CIDR: "10.61.137.0/24", Gateway: "10.61.137.1"},
						{ID: "cli59", Alias: "client-vlan59", Tag: 59, CIDR: "10.61.138.0/24", Gateway: "10.61.138.1"},
						{ID: "cli60", Alias: "client-vlan60", Tag: 60, CIDR: "10.61.139.0/24", Gateway: "10.61.139.1"},
					},
				},
			},
		},
		Compute: config.LabCompute{
			VCPU:     configDefaultVCPU,
			CPUType:  "host",
			NUMA:     true,
			Machine:  "q35",
			Firmware: "ovmf",
			Memory: config.LabMemory{
				MinGB: configDefaultMemoryMinGB,
				MaxGB: configDefaultMemoryMaxGB,
			},
		},
		Storage: config.LabStorage{
			Pool:       "tank",
			OSDiskGB:   configDefaultOSDiskGB,
			DataDiskGB: configDefaultDataDiskGB,
			RefquotaGB: configDefaultRefquotaGB,
			// NFSQuotaGB documents the shape only; left at config.DefaultNFSQuotaGB's
			// value explicitly (rather than 0/omitted) so the rendered example.yaml
			// shows the field in use, even though a real lab may safely leave it unset.
			NFSQuotaGB: config.DefaultNFSQuotaGB,
			Controller: "virtio-scsi-single",
			IOThread:   true,
			Discard:    true,
			SSD:        true,
			// OSDDisks documents storage.osd_disks' shape: extra whole-raw-device
			// disks per node for nested Ceph OSDs. The writer's block comment
			// (appendLabOSDDisksBlock) carries the full explanation; this
			// example value is just realistic enough to show the two keys in
			// use together.
			OSDDisks: &config.LabOSDDisks{Count: 2, SizeGB: 100},
		},
		DNS: config.LabDNS{
			Zone: "example.lab.fivetwenty.io",
		},
		Provisioning: config.LabProvisioning{
			Mode:           "answer-toml",
			AnswerTemplate: "templates/answer.toml.tmpl",
			SSHKeys:        []string{"~/.ssh/example-lab.pub"},
		},
		Access: config.LabAccess{
			Realm: "pve",
			Pool:  "lab-example",
			Role:  configDefaultAccessRole,
		},
		// Topology documents the multi-node lab shape: node count and qdevice
		// policy. The writer's block comment (appendLabTopologyBlock) carries
		// the full explanation; a single-node lab (today's default) simply
		// omits this field entirely.
		Topology: config.LabTopology{
			Nodes:   3,
			Qdevice: config.QdeviceNever,
		},
	}
}

// newConfigInitCmd builds `pmx lab config init`.
func newConfigInitCmd() *cobra.Command {
	var (
		labsDirFlag string
		force       bool
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Scaffold labs_dir with a commented example lab",
		Long: "Ensure the lab include directory exists (0700) and write a fully-commented " +
			"example.yaml to it, documenting every lab schema field: ready to copy by hand, " +
			"or to use as a starting point for `pmx lab config add`.\n\n" +
			"Never rewrites config.yml. If labs_dir is not already set there, the one line to " +
			"add is printed rather than written for you, so config.yml's comments are never " +
			"lost to a struct-marshal rewrite.",
		Example: `  pmx lab config init
  pmx lab config init --labs-dir ~/labs.d
  pmx lab config init --force`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			dir := configResolveLabsDir(deps, labsDirFlag)

			path, err := config.WriteLabFile(dir, configExampleLab(), force)
			if err != nil {
				return fmt.Errorf("lab config init: %w", err)
			}

			msg := fmt.Sprintf("Wrote example lab template to %s.", path)
			if deps.Cfg.LabsDir == "" {
				keyValue := labsDirFlag
				if keyValue == "" {
					keyValue = configDefaultLabsDirName + "/"
				}
				msg += fmt.Sprintf(
					"\nAdd `labs_dir: %s` to %s to include every lab under %s automatically.",
					keyValue, deps.ConfigPath, dir)
			}

			return deps.Out.Render(cmd.OutOrStdout(), output.Result{Message: msg}, deps.Format)
		},
	}

	cmd.Flags().StringVar(&labsDirFlag, "labs-dir", "",
		"directory for lab include files (default: labs_dir from config.yml, or labs.d/ relative to it)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing example.yaml")

	cmd.Annotations = map[string]string{"noClient": "true"}
	return cmd
}

// newConfigAddCmd builds `pmx lab config add <name>`.
func newConfigAddCmd() *cobra.Command {
	var (
		labsDirFlag  string
		force        bool
		vnetID       string
		vxlanTag     int
		cidr         string
		vcpu         int
		memoryMaxGB  int
		dataDiskGB   int
		refquotaGB   int
		owner        string
		pool         string
		role         string
		mode         string
		addNodes     int
		addQdevice   string
		addOSDDisks  int
		addOSDDiskGB int
	)

	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Write a new lab definition to labs_dir",
		Long: "Build a lab definition from schema defaults plus any flag overrides, and write " +
			"it to a file named after the lab inside labs_dir.\n\n" +
			"It refuses to overwrite an existing file at that path, and refuses when the name " +
			"is already defined in the current config (inline, or another included file), " +
			"even by a misconfigured lab, unless --force.\n\n" +
			"Another lab's misconfiguration never blocks the write. The new lab's vnet IDs are " +
			"still checked against every lab whose config parses, misconfigured ones included.\n\n" +
			"The written file never carries default_user_password: Lab has no such field, so a " +
			"per-lab file cannot leak the fleet's bootstrap secret.",
		Example: `  pmx lab config add wayne --vnet-id wayne --vxlan-tag 5001 --cidr 10.108.0.0/16
  pmx lab config add pipeline --vxlan-tag 5008 --cidr 10.115.0.0/16 --vcpu 24 --role PVEVMUser`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			name := strings.TrimSpace(args[0])
			if name == "" {
				return fmt.Errorf("lab config add: name is required")
			}

			lab := configSchemaDefaultLab(name)
			flags := cmd.Flags()
			if flags.Changed("vnet-id") {
				lab.Network.VnetID = vnetID
			}
			if flags.Changed("vxlan-tag") {
				lab.Network.VxlanTag = vxlanTag
			}
			if flags.Changed("cidr") {
				lab.Network.CIDR = cidr
			}
			if flags.Changed("vcpu") {
				lab.Compute.VCPU = vcpu
			}
			if flags.Changed("memory-max-gb") {
				lab.Compute.Memory.MaxGB = memoryMaxGB
			}
			if flags.Changed("data-disk-gb") {
				lab.Storage.DataDiskGB = dataDiskGB
			}
			if flags.Changed("nodes") {
				lab.Topology.Nodes = addNodes
			}
			if flags.Changed("qdevice") {
				lab.Topology.Qdevice = addQdevice
			}
			if flags.Changed("osd-disks") || flags.Changed("osd-disk-gb") {
				lab.Storage.OSDDisks = &config.LabOSDDisks{Count: addOSDDisks, SizeGB: addOSDDiskGB}
				// config add has no --controller flag, so the schema default
				// ("virtio-scsi-single") already satisfies ValidateStorage's
				// controller requirement for OSD disks; this guard only
				// matters if a future flag or default ever leaves it empty.
				if flags.Changed("osd-disks") && lab.Storage.Controller == "" {
					lab.Storage.Controller = "virtio-scsi-single"
				}
			}
			if flags.Changed("refquota-gb") {
				lab.Storage.RefquotaGB = refquotaGB
			} else {
				// No explicit refquota: zero out the schema default first —
				// EffectiveRefquotaGB treats a positive RefquotaGB as
				// authoritative and returns it unchanged, so leaving
				// configSchemaDefaultLab's flat 480 in place here would defeat
				// the recompute — then derive the real value from the
				// topology/OSD flags just applied above, rather than baking
				// in a default that does not account for multi-node fan-out
				// or OSD disk space.
				lab.Storage.RefquotaGB = 0
				lab.Storage.RefquotaGB = config.EffectiveRefquotaGB(lab)
			}
			if flags.Changed("owner") {
				lab.Owner = owner
			}
			if flags.Changed("pool") {
				lab.Access.Pool = pool
			}
			if flags.Changed("role") {
				lab.Access.Role = role
			}
			if flags.Changed("mode") {
				lab.Mode = mode
			}

			if err := validateConfigAddLab(lab); err != nil {
				return fmt.Errorf("lab config add %q: %w", name, err)
			}

			// Guard the same full identifier set resolveLabForMutate guards
			// (vnet ID, resolved pool, storage ID, DNS zone, VM name), so a
			// definition that would be refused at deploy time is refused at
			// write time too, not persisted and discovered later.
			target := peppi.Target{
				Names: []string{
					lab.Network.VnetID,
					labPoolID(lab),
					storageID(lab),
					lab.DNS.Zone,
					lab.Name,
				},
			}
			if err := peppi.Guard(target); err != nil {
				return fmt.Errorf("lab config add %q: %w", name, err)
			}

			// Resolve the existing labs once for both the name check and the
			// vnet ID collision check. Another lab's misconfiguration is that
			// lab's own problem and never blocks this write. Only a failure
			// that is not about one lab (a malformed include glob, or a
			// group-readable config holding a password) stops a run without
			// --force. Under --force the checks are then skipped, since there
			// is nothing to compare against.
			set, resolveErr := config.ResolveLabSet(deps.Cfg, deps.ConfigPath)
			if resolveErr != nil && !force {
				return fmt.Errorf("lab config add %q: resolve labs: %w", name, resolveErr)
			}
			if resolveErr == nil {
				// Every lab that parsed holds its vnet IDs, valid or not, and
				// so does every later definition of a duplicated name, so the
				// new lab must not collide with a misconfigured one either.
				err := configVnetIDCollision(set.Parsed(), set.Shadowed, name, lab, flags.Changed("vnet-id"))
				if err != nil {
					return fmt.Errorf("lab config add %q: %w", name, err)
				}
				// A lab file that could not be parsed has vnet IDs nobody can
				// read, so the write proceeds with a note saying the check
				// could not consider it. The note prints after the output.
				notes, flushNotes := deferredNotes(cmd)
				defer flushNotes()
				noteUnparsedLabFiles(notes, set, configVnetUnparsedConsequence)

				if !force {
					if labErr, bad := set.Errors[name]; bad {
						return fmt.Errorf(
							"lab config add %q: a lab named %q is already defined, though misconfigured; "+
								"fix or remove that definition, or pass --force to write anyway. Its error is:\n%w",
							name, name, labErr)
					}
					if _, exists := set.Valid[name]; exists {
						return fmt.Errorf(
							"lab config add %q: a lab named %q already resolves via the current config; "+
								"pass --force to write anyway (any existing inline definition is left untouched, "+
								"which will cause a duplicate-lab error on next resolve until you remove it by hand)",
							name, name)
					}
				}
			}

			dir := configResolveLabsDir(deps, labsDirFlag)
			path, err := config.WriteLabFile(dir, lab, force)
			if err != nil {
				return fmt.Errorf("lab config add %q: %w", name, err)
			}

			msg := fmt.Sprintf("Wrote lab %q to %s.", name, path)
			if lab.DNS.Zone == "" {
				msg += " No --dns-zone flag exists yet: set dns.zone (and network.mgmt, if needed) by hand before deploying."
			}
			return deps.Out.Render(cmd.OutOrStdout(), output.Result{Message: msg}, deps.Format)
		},
	}

	cmd.Flags().StringVar(&labsDirFlag, "labs-dir", "",
		"directory for lab include files (default: labs_dir from config.yml, or labs.d/ relative to it)")
	cmd.Flags().BoolVar(&force, "force", false,
		"overwrite an existing file, or write despite the name already resolving")
	cmd.Flags().StringVar(&vnetID, "vnet-id", "",
		"SDN vnet ID, "+config.VnetIDRule+" (default: derived from the lab name by dropping other characters and truncating to 8)")
	cmd.Flags().IntVar(&vxlanTag, "vxlan-tag", 0,
		"VXLAN tag for the lab's vnet (required; must be unique across labs)")
	cmd.Flags().StringVar(&cidr, "cidr", "",
		"overall subnet CIDR allocated to the lab (required)")
	cmd.Flags().IntVar(&vcpu, "vcpu", configDefaultVCPU, "vCPUs assigned to the lab's VM")
	cmd.Flags().IntVar(&memoryMaxGB, "memory-max-gb", configDefaultMemoryMaxGB,
		"maximum (ballooned) memory in GB")
	cmd.Flags().IntVar(&dataDiskGB, "data-disk-gb", configDefaultDataDiskGB, "data disk size in GB")
	cmd.Flags().IntVar(&refquotaGB, "refquota-gb", configDefaultRefquotaGB,
		"ZFS refquota enforced on the lab's dataset, in GB")
	cmd.Flags().StringVar(&owner, "owner", "",
		`pve user this lab is assigned to ("user@realm"); empty means none`)
	cmd.Flags().StringVar(&pool, "pool", "",
		"pve resource pool for the lab's access grant (derived from the lab name, e.g. lab-wayne, when omitted)")
	cmd.Flags().StringVar(&role, "role", configDefaultAccessRole, "pve role granted to the lab's owner")
	cmd.Flags().StringVar(&mode, "mode", configDefaultMode, `lab mode: "nested" or "hardware"`)
	cmd.Flags().IntVar(&addNodes, "nodes", 0, "number of PVE node VMs (1-5); omit for a single-node lab")
	cmd.Flags().StringVar(&addQdevice, "qdevice", "", "qdevice policy for even node counts: auto or never")
	cmd.Flags().IntVar(&addOSDDisks, "osd-disks", 0, "extra raw OSD disks per node (for nested Ceph)")
	cmd.Flags().IntVar(&addOSDDiskGB, "osd-disk-gb", 0, "size in GiB of each OSD disk")

	cmd.Annotations = map[string]string{"noClient": "true"}
	return cmd
}

// configVnetUnparsedConsequence is what noteUnparsedLabFiles tells the
// operator a lab file of unknown content means for `lab config add`.
const configVnetUnparsedConsequence = "the vnet ID collision check could not consider that lab's vnet IDs"

// configVnetIDCollision reports an error when a vnet ID the lab being written
// names is already named elsewhere. PVE's vnet namespace is cluster-wide, so
// the lab's primary vnet ID may not equal the primary ID or any
// network.vnets[] ID of another lab, and none of its own IDs may repeat within
// the lab. The config loader refuses such a config on the next load, so config
// add refuses it at write time. The lab being written (name) is skipped among
// the existing labs, since --force may overwrite it. explicit says whether
// the primary ID came from --vnet-id or from the lab name, so the message
// points at the right source. Labs are scanned in name order so the lab named
// in the error is deterministic.
func configVnetIDCollision(
	labs map[string]*config.Lab, shadowed []*config.Lab, name string, lab *config.Lab, explicit bool,
) error {
	others := make([]string, 0, len(labs))
	for other := range labs {
		if other != name {
			others = append(others, other)
		}
	}
	sort.Strings(others)

	taken := make(map[string]config.VnetIDUse)
	for _, other := range others {
		for _, use := range config.LabVnetIDUses(other, labs[other]) {
			if _, seen := taken[use.ID]; !seen {
				taken[use.ID] = use
			}
		}
	}
	// The later definitions of a duplicated name hold their vnet IDs too.
	for _, other := range shadowed {
		if other.Name == name {
			continue
		}
		for _, use := range config.LabVnetIDUses(other.Name, other) {
			if _, seen := taken[use.ID]; !seen {
				taken[use.ID] = use
			}
		}
	}

	source := "derived from the lab name"
	if explicit {
		source = "from --vnet-id"
	}
	own := make(map[string]config.VnetIDUse)
	for _, use := range config.LabVnetIDUses(name, lab) {
		if prior, ok := own[use.ID]; ok {
			return fmt.Errorf(
				"vnet ID %q is named twice by this lab (%s and %s); a lab's vnet IDs must all differ (%s)",
				use.ID, prior.Position, use.Position, config.VnetIDRule)
		}
		own[use.ID] = use

		if used, ok := taken[use.ID]; ok {
			if use.Position == "network.vnet_id" {
				return fmt.Errorf(
					"vnet ID %q (%s) is already used by lab %q at %s; "+
						"pass --vnet-id with an ID no other lab uses (%s)",
					use.ID, source, used.Lab, used.Position, config.VnetIDRule)
			}
			return fmt.Errorf(
				"vnet ID %q (%s) is already used by lab %q at %s; give it an ID no other lab uses (%s)",
				use.ID, use.Position, used.Lab, used.Position, config.VnetIDRule)
		}
	}
	return nil
}

// validateConfigAddLab checks the fields `config add` cannot safely leave at
// a fleet-wide default or an unvalidated flag value: the vnet ID's format,
// mode's enum, and every numeric/CIDR field that would otherwise silently
// write a non-functional lab definition to disk.
func validateConfigAddLab(lab *config.Lab) error {
	if lab.Network.VnetID == "" {
		return fmt.Errorf(
			"no valid vnet ID can be derived from the lab name %q; pass --vnet-id (%s)",
			lab.Name, config.VnetIDRule)
	}
	if !config.ValidVnetID(lab.Network.VnetID) {
		return fmt.Errorf("--vnet-id %q is not a valid vnet ID; it must be %s",
			lab.Network.VnetID, config.VnetIDRule)
	}

	if lab.Mode != "nested" && lab.Mode != "hardware" {
		return fmt.Errorf(`mode %q must be "nested" or "hardware"`, lab.Mode)
	}

	if lab.Network.VxlanTag <= 0 {
		return fmt.Errorf("--vxlan-tag is required and must be > 0")
	}

	if lab.Network.CIDR == "" {
		return fmt.Errorf("--cidr is required")
	}
	if _, _, err := net.ParseCIDR(lab.Network.CIDR); err != nil {
		return fmt.Errorf("cidr %q is invalid: %w", lab.Network.CIDR, err)
	}
	if issues := labNetworkPlanIssues(lab.Network); len(issues) > 0 {
		return fmt.Errorf("network plan is incoherent:\n  %s", strings.Join(issues, "\n  "))
	}

	// labNestedNetworkPlanIssues (config.ValidateNestedNetwork) may report
	// warning-class issues alongside hard errors — currently only D-04's
	// 802.3ad non-functionality note, prefixed "warning: " — for a bond mode
	// an operator may legitimately author for later real-hardware parity.
	// Only hard errors refuse the write here; `add` has no flags that set
	// nested_network today, so this is zero-value (no issues) for every
	// config add call in practice, and only becomes reachable once a future
	// flag or --force-equivalent lets a caller pass a populated
	// NestedNetwork through configSchemaDefaultLab.
	if issues := labNestedNetworkPlanIssues(lab.Name, lab.Network.NestedNetwork); len(issues) > 0 {
		var hardIssues []string
		for _, issue := range issues {
			if !strings.HasPrefix(issue, "warning: ") {
				hardIssues = append(hardIssues, issue)
			}
		}
		if len(hardIssues) > 0 {
			return fmt.Errorf("nested network plan is incoherent:\n  %s", strings.Join(hardIssues, "\n  "))
		}
	}

	if lab.Compute.VCPU <= 0 {
		return fmt.Errorf("vcpu must be > 0, got %d", lab.Compute.VCPU)
	}
	if lab.Compute.Memory.MaxGB <= 0 {
		return fmt.Errorf("memory-max-gb must be > 0, got %d", lab.Compute.Memory.MaxGB)
	}
	if lab.Storage.DataDiskGB <= 0 {
		return fmt.Errorf("data-disk-gb must be > 0, got %d", lab.Storage.DataDiskGB)
	}
	if lab.Storage.RefquotaGB <= 0 {
		return fmt.Errorf("refquota-gb must be > 0, got %d", lab.Storage.RefquotaGB)
	}
	if lab.Storage.NFSQuotaGB < 0 {
		return fmt.Errorf("storage.nfs_quota_gb must be >= 0, got %d", lab.Storage.NFSQuotaGB)
	}

	if issues := config.ValidateTopology(lab.Name, lab.Topology); len(issues) > 0 {
		return fmt.Errorf("topology is invalid:\n  %s", strings.Join(issues, "\n  "))
	}
	if issues := config.ValidateStorage(lab.Name, lab.Storage); len(issues) > 0 {
		return fmt.Errorf("storage is invalid:\n  %s", strings.Join(issues, "\n  "))
	}
	if issues := config.ValidateNodeOverrideStorage(lab.Name, lab); len(issues) > 0 {
		return fmt.Errorf("storage is invalid:\n  %s", strings.Join(issues, "\n  "))
	}

	return nil
}

// newConfigShowCmd builds `pmx lab config show <name>`.
func newConfigShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show a resolved lab and where it came from",
		Long: "Resolve the named lab the same way every other lab verb does (inline " +
			"config.yml plus labs_dir/include files), and render its merged definition " +
			"alongside its provenance: \"config.yml (inline)\", or the path of the file it was " +
			"loaded from.\n\n" +
			"For a misconfigured lab it prints the lab's error on stderr instead, naming where the " +
			"lab is defined and every issue, and exits non-zero. Other labs' errors never affect it.\n\n" +
			"-o/--output (inherited from the root command) selects table, plain, json, or yaml.",
		Example: `  pmx lab config show wayne
  pmx lab config show wayne -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			name := args[0]

			set, err := config.ResolveLabSet(deps.Cfg, deps.ConfigPath)
			if err != nil {
				return fmt.Errorf("lab config show %q: resolve labs: %w", name, err)
			}

			// A misconfigured lab returns its detailed error, naming where it
			// is defined and every issue, rather than a half-valid render. A
			// lab whose only problem is a shared vnet ID renders, followed by
			// a warning about it.
			lab, err := labForVerb(cmd, set, name)
			if err != nil {
				return err
			}
			provenance := set.Provenance[name]

			single := map[string]string{
				"name":          lab.Name,
				"mode":          lab.Mode,
				"owner":         lab.Owner,
				"vnet_id":       lab.Network.VnetID,
				"zone_name":     lab.Network.EffectiveZoneName(),
				"zone_type":     lab.Network.EffectiveZoneType(),
				"vxlan_tag":     strconv.Itoa(lab.Network.VxlanTag),
				"cidr":          lab.Network.CIDR,
				"vcpu":          strconv.Itoa(lab.Compute.VCPU),
				"memory_max_gb": strconv.Itoa(lab.Compute.Memory.MaxGB),
				"data_disk_gb":  strconv.Itoa(lab.Storage.DataDiskGB),
				"refquota_gb":   strconv.Itoa(lab.Storage.RefquotaGB),
				"dns_zone":      lab.DNS.Zone,
				"pool":          lab.Access.Pool,
				"role":          lab.Access.Role,
				"provenance":    provenance,
			}

			res := output.Result{
				Single: single,
				Raw: map[string]any{
					"lab":        lab,
					"provenance": provenance,
				},
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}

	cmd.Annotations = map[string]string{"noClient": "true"}
	return cmd
}
