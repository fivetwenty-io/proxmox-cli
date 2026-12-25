package pdm

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// The Datacenter Manager accepts only a fixed list of guest options, although
// the request types of the client list every option Proxmox VE knows. The flags
// below are limited to that list (QEMU_UPDATE_PROPERTIES and
// LXC_UPDATE_PROPERTIES in its server/src/api/pve/mod.rs).

// remoteGuestChanged returns a pointer to v when flag name was set.
func remoteGuestChanged[T any](fl *pflag.FlagSet, name string, v *T) *T {
	if fl.Changed(name) {
		return v
	}
	return nil
}

// remoteGuestHasChange reports whether any flag that changes the guest was set.
// --node and --digest only say where and under what condition to write.
func remoteGuestHasChange(local *pflag.FlagSet) bool {
	found := false
	local.VisitAll(func(f *pflag.Flag) {
		if f.Changed && !slices.Contains([]string{"node", "digest", "help"}, f.Name) {
			found = true
		}
	})
	return found
}

// remoteGuestUpdateRun checks that a change was requested, calls write, and
// reports success. The server applies the change before it answers, so there
// is no task to wait on.
func remoteGuestUpdateRun(cmd *cobra.Command, kind pveGuestKind, remote, vmid string, write func() error) error {
	if !remoteGuestHasChange(cmd.LocalFlags()) {
		return fmt.Errorf("update %s %s on PVE remote %q: no changes requested: pass at least one option",
			kind.noun, vmid, remote)
	}
	// The client drops an empty list, so the request would change nothing.
	for _, name := range []string{"tags", "delete", "revert"} {
		list, err := cmd.Flags().GetStringSlice(name)
		if err != nil {
			return err
		}
		if cmd.Flags().Changed(name) && len(list) == 0 {
			hint := ""
			if name == "tags" {
				hint = ": use --delete tags to remove all tags"
			}
			return fmt.Errorf("update %s %s on PVE remote %q: --%s is empty%s", kind.noun, vmid, remote, name, hint)
		}
	}
	if err := write(); err != nil {
		return fmt.Errorf("update %s %s on PVE remote %q: %w", kind.noun, vmid, remote, err)
	}
	deps := cli.GetDeps(cmd)
	res := output.Result{Message: fmt.Sprintf("Configuration of %s %s on PVE remote %q updated.",
		kind.noun, vmid, remote)}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

const remoteGuestUpdateLong = "Only the options given are sent. Changes that a running guest cannot apply " +
	"stay pending until it is stopped and started again; 'pending' shows them, and --revert drops them. " +
	"--delete and --revert take option names as 'config' prints them. The memory size cannot be deleted. " +
	"Changing the startup order also needs System.Modify on the remote."

// newPveQemuUpdateCmd builds `pmx pdm pve qemu update <remote> <vmid>`.
func newPveQemuUpdateCmd() *cobra.Command {
	var (
		node, digest, name, description, memory, cpu, ostype, agent, startup, keyboard, startdate string
		tags, del, revert                                                                         []string
		cores, sockets, vcpus, cpuunits, balloon, shares, migrateSpeed                            int64
		cpulimit, migrateDowntime                                                                 float64
		numa, onboot, protection, localtime, allowKsm, autostart, reboot, tdf                     bool
	)
	cmd := &cobra.Command{
		Use:   "update <remote> <vmid>",
		Short: "Change a PVE remote VM's configuration",
		Long: "Change the CPU, memory, and general options, the name, the tags, or the notes of a VM on a " +
			"PVE remote (PUT /pve/remotes/{remote}/qemu/{vmid}/config). The server rejects other options, " +
			"such as disks and network devices. " + remoteGuestUpdateLong,
		Example: `  pmx pdm pve qemu update pve-main 100 --cores 4 --memory 8192
  pmx pdm pve qemu update pve-main 100 --tags web,prod --delete balloon`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, vmid := args[0], args[1]
			fl := cmd.Flags()

			params := &pdmpve.UpdateRemotesQemuConfigParams{
				Node:            remoteGuestChanged(fl, "node", &node),
				Digest:          remoteGuestChanged(fl, "digest", &digest),
				Name:            remoteGuestChanged(fl, "name", &name),
				Description:     remoteGuestChanged(fl, "description", &description),
				Cores:           remoteGuestChanged(fl, "cores", &cores),
				Sockets:         remoteGuestChanged(fl, "sockets", &sockets),
				Vcpus:           remoteGuestChanged(fl, "vcpus", &vcpus),
				Cpu:             remoteGuestChanged(fl, "cpu", &cpu),
				Cpulimit:        remoteGuestChanged(fl, "cpulimit", &cpulimit),
				Cpuunits:        remoteGuestChanged(fl, "cpuunits", &cpuunits),
				Numa:            remoteGuestChanged(fl, "numa", &numa),
				Memory:          remoteGuestChanged(fl, "memory", &memory),
				Balloon:         remoteGuestChanged(fl, "balloon", &balloon),
				Shares:          remoteGuestChanged(fl, "shares", &shares),
				Onboot:          remoteGuestChanged(fl, "onboot", &onboot),
				Startup:         remoteGuestChanged(fl, "startup", &startup),
				Protection:      remoteGuestChanged(fl, "protection", &protection),
				Ostype:          remoteGuestChanged(fl, "ostype", &ostype),
				Agent:           remoteGuestChanged(fl, "agent", &agent),
				Localtime:       remoteGuestChanged(fl, "localtime", &localtime),
				Keyboard:        remoteGuestChanged(fl, "keyboard", &keyboard),
				Startdate:       remoteGuestChanged(fl, "startdate", &startdate),
				AllowKsm:        remoteGuestChanged(fl, "allow-ksm", &allowKsm),
				Autostart:       remoteGuestChanged(fl, "autostart", &autostart),
				Reboot:          remoteGuestChanged(fl, "reboot", &reboot),
				Tdf:             remoteGuestChanged(fl, "tdf", &tdf),
				MigrateDowntime: remoteGuestChanged(fl, "migrate-downtime", &migrateDowntime),
				MigrateSpeed:    remoteGuestChanged(fl, "migrate-speed", &migrateSpeed),
			}
			if fl.Changed("tags") {
				params.Tags = tags
			}
			if fl.Changed("delete") {
				params.Delete = del
			}
			if fl.Changed("revert") {
				params.Revert = revert
			}

			return remoteGuestUpdateRun(cmd, pveGuestQemu, remote, vmid, func() error {
				return deps.PDM.Pve.UpdateRemotesQemuConfig(cmd.Context(), remote, vmid, params)
			})
		},
	}
	f := cmd.Flags()
	pveGuestNodeFlag(cmd, &node)
	f.StringVar(&name, "name", "", "name of the VM")
	f.StringVar(&description, "description", "", "notes of the VM")
	f.StringSliceVar(&tags, "tags", nil, "tags of the VM, replacing the current ones (comma-separated or repeatable)")
	f.Int64Var(&cores, "cores", 0, "number of cores per socket")
	f.Int64Var(&sockets, "sockets", 0, "number of CPU sockets")
	f.Int64Var(&vcpus, "vcpus", 0, "number of hotplugged vCPUs")
	f.StringVar(&cpu, "cpu", "", "emulated CPU type")
	f.Float64Var(&cpulimit, "cpulimit", 0, "limit of CPU usage in cores, 0 for no limit")
	f.Int64Var(&cpuunits, "cpuunits", 0, "CPU weight relative to other guests")
	f.BoolVar(&numa, "numa", false, "enable NUMA")
	f.StringVar(&memory, "memory", "", "memory in MiB")
	f.Int64Var(&balloon, "balloon", 0, "balloon target in MiB, 0 to disable the balloon driver")
	f.Int64Var(&shares, "shares", 0, "memory shares for auto-ballooning")
	f.BoolVar(&onboot, "onboot", false, "start the VM when the node boots")
	f.StringVar(&startup, "startup", "", "startup and shutdown order, such as order=1,up=30")
	f.BoolVar(&protection, "protection", false, "protect the VM and its disks from removal")
	f.StringVar(&ostype, "ostype", "", "guest operating system type, such as l26")
	f.StringVar(&agent, "agent", "", "QEMU guest agent settings, such as enabled=1")
	f.BoolVar(&localtime, "localtime", false, "set the real time clock to local time")
	f.StringVar(&keyboard, "keyboard", "", "keyboard layout of the VNC server")
	f.StringVar(&startdate, "startdate", "",
		"initial date of the real time clock: now, 2006-06-17, or 2006-06-17T16:01:21")
	f.BoolVar(&allowKsm, "allow-ksm", false, "allow merging the VM's memory pages with KSM")
	f.BoolVar(&autostart, "autostart", false, "restart the VM after a crash (currently ignored by Proxmox VE)")
	f.BoolVar(&reboot, "reboot", false, "allow reboots; with --reboot=false the VM exits instead")
	f.BoolVar(&tdf, "tdf", false, "enable the time drift fix")
	f.Float64Var(&migrateDowntime, "migrate-downtime", 0, "maximum tolerated downtime of a migration in seconds")
	f.Int64Var(&migrateSpeed, "migrate-speed", 0, "maximum speed of a migration in MB/s, 0 for no limit")
	f.StringSliceVar(&del, "delete", nil, "options to reset to their defaults (comma-separated or repeatable)")
	f.StringSliceVar(&revert, "revert", nil, "options whose pending change to drop (comma-separated or repeatable)")
	f.StringVar(&digest, "digest", "", "only change if the configuration still has this digest")
	return cmd
}

