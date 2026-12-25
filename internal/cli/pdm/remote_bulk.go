package pdm

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
)

// newPveBulkCmd builds `pmx pdm pve bulk`, guest actions on many guests of one
// PVE remote (POST /pve/remotes/{remote}/bulk-action/guest/...).
func newPveBulkCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "bulk",
		Aliases: []string{"bulk-action"},
		Short:   "Run guest power and migration actions on many guests of a PVE remote",
		Long: "Start, shut down, hibernate, or migrate the listed guests of a PVE remote in one call. " +
			"Each action asks for confirmation and runs as a task on the remote, which needs " +
			"pve-manager 9.0.13 or newer. " +
			"Use `pmx pdm pve cluster resources <remote>` to see which guests exist.",
	}
	cmd.AddCommand(
		newPveBulkStartCmd(), newPveBulkShutdownCmd(), newPveBulkHibernateCmd(), newPveBulkMigrateCmd(),
	)
	return cmd
}

const pveBulkWaitHelp = "The action runs as a task on the remote and the command blocks until it completes; " +
	"pass --async to print the task UPID immediately instead of waiting. " + cli.WaitBoundHelp

// pveBulkFlags are the flags every bulk action has.
type pveBulkFlags struct {
	vmids      []string
	maxWorkers int64
	yes        bool
}

func (b *pveBulkFlags) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringSliceVar(&b.vmids, "vmid", nil, "guest IDs to act on, comma-separated or repeatable (required)")
	f.Int64Var(&b.maxWorkers, "max-workers", 0, "how many guests the remote handles at the same time")
	f.BoolVarP(&b.yes, "yes", "y", false, "confirm the action without prompting")
	cli.MustMarkRequired(cmd, "vmid")
}

// ids parses --vmid.
func (b *pveBulkFlags) ids() ([]int64, error) {
	var out []int64
	for _, s := range b.vmids {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid --vmid %q: want a positive guest ID", s)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("invalid --vmid: no guest ID given")
	}
	return out, nil
}

// workers returns --max-workers when it was set.
func (b *pveBulkFlags) workers(cmd *cobra.Command) *int64 {
	if cmd.Flags().Changed("max-workers") {
		return &b.maxWorkers
	}
	return nil
}

// bulkText is the wording of one bulk action.
type bulkText struct {
	verb   string // the action's name: start, shutdown, hibernate, or migrate
	phrase string // the action as written in a sentence
	detail string // what else the operator should know before confirming
}

// run confirms the action, sends it, and waits for the remote's task.
func (b *pveBulkFlags) run(
	cmd *cobra.Command, text bulkText, remote string, send func(vms []int64) (*json.RawMessage, error),
) error {
	deps := cli.GetDeps(cmd)
	vms, err := b.ids()
	if err != nil {
		return err
	}
	ids := make([]string, len(vms))
	for i, v := range vms {
		ids[i] = strconv.FormatInt(v, 10)
	}
	target := fmt.Sprintf("guests %s on PVE remote %q", strings.Join(ids, ", "), remote)

	action := text.phrase + " " + target + text.detail
	ok, err := cli.ConfirmDestructive(cmd, b.yes, action, fmt.Sprintf("Really %s?", action))
	if err != nil {
		return err
	}
	if !ok {
		return renderAborted(cmd, deps)
	}

	resp, err := send(vms)
	if err != nil {
		return fmt.Errorf("bulk %s of %s: %w", text.verb, target, err)
	}
	if resp == nil {
		return fmt.Errorf("bulk %s of %s: empty response from server", text.verb, target)
	}
	return finishPveRemoteAsync(cmd, deps, remote, *resp,
		fmt.Sprintf("Bulk %s of %s finished.", text.verb, target))
}

func newPveBulkStartCmd() *cobra.Command {
	var b pveBulkFlags
	cmd := &cobra.Command{
		Use:     "start <remote>",
		Short:   "Start guests of a PVE remote",
		Long:    "Start the guests listed in --vmid. It asks for confirmation. " + pveBulkWaitHelp,
		Example: "  pmx pdm pve bulk start pve-main --vmid 100,101 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := bulkText{verb: "start", phrase: "start"}
			return b.run(cmd, text, args[0], func(vms []int64) (*json.RawMessage, error) {
				return cli.GetDeps(cmd).PDM.Pve.CreateRemotesBulkActionGuestStart(cmd.Context(), args[0],
					&pdmpve.CreateRemotesBulkActionGuestStartParams{Vms: vms, MaxWorkers: b.workers(cmd)})
			})
		},
	}
	b.register(cmd)
	return cmd
}

