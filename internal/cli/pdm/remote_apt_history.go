package pdm

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	pdmpbs "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pbs"
	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/aptview"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

type remoteAptHistoryFunc func(
	ctx context.Context, deps *cli.Deps, remote, node string, h *aptview.History,
) ([]json.RawMessage, error)

type remoteAptTermlogFunc func(
	ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
) (*json.RawMessage, error)

type remoteAptInstalledFunc func(
	ctx context.Context, deps *cli.Deps, remote, node string, i *aptview.Installed,
) ([]json.RawMessage, error)

type remoteAptChangedFunc func(
	ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
) ([]json.RawMessage, error)

type remoteAptUpdatesFunc func(
	ctx context.Context, deps *cli.Deps, remote, node string,
) ([]json.RawMessage, error)

// remoteAptAPI is the five history and changelog calls of one remote product.
type remoteAptAPI struct {
	product string // "pve" or "pbs", as in the command path
	label   string // "PVE" or "PBS"

	history   remoteAptHistoryFunc
	termlog   remoteAptTermlogFunc
	installed remoteAptInstalledFunc
	changed   remoteAptChangedFunc
	updates   remoteAptUpdatesFunc
}

var remoteAptPve = remoteAptAPI{
	product: "pve",
	label:   "PVE",
	history: func(
		ctx context.Context, deps *cli.Deps, remote, node string, h *aptview.History,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pve.ListRemotesNodesAptHistory(ctx, remote, node,
			&pdmpve.ListRemotesNodesAptHistoryParams{
				Limit: h.Limit, Package: h.Package, Since: h.Since, Until: h.Until,
			})
		return rawItemsOf(resp), err
	},
	termlog: func(
		ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
	) (*json.RawMessage, error) {
		return deps.PDM.Pve.ListRemotesNodesAptTermlog(ctx, remote, node,
			&pdmpve.ListRemotesNodesAptTermlogParams{
				StartTime: t.StartTime, StartIndex: t.StartIndex, Format: t.Format,
			})
	},
	installed: func(
		ctx context.Context, deps *cli.Deps, remote, node string, i *aptview.Installed,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pve.ListRemotesNodesAptInstalledChangelog(ctx, remote, node,
			&pdmpve.ListRemotesNodesAptInstalledChangelogParams{
				Name: i.Name, SinceVersion: i.SinceVersion, ToVersion: i.ToVersion,
			})
		return rawItemsOf(resp), err
	},
	changed: func(
		ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pve.ListRemotesNodesAptTransactionChangelogs(ctx, remote, node,
			&pdmpve.ListRemotesNodesAptTransactionChangelogsParams{StartTime: t.StartTime, StartIndex: t.StartIndex})
		return rawItemsOf(resp), err
	},
	updates: func(
		ctx context.Context, deps *cli.Deps, remote, node string,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pve.ListRemotesNodesAptUpdateChangelogs(ctx, remote, node)
		return rawItemsOf(resp), err
	},
}

var remoteAptPbs = remoteAptAPI{
	product: "pbs",
	label:   "PBS",
	history: func(
		ctx context.Context, deps *cli.Deps, remote, node string, h *aptview.History,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pbs.ListRemotesNodesAptHistory(ctx, remote, node,
			&pdmpbs.ListRemotesNodesAptHistoryParams{
				Limit: h.Limit, Package: h.Package, Since: h.Since, Until: h.Until,
			})
		return rawItemsOf(resp), err
	},
	termlog: func(
		ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
	) (*json.RawMessage, error) {
		return deps.PDM.Pbs.ListRemotesNodesAptTermlog(ctx, remote, node,
			&pdmpbs.ListRemotesNodesAptTermlogParams{
				StartTime: t.StartTime, StartIndex: t.StartIndex, Format: t.Format,
			})
	},
	installed: func(
		ctx context.Context, deps *cli.Deps, remote, node string, i *aptview.Installed,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pbs.ListRemotesNodesAptInstalledChangelog(ctx, remote, node,
			&pdmpbs.ListRemotesNodesAptInstalledChangelogParams{
				Name: i.Name, SinceVersion: i.SinceVersion, ToVersion: i.ToVersion,
			})
		return rawItemsOf(resp), err
	},
	changed: func(
		ctx context.Context, deps *cli.Deps, remote, node string, t *aptview.Transaction,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pbs.ListRemotesNodesAptTransactionChangelogs(ctx, remote, node,
			&pdmpbs.ListRemotesNodesAptTransactionChangelogsParams{StartTime: t.StartTime, StartIndex: t.StartIndex})
		return rawItemsOf(resp), err
	},
	updates: func(
		ctx context.Context, deps *cli.Deps, remote, node string,
	) ([]json.RawMessage, error) {
		resp, err := deps.PDM.Pbs.ListRemotesNodesAptUpdateChangelogs(ctx, remote, node)
		return rawItemsOf(resp), err
	},
}

// remoteAptCmds builds the history and changelog verbs for one product.
func remoteAptCmds(api remoteAptAPI) []*cobra.Command {
	return []*cobra.Command{
		remoteAptHistoryCmd(api), remoteAptTermlogCmd(api), remoteAptInstalledCmd(api),
		remoteAptTransactionCmd(api), remoteAptUpdatesCmd(api),
	}
}

