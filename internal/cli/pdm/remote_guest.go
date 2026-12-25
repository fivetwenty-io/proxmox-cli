package pdm

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
)

// newPveGuestStopCmd builds `pmx pdm pve <kind> stop`, the shared gated
// lifecycle verb plus --overrule-shutdown.
func newPveGuestStopCmd(kind pveGuestKind, stop pveGuestStopFunc) *cobra.Command {
	var (
		overrule bool
		cmd      *cobra.Command
	)
	cmd = newPveGuestLifecycleCmd(kind, "stop", "stopped", true,
		func(ctx context.Context, deps *cli.Deps, remote, vmid string, node *string) (*json.RawMessage, error) {
			var overrulePtr *bool
			if cmd.Flags().Changed("overrule-shutdown") {
				overrulePtr = &overrule
			}
			return stop(ctx, deps, remote, vmid, node, overrulePtr)
		})
	cmd.Flags().BoolVar(&overrule, "overrule-shutdown", false,
		"abort a running shutdown task of the guest before stopping it (Proxmox VE 8.2 or newer, not for "+
			"HA-managed guests)")
	return cmd
}

// newPveQemuRebootCmd builds `pmx pdm pve qemu reboot <remote> <vmid>`.
func newPveQemuRebootCmd() *cobra.Command {
	return newPveGuestLifecycleCmd(pveGuestQemu, "reboot", "rebooted", false,
		func(ctx context.Context, deps *cli.Deps, remote, vmid string, node *string) (*json.RawMessage, error) {
			return deps.PDM.Pve.CreateRemotesQemuReboot(ctx, remote, vmid,
				&pdmpve.CreateRemotesQemuRebootParams{Node: node})
		})
}

// newPveQemuResetCmd builds `pmx pdm pve qemu reset <remote> <vmid>`. A reset
// cuts power to the guest, so it is gated like stop.
func newPveQemuResetCmd() *cobra.Command {
	return newPveGuestLifecycleCmd(pveGuestQemu, "reset", "reset", true,
		func(ctx context.Context, deps *cli.Deps, remote, vmid string, node *string) (*json.RawMessage, error) {
			return deps.PDM.Pve.CreateRemotesQemuReset(ctx, remote, vmid,
				&pdmpve.CreateRemotesQemuResetParams{Node: node})
		})
}

// newPveQemuSuspendCmd builds `pmx pdm pve qemu suspend <remote> <vmid>`.
func newPveQemuSuspendCmd() *cobra.Command {
	var (
		todisk bool
		cmd    *cobra.Command
	)
	cmd = newPveGuestLifecycleCmd(pveGuestQemu, "suspend", "suspended", false,
		func(ctx context.Context, deps *cli.Deps, remote, vmid string, node *string) (*json.RawMessage, error) {
			params := &pdmpve.CreateRemotesQemuSuspendParams{Node: node}
			if cmd.Flags().Changed("todisk") {
				params.Todisk = &todisk
			}
			return deps.PDM.Pve.CreateRemotesQemuSuspend(ctx, remote, vmid, params)
		})
	cmd.Long += fmt.Sprintf("\n\nBy default the %s is paused in memory. With --todisk its memory is saved "+
		"to disk and it is stopped, and starting it resumes it. --todisk does not work for HA-managed VMs.",
		pveGuestQemu.label)
	cmd.Flags().BoolVar(&todisk, "todisk", false, "hibernate: save the VM's memory to disk and stop it")
	return cmd
}

// newPveLxcRebootCmd builds `pmx pdm pve lxc reboot <remote> <vmid>`.
func newPveLxcRebootCmd() *cobra.Command {
	return newPveGuestLifecycleCmd(pveGuestLxc, "reboot", "rebooted", false,
		func(ctx context.Context, deps *cli.Deps, remote, vmid string, node *string) (*json.RawMessage, error) {
			return deps.PDM.Pve.CreateRemotesLxcReboot(ctx, remote, vmid,
				&pdmpve.CreateRemotesLxcRebootParams{Node: node})
		})
}
