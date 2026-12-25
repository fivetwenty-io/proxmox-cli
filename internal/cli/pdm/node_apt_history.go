package pdm

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	pdmnodes "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/nodes"

	"github.com/fivetwenty-io/proxmox-cli/internal/aptview"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
)

// nonNilItems keeps an empty reply an empty list in json and yaml output.
func nonNilItems(items []json.RawMessage) []json.RawMessage {
	if items == nil {
		return []json.RawMessage{}
	}
	return items
}

// newNodeAptHistoryCmd builds `pmx pdm node apt history` (GET /nodes/{node}/apt/history).
func newNodeAptHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history <node>",
		Short: "List the package transactions of the node",
		Long: "List the APT transactions that ran on the node, newest first, with when each started " +
			"and ended, the command line that ran it, a count of what it did to packages, and any " +
			"error. END reads running while a transaction is still in progress. --since and --until " +
			"take a UNIX epoch or an RFC 3339 time. The START and INDEX columns name a transaction for " +
			"'apt termlog' and 'apt transaction-changelogs', and the package list of each transaction " +
			"is in the json and yaml output.",
		Example: `  pmx pdm node apt history pdm-01 --limit 10
  pmx pdm node apt history pdm-01 --package proxmox-datacenter-manager --since 2026-10-01T00:00:00Z`,
		Args: cobra.ExactArgs(1),
	}
	flags := aptview.BindHistory(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		h, err := flags.Collect(cmd)
		if err != nil {
			return err
		}
		resp, err := deps.PDM.Nodes.ListAptHistory(cmd.Context(), args[0], &pdmnodes.ListAptHistoryParams{
			Limit: h.Limit, Package: h.Package, Since: h.Since, Until: h.Until,
		})
		if err != nil {
			return fmt.Errorf("read the package history of node %q: %w", args[0], err)
		}
		items := nonNilItems(rawItemsOf(resp))
		res, err := aptview.HistoryResult(items, items)
		if err != nil {
			return err
		}
		if err := aptview.MarkRunningTransactions(res.Rows, items); err != nil {
			return err
		}
		return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
	}
	return cmd
}

// newNodeAptTermlogCmd builds `pmx pdm node apt termlog` (GET /nodes/{node}/apt/termlog).
func newNodeAptTermlogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "termlog <node>",
		Short: "Show the terminal output of a package transaction",
		Long: "Print the terminal output that one APT transaction produced on the node. Name the " +
			"transaction with --start-time and, when several started in the same second, " +
			"--start-index, both as 'apt history' lists them. --format styled keeps bold, dim, and " +
			"basic colors as escape sequences.",
		Example: `  pmx pdm node apt termlog pdm-01 --start-time 2026-11-01T12:00:00Z
  pmx pdm node apt termlog pdm-01 --start-time 1793534400 --start-index 1 --format styled`,
		Args: cobra.ExactArgs(1),
	}
	flags := aptview.BindTransaction(cmd, true)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		t, err := flags.Collect(cmd)
		if err != nil {
			return err
		}
		resp, err := deps.PDM.Nodes.ListAptTermlog(cmd.Context(), args[0], &pdmnodes.ListAptTermlogParams{
			StartTime: t.StartTime, StartIndex: t.StartIndex, Format: t.Format,
		})
		if err != nil {
			return fmt.Errorf("read the terminal log of node %q: %w", args[0], err)
		}
		var raw json.RawMessage
		if resp != nil {
			raw = *resp
		}
		return deps.Out.Render(cmd.OutOrStdout(), aptview.TextResult(raw), deps.Format)
	}
	return cmd
}

// newNodeAptInstalledChangelogCmd builds `pmx pdm node apt installed-changelog`
// (GET /nodes/{node}/apt/installed-changelog).
func newNodeAptInstalledChangelogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "installed-changelog <node>",
		Short: "List the changelog entries of an installed package",
		Long: "List the changelog entries of a package that is installed on the node, usually newest " +
			"first, with the version, date, urgency, distributions, and the first line of the " +
			"changes. The full change text is in the json and yaml output. --since-version keeps only " +
			"later versions, and --to-version stops at that version, or keeps only the newest entry " +
			"when the changelog does not list it. Use 'apt changelog' for the text of an available update.",
		Example: `  pmx pdm node apt installed-changelog pdm-01 --name proxmox-datacenter-manager
  pmx pdm node apt installed-changelog pdm-01 --name proxmox-datacenter-manager --since-version 1.0.0`,
		Args: cobra.ExactArgs(1),
	}
	flags := aptview.BindInstalled(cmd)
	cli.MustMarkRequired(cmd, "name")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		i := flags.Collect(cmd)
		resp, err := deps.PDM.Nodes.ListAptInstalledChangelog(cmd.Context(), args[0],
			&pdmnodes.ListAptInstalledChangelogParams{
				Name: i.Name, SinceVersion: i.SinceVersion, ToVersion: i.ToVersion,
			})
		if err != nil {
			return fmt.Errorf("read the installed changelog of package %q on node %q: %w", i.Name, args[0], err)
		}
		items := nonNilItems(rawItemsOf(resp))
		res, err := aptview.ChangelogResult(items, items)
		if err != nil {
			return err
		}
		return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
	}
	return cmd
}

// newNodeAptTransactionChangelogsCmd builds `pmx pdm node apt transaction-changelogs`
// (GET /nodes/{node}/apt/transaction-changelogs).
func newNodeAptTransactionChangelogsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "transaction-changelogs <node>",
		Short: "List the changelogs of the packages a transaction changed",
		Long: "List the changelog entries of the packages that one APT transaction changed on the " +
			"node, grouped by source package, with upgrades first, then downgrades, installs, and " +
			"other changes. Name the transaction with --start-time and, when several started in the " +
			"same second, --start-index, both as 'apt history' lists them. The entries of each group " +
			"are in the json and yaml output.",
		Example: `  pmx pdm node apt transaction-changelogs pdm-01 --start-time 2026-11-01T12:00:00Z
  pmx pdm node apt transaction-changelogs pdm-01 --start-time 1793534400 -o json`,
		Args: cobra.ExactArgs(1),
	}
	flags := aptview.BindTransaction(cmd, false)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		t, err := flags.Collect(cmd)
		if err != nil {
			return err
		}
		resp, err := deps.PDM.Nodes.ListAptTransactionChangelogs(cmd.Context(), args[0],
			&pdmnodes.ListAptTransactionChangelogsParams{StartTime: t.StartTime, StartIndex: t.StartIndex})
		if err != nil {
			return fmt.Errorf("read the transaction changelogs of node %q: %w", args[0], err)
		}
		items := nonNilItems(rawItemsOf(resp))
		res, err := aptview.GroupedChangelogResult(items, items)
		if err != nil {
			return err
		}
		return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
	}
	return cmd
}

// newNodeAptUpdateChangelogsCmd builds `pmx pdm node apt update-changelogs`
// (GET /nodes/{node}/apt/update-changelogs).
func newNodeAptUpdateChangelogsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update-changelogs <node>",
		Short: "List the changelogs of the pending package updates",
		Long: "List the changelog entries of every package that has a pending update on the node, " +
			"grouped by source package. The entries of each group are in the json and yaml output.",
		Example: `  pmx pdm node apt update-changelogs pdm-01
  pmx pdm node apt update-changelogs pdm-01 -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			resp, err := deps.PDM.Nodes.ListAptUpdateChangelogs(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("read the update changelogs of node %q: %w", args[0], err)
			}
			items := nonNilItems(rawItemsOf(resp))
			res, err := aptview.GroupedChangelogResult(items, items)
			if err != nil {
				return err
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
}