// newPveLxcUpdateCmd builds `pmx pdm pve lxc update <remote> <vmid>`.
func newPveLxcUpdateCmd() *cobra.Command {
	var (
		node, digest, hostname, description, startup, cmode, timezone string
		tags, del, revert                                             []string
		cores, cpuunits, memory, swap, tty                            int64
		cpulimit                                                      float64
		onboot, protection, console, debug                            bool
	)
	cmd := &cobra.Command{
		Use:   "update <remote> <vmid>",
		Short: "Change a PVE remote container's configuration",
		Long: "Change the CPU, memory, and general options, the hostname, the tags, or the notes of a " +
			"container on a PVE remote (PUT /pve/remotes/{remote}/lxc/{vmid}/config). The server rejects " +
			"other options, such as mount points and network devices. " + remoteGuestUpdateLong,
		Example: `  pmx pdm pve lxc update pve-main 100 --cores 2 --memory 2048
  pmx pdm pve lxc update pve-main 100 --hostname web01 --onboot`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, vmid := args[0], args[1]
			fl := cmd.Flags()

			params := &pdmpve.UpdateRemotesLxcConfigParams{
				Node:        remoteGuestChanged(fl, "node", &node),
				Digest:      remoteGuestChanged(fl, "digest", &digest),
				Hostname:    remoteGuestChanged(fl, "hostname", &hostname),
				Description: remoteGuestChanged(fl, "description", &description),
				Cores:       remoteGuestChanged(fl, "cores", &cores),
				Cpulimit:    remoteGuestChanged(fl, "cpulimit", &cpulimit),
				Cpuunits:    remoteGuestChanged(fl, "cpuunits", &cpuunits),
				Memory:      remoteGuestChanged(fl, "memory", &memory),
				Swap:        remoteGuestChanged(fl, "swap", &swap),
				Onboot:      remoteGuestChanged(fl, "onboot", &onboot),
				Startup:     remoteGuestChanged(fl, "startup", &startup),
				Protection:  remoteGuestChanged(fl, "protection", &protection),
				Debug:       remoteGuestChanged(fl, "debug", &debug),
				Console:     remoteGuestChanged(fl, "console", &console),
				Tty:         remoteGuestChanged(fl, "tty", &tty),
				Cmode:       remoteGuestChanged(fl, "cmode", &cmode),
				Timezone:    remoteGuestChanged(fl, "timezone", &timezone),
			}
			if fl.Changed("tags") {
				params.Tags = tags
			}
			if fl.Changed("delete") {
				params.Delete = del
			}
			if fl.Changed("revert") {
				params.Revert = revert
			}

			return remoteGuestUpdateRun(cmd, pveGuestLxc, remote, vmid, func() error {
				return deps.PDM.Pve.UpdateRemotesLxcConfig(cmd.Context(), remote, vmid, params)
			})
		},
	}
	f := cmd.Flags()
	pveGuestNodeFlag(cmd, &node)
	f.StringVar(&hostname, "hostname", "", "hostname of the container")
	f.StringVar(&description, "description", "", "notes of the container")
	f.StringSliceVar(&tags, "tags", nil,
		"tags of the container, replacing the current ones (comma-separated or repeatable)")
	f.Int64Var(&cores, "cores", 0, "number of cores")
	f.Float64Var(&cpulimit, "cpulimit", 0, "limit of CPU usage in cores, 0 for no limit")
	f.Int64Var(&cpuunits, "cpuunits", 0, "CPU weight relative to other guests")
	f.Int64Var(&memory, "memory", 0, "memory in MiB")
	f.Int64Var(&swap, "swap", 0, "swap in MiB")
	f.BoolVar(&onboot, "onboot", false, "start the container when the node boots")
	f.StringVar(&startup, "startup", "", "startup and shutdown order, such as order=1,up=30")
	f.BoolVar(&protection, "protection", false, "protect the container and its disks from removal")
	f.BoolVar(&debug, "debug", false, "log more when the container starts")
	f.BoolVar(&console, "console", false, "attach a console device")
	f.Int64Var(&tty, "tty", 0, "number of ttys")
	f.StringVar(&cmode, "cmode", "", "console mode: shell|console|tty")
	f.StringVar(&timezone, "timezone", "", "time zone of the container, or 'host'")
	f.StringSliceVar(&del, "delete", nil, "options to reset to their defaults (comma-separated or repeatable)")
	f.StringSliceVar(&revert, "revert", nil, "options whose pending change to drop (comma-separated or repeatable)")
	f.StringVar(&digest, "digest", "", "only change if the configuration still has this digest")
	return cmd
}