// remoteAptCmd builds the frame every verb shares. run reads the node named by
// the arguments and returns what to render.
func remoteAptCmd(
	api remoteAptAPI, verb, short, long, flags, what string,
	run func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error),
) *cobra.Command {
	return &cobra.Command{
		Use:     verb + " <remote> <node>",
		Short:   short,
		Long:    fmt.Sprintf("%s (GET /%s/remotes/{remote}/nodes/{node}/apt/%s).", long, api.product, verb),
		Example: fmt.Sprintf("  pmx pdm %s node apt %s %s-main node1%s", api.product, verb, api.product, flags),
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, node := args[0], args[1]
			res, err := run(cmd, deps, remote, node)
			if err != nil {
				return fmt.Errorf("read %s of node %q on %s remote %q: %w", what, node, api.label, remote, err)
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
}

func remoteAptHistoryCmd(api remoteAptAPI) *cobra.Command {
	var flags *aptview.HistoryFlags
	cmd := remoteAptCmd(api, "history",
		"List the package transactions of a "+api.label+" remote's node",
		"List the APT transactions that ran on a node of a "+api.label+" remote, newest first. END "+
			"reads running while a transaction is still in progress. --since and --until take a UNIX epoch or an RFC 3339 time. The START and INDEX columns name a transaction "+
			"for 'termlog' and 'transaction-changelogs', and the package list of each transaction is in the "+
			"json and yaml output",
		" --limit 10", "the package history",
		func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error) {
			h, err := flags.Collect(cmd)
			if err != nil {
				return output.Result{}, err
			}
			items, err := api.history(cmd.Context(), deps, remote, node, h)
			if err != nil {
				return output.Result{}, err
			}
			return aptview.HistoryResult(items, items)
		})
	flags = aptview.BindHistory(cmd)
	return cmd
}

func remoteAptTermlogCmd(api remoteAptAPI) *cobra.Command {
	var flags *aptview.TransactionFlags
	cmd := remoteAptCmd(api, "termlog",
		"Show the terminal output of a package transaction",
		"Print the terminal output that one APT transaction produced on a node of a "+api.label+" remote. "+
			"Name the transaction with --start-time and, when several started in the same second, "+
			"--start-index, both as 'history' lists them",
		" --start-time 1793534400", "the terminal log",
		func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error) {
			t, err := flags.Collect(cmd)
			if err != nil {
				return output.Result{}, err
			}
			resp, err := api.termlog(cmd.Context(), deps, remote, node, t)
			if err != nil {
				return output.Result{}, err
			}
			var raw json.RawMessage
			if resp != nil {
				raw = *resp
			}
			return aptview.TextResult(raw), nil
		})
	flags = aptview.BindTransaction(cmd, true)
	return cmd
}

func remoteAptInstalledCmd(api remoteAptAPI) *cobra.Command {
	var flags *aptview.InstalledFlags
	cmd := remoteAptCmd(api, "installed-changelog",
		"List the changelog entries of an installed package",
		"List the changelog entries of a package installed on a node of a "+api.label+" remote. "+
			"--since-version keeps only later versions, and --to-version stops at that version. The full "+
			"change text is in the json and yaml output",
		" --name zfsutils-linux", "the installed changelog",
		func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error) {
			items, err := api.installed(cmd.Context(), deps, remote, node, flags.Collect(cmd))
			if err != nil {
				return output.Result{}, err
			}
			return aptview.ChangelogResult(items, items)
		})
	flags = aptview.BindInstalled(cmd)
	cli.MustMarkRequired(cmd, "name")
	return cmd
}

func remoteAptTransactionCmd(api remoteAptAPI) *cobra.Command {
	var flags *aptview.TransactionFlags
	cmd := remoteAptCmd(api, "transaction-changelogs",
		"List the changelogs of the packages a transaction changed",
		"List the changelog entries of the packages that one APT transaction changed on a node of a "+
			api.label+" remote, grouped by source package. Name the transaction with --start-time and, when "+
			"several started in the same second, --start-index, both as 'history' lists them",
		" --start-time 1793534400", "the transaction changelogs",
		func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error) {
			t, err := flags.Collect(cmd)
			if err != nil {
				return output.Result{}, err
			}
			items, err := api.changed(cmd.Context(), deps, remote, node, t)
			if err != nil {
				return output.Result{}, err
			}
			return aptview.GroupedChangelogResult(items, items)
		})
	flags = aptview.BindTransaction(cmd, false)
	return cmd
}

func remoteAptUpdatesCmd(api remoteAptAPI) *cobra.Command {
	return remoteAptCmd(api, "update-changelogs",
		"List the changelogs of the pending package updates",
		"List the changelog entries of every package that has a pending update on a node of a "+api.label+
			" remote, grouped by source package",
		"", "the update changelogs",
		func(cmd *cobra.Command, deps *cli.Deps, remote, node string) (output.Result, error) {
			items, err := api.updates(cmd.Context(), deps, remote, node)
			if err != nil {
				return output.Result{}, err
			}
			return aptview.GroupedChangelogResult(items, items)
		})
}