func newPveBulkShutdownCmd() *cobra.Command {
	var (
		b         pveBulkFlags
		timeout   int64
		forceStop bool
	)
	cmd := &cobra.Command{
		Use:   "shutdown <remote>",
		Short: "Shut down guests of a PVE remote",
		Long: "Shut down the guests listed in --vmid. A guest that is still running after its timeout, 180 " +
			"seconds unless its startup settings or --timeout say otherwise, is stopped hard; pass " +
			"--force-stop=false to leave it running. It asks for confirmation. " + pveBulkWaitHelp,
		Example: "  pmx pdm pve bulk shutdown pve-main --vmid 100,101 --force-stop=false --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := bulkText{verb: "shutdown", phrase: "shut down",
				detail: ", stopping those still running after the timeout"}
			if !forceStop {
				text.detail = ""
			}
			return b.run(cmd, text, args[0], func(vms []int64) (*json.RawMessage, error) {
				params := &pdmpve.CreateRemotesBulkActionGuestShutdownParams{Vms: vms, MaxWorkers: b.workers(cmd)}
				if cmd.Flags().Changed("timeout") {
					params.Timeout = &timeout
				}
				if cmd.Flags().Changed("force-stop") {
					params.ForceStop = &forceStop
				}
				return cli.GetDeps(cmd).PDM.Pve.CreateRemotesBulkActionGuestShutdown(cmd.Context(), args[0], params)
			})
		},
	}
	b.register(cmd)
	cmd.Flags().Int64Var(&timeout, "timeout", 0,
		"seconds to wait for a guest to shut down, if its startup settings set no timeout")
	cmd.Flags().BoolVar(&forceStop, "force-stop", true,
		"stop guests that are still running after the timeout; --force-stop=false leaves them running")
	return cmd
}

func newPveBulkHibernateCmd() *cobra.Command {
	var b pveBulkFlags
	cmd := &cobra.Command{
		Use:   "hibernate <remote>",
		Short: "Hibernate VMs of a PVE remote",
		Long: "Save the memory of the VMs listed in --vmid to disk and stop them. Containers and guests that " +
			"are not running are skipped, and VMs managed by HA are refused. " +
			"It asks for confirmation. " + pveBulkWaitHelp,
		Example: "  pmx pdm pve bulk hibernate pve-main --vmid 100,101 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := bulkText{verb: "hibernate", phrase: "hibernate"}
			return b.run(cmd, text, args[0], func(vms []int64) (*json.RawMessage, error) {
				return cli.GetDeps(cmd).PDM.Pve.CreateRemotesBulkActionGuestHibernate(cmd.Context(), args[0],
					&pdmpve.CreateRemotesBulkActionGuestHibernateParams{Vms: vms, MaxWorkers: b.workers(cmd)})
			})
		},
	}
	b.register(cmd)
	return cmd
}

func newPveBulkMigrateCmd() *cobra.Command {
	var (
		b                      pveBulkFlags
		target                 string
		online, withLocalDisks bool
	)
	cmd := &cobra.Command{
		Use:   "migrate <remote>",
		Short: "Migrate guests of a PVE remote to another node",
		Long: "Migrate the guests listed in --vmid to --target-node within the remote's cluster. With " +
			"--online, running VMs are live-migrated and running containers are restart-migrated. " +
			"It asks for confirmation. " + pveBulkWaitHelp,
		Example: "  pmx pdm pve bulk migrate pve-main --vmid 100,101 --target-node pve2 --online --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := bulkText{verb: "migrate", phrase: "migrate", detail: fmt.Sprintf(" to node %q", target)}
			if online {
				text.detail += ", online"
			}
			return b.run(cmd, text, args[0], func(vms []int64) (*json.RawMessage, error) {
				params := &pdmpve.CreateRemotesBulkActionGuestMigrateParams{
					Vms: vms, MaxWorkers: b.workers(cmd), Target: target,
				}
				if cmd.Flags().Changed("online") {
					params.Online = &online
				}
				if cmd.Flags().Changed("with-local-disks") {
					params.WithLocalDisks = &withLocalDisks
				}
				return cli.GetDeps(cmd).PDM.Pve.CreateRemotesBulkActionGuestMigrate(cmd.Context(), args[0], params)
			})
		},
	}
	b.register(cmd)
	f := cmd.Flags()
	f.StringVar(&target, "target-node", "", "node to migrate the guests to (required)")
	f.BoolVar(&online, "online", false, "live-migrate running VMs and restart-migrate running containers")
	f.BoolVar(&withLocalDisks, "with-local-disks", false, "migrate local disks as well")
	cli.MustMarkRequired(cmd, "target-node")
	return cmd
}
