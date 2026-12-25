package pdm

import (
	"fmt"

	"github.com/spf13/cobra"

	pdmpbs "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pbs"
	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// newPveNodeUpdateCmd builds `pmx pdm pve node update <remote> <node>`.
func newPveNodeUpdateCmd() *cobra.Command {
	var description, digest string
	cmd := &cobra.Command{
		Use:   "update <remote> <node>",
		Short: "Write a PVE remote node's notes",
		Long: "Replace the notes of a node on a PVE remote (PUT /pve/remotes/{remote}/nodes/{node}/config). " +
			"The notes are shown as Markdown, and an empty --description clears them.",
		Example: "  pmx pdm pve node update pve-main pve1 --description 'rack 4, unit 12'",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, node := args[0], args[1]

			params := &pdmpve.UpdateRemotesNodesConfigParams{Description: description}
			if cmd.Flags().Changed("digest") {
				params.Digest = &digest
			}
			if err := deps.PDM.Pve.UpdateRemotesNodesConfig(cmd.Context(), remote, node, params); err != nil {
				return fmt.Errorf("update notes of node %q on PVE remote %q: %w", node, remote, err)
			}
			res := output.Result{Message: fmt.Sprintf("Notes of node %q on PVE remote %q updated.", node, remote)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&description, "description", "", "notes of the node (required)")
	f.StringVar(&digest, "digest", "", "only change if the configuration still has this digest")
	cli.MustMarkRequired(cmd, "description")
	return cmd
}

// remotePowerText is the wording of one power command.
type remotePowerText struct {
	verb   string // the API command: reboot or shutdown
	phrase string // the verb as written in a sentence
}

var (
	remoteReboot   = remotePowerText{verb: "reboot", phrase: "reboot"}
	remoteShutdown = remotePowerText{verb: "shutdown", phrase: "shut down"}
)

// renderAborted reports that the user declined the confirmation prompt.
func renderAborted(cmd *cobra.Command, deps *cli.Deps) error {
	res := output.Result{Message: "Aborted. Nothing was sent."}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

// remotePowerRun confirms, calls send, and reports. The server starts the
// power action directly, so there is no task to wait on.
func remotePowerRun(cmd *cobra.Command, yes bool, p remotePowerText, target string, send func() error) error {
	deps := cli.GetDeps(cmd)
	ok, err := cli.ConfirmDestructive(cmd, yes, p.phrase+" "+target,
		fmt.Sprintf("Really %s %s?", p.phrase, target))
	if err != nil {
		return err
	}
	if !ok {
		return renderAborted(cmd, deps)
	}
	if err := send(); err != nil {
		return fmt.Errorf("%s %s: %w", p.phrase, target, err)
	}
	res := output.Result{Message: fmt.Sprintf("The %s of %s was initiated.", p.verb, target)}
	return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
}

// newPveNodePowerCmd builds `pmx pdm pve node reboot|shutdown <remote> <node>`.
func newPveNodePowerCmd(p remotePowerText) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   p.verb + " <remote> <node>",
		Short: capitalize(p.phrase) + " a node of a PVE remote",
		Long: capitalize(p.phrase) + " a node of a PVE remote (POST /pve/remotes/{remote}/nodes/{node}/status). " +
			"This affects every guest on the node, so it asks for confirmation; pass --yes/-y to skip the prompt.",
		Example: fmt.Sprintf("  pmx pdm pve node %s pve-main pve1 --yes", p.verb),
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, node := args[0], args[1]
			// The server resolves localhost to whichever node it is connected to.
			if node == "localhost" {
				return fmt.Errorf("%s a node of PVE remote %q: name the node instead of localhost", p.phrase, remote)
			}
			target := fmt.Sprintf("node %q of PVE remote %q", node, remote)
			return remotePowerRun(cmd, yes, p, target, func() error {
				return deps.PDM.Pve.CreateRemotesNodesStatus(cmd.Context(), remote, node,
					&pdmpve.CreateRemotesNodesStatusParams{Command: p.verb})
			})
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the disruptive operation without prompting")
	return cmd
}

// newPbsPowerCmd builds `pmx pdm pbs reboot|shutdown <remote>`.
func newPbsPowerCmd(p remotePowerText) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   p.verb + " <remote>",
		Short: capitalize(p.phrase) + " a PBS remote",
		Long: capitalize(p.phrase) + " the node of a PBS remote (POST /pbs/remotes/{remote}/status). " +
			"This interrupts running backups, so it asks for confirmation; pass --yes/-y to skip the prompt.",
		Example: fmt.Sprintf("  pmx pdm pbs %s pbs-main --yes", p.verb),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote := args[0]
			target := fmt.Sprintf("PBS remote %q", remote)
			return remotePowerRun(cmd, yes, p, target, func() error {
				return deps.PDM.Pbs.CreateRemotesStatus(cmd.Context(), remote,
					&pdmpbs.CreateRemotesStatusParams{Command: p.verb})
			})
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the disruptive operation without prompting")
	return cmd
}
