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

// The server accepts only the CPU, memory, and general options of a guest,
// its name or hostname, its tags, and its notes, although the request types
// of the client list every option Proxmox VE knows. The flags below are
// limited to those.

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
	if err := write(); err != nil {
		return fmt.Errorf("update %s %s on PVE remote %q: %w", kind.noun, vmid, remote, err)
	}
	deps := cli.GetDeps(cmd)
	res := output.Result{Message: fmt.Sprintf("Configuration of %s %s on PVE remote %q updated.",
		kind.noun, vmid, remote)}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

const remoteGuestUpdateLong = "Only the options given are sent. Changes that a running guest cannot apply " +
	"stay pending until it is stopped and started again; 'pending' shows them."

// newPveQemuUpdateCmd builds `pmx pdm pve qemu update <remote> <vmid>`.
func newPveQemuUpdateCmd() *cobra.Command {
	var (
		node, digest, name, description, memory, cpu, ostype, bios, agent, startup, keyboard string
		tags, del                                                                            []string
		cores, sockets, vcpus, cpuunits, balloon, shares                                     int64
		cpulimit                                                                             float64
		numa, onboot, protection, localtime                                                  bool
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
				Node:        remoteGuestChanged(fl, "node", &node),
				Digest:      remoteGuestChanged(fl, "digest", &digest),
				Name:        remoteGuestChanged(fl, "name", &name),
				Description: remoteGuestChanged(fl, "description", &description),
				Cores:       remoteGuestChanged(fl, "cores", &cores),
				Sockets:     remoteGuestChanged(fl, "sockets", &sockets),
				Vcpus:       remoteGuestChanged(fl, "vcpus", &vcpus),
				Cpu:         remoteGuestChanged(fl, "cpu", &cpu),
				Cpulimit:    remoteGuestChanged(fl, "cpulimit", &cpulimit),
				Cpuunits:    remoteGuestChanged(fl, "cpuunits", &cpuunits),
				Numa:        remoteGuestChanged(fl, "numa", &numa),
				Memory:      remoteGuestChanged(fl, "memory", &memory),
				Balloon:     remoteGuestChanged(fl, "balloon", &balloon),
				Shares:      remoteGuestChanged(fl, "shares", &shares),
				Onboot:      remoteGuestChanged(fl, "onboot", &onboot),
				Startup:     remoteGuestChanged(fl, "startup", &startup),
				Protection:  remoteGuestChanged(fl, "protection", &protection),
				Ostype:      remoteGuestChanged(fl, "ostype", &ostype),
				Bios:        remoteGuestChanged(fl, "bios", &bios),
				Agent:       remoteGuestChanged(fl, "agent", &agent),
				Localtime:   remoteGuestChanged(fl, "localtime", &localtime),
				Keyboard:    remoteGuestChanged(fl, "keyboard", &keyboard),
			}
			if fl.Changed("tags") {
				params.Tags = tags
			}
			if fl.Changed("delete") {
				params.Delete = del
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
	f.StringVar(&bios, "bios", "", "BIOS implementation: seabios|ovmf")
	f.StringVar(&agent, "agent", "", "QEMU guest agent settings, such as enabled=1")
	f.BoolVar(&localtime, "localtime", false, "set the real time clock to local time")
	f.StringVar(&keyboard, "keyboard", "", "keyboard layout of the VNC server")
	f.StringSliceVar(&del, "delete", nil, "options to reset to their defaults (comma-separated or repeatable)")
	f.StringVar(&digest, "digest", "", "only change if the configuration still has this digest")
	return cmd
}

// newPveLxcUpdateCmd builds `pmx pdm pve lxc update <remote> <vmid>`.
func newPveLxcUpdateCmd() *cobra.Command {
	var (
		node, digest, hostname, description, ostype, startup, cmode, timezone string
		tags, del                                                             []string
		cores, cpuunits, memory, swap, tty                                    int64
		cpulimit                                                              float64
		onboot, protection, console                                           bool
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
				Ostype:      remoteGuestChanged(fl, "ostype", &ostype),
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
	f.StringVar(&ostype, "ostype", "", "operating system type of the container")
	f.BoolVar(&console, "console", false, "attach a console device")
	f.Int64Var(&tty, "tty", 0, "number of ttys")
	f.StringVar(&cmode, "cmode", "", "console mode: shell|console|tty")
	f.StringVar(&timezone, "timezone", "", "time zone of the container, or 'host'")
	f.StringSliceVar(&del, "delete", nil, "options to reset to their defaults (comma-separated or repeatable)")
	f.StringVar(&digest, "digest", "", "only change if the configuration still has this digest")
	return cmd
}
