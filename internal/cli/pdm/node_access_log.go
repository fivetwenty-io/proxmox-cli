package pdm

import (
	"fmt"

	"github.com/spf13/cobra"

	pdmnodes "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/nodes"

	"github.com/fivetwenty-io/proxmox-cli/internal/accesslog"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
)

// newNodeAccessLogCmd builds `pmx pdm node access-log <node>`
// (GET /nodes/{node}/access-log). Run without a sub-command it lists requests,
// and its stats sub-command summarizes them.
func newNodeAccessLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access-log <node>",
		Short: "Read the API request log of the node",
		Long: "List the requests that the API server logged, newest first, with the time, client, " +
			"user or API token, method, path, status, size, and user agent of each. The filters narrow " +
			"the requests by client, user, user agent, method, path, status range, or time. The server " +
			"returns one page at a time, sized by --limit, and when older requests remain the table " +
			"output prints a --cursor value on the error stream that continues with the next page, " +
			"while json and yaml carry it as next-cursor. The table output also prints the head " +
			"cursor of the page on the error stream, and --after follows the log forward from it. " +
			"A warning on the error stream says when the page is incomplete or skipped parts of the " +
			"log. The 'stats' sub-command counts the requests instead.",
		Example: `  pmx pdm node access-log pdm-01 --limit 20
  pmx pdm node access-log pdm-01 --min-status 400
  pmx pdm node access-log pdm-01 --cursor <next-cursor> --limit 20`,
		Args: cobra.ExactArgs(1),
	}
	flags := accesslog.BindList(cmd, true)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		f, err := flags.Collect(cmd)
		if err != nil {
			return err
		}
		resp, err := deps.PDM.Nodes.ListAccessLog(cmd.Context(), args[0], &pdmnodes.ListAccessLogParams{
			After: f.After, AuthId: f.AuthID, AuthIdExact: f.AuthIDExact, Client: f.Client, Cursor: f.Cursor,
			Limit: f.Limit, MaxStatus: f.MaxStatus, Method: f.Method, MinStatus: f.MinStatus, Path: f.Path,
			PathGroup: f.PathGroup, Search: f.Search, Since: f.Since, Until: f.Until, UserAgent: f.UserAgent,
		})
		if err != nil {
			return fmt.Errorf("read the access log of node %q: %w", args[0], err)
		}
		if resp == nil {
			return fmt.Errorf("read the access log of node %q: empty response from server", args[0])
		}
		page := accesslog.Page{
			Entries: resp.Entries, NextCursor: resp.NextCursor, HeadCursor: resp.HeadCursor,
			Complete: bool(resp.Complete), Gaps: len(resp.Gaps), Raw: resp,
		}
		res, err := accesslog.ListResult(page)
		if err != nil {
			return err
		}
		if err := deps.Out.Render(cmd.OutOrStdout(), res, deps.Format); err != nil {
			return err
		}
		accesslog.WriteNotes(cmd.ErrOrStderr(), deps.Format, page)
		return nil
	}
	cmd.AddCommand(newNodeAccessLogStatsCmd())
	return cmd
}

// newNodeAccessLogStatsCmd builds `pmx pdm node access-log stats <node>`
// (GET /nodes/{node}/access-log/stats).
func newNodeAccessLogStatsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stats <node>",
		Short: "Summarize the API request log of the node",
		Long: "Count the requests in the API request log, with the totals, the client and server " +
			"errors, and the most active clients, users, user agents, status codes, and path groups. " +
			"The filters narrow the requests the same way they do for the list. --top sets how many " +
			"values each ranking holds and --bucket sets the histogram bucket in seconds. The table " +
			"shows the leading values of each ranking, and the json and yaml output carries the full " +
			"rankings and the histogram.",
		Example: `  pmx pdm node access-log stats pdm-01
  pmx pdm node access-log stats pdm-01 --since 2026-11-01T00:00:00Z --top 10 -o json`,
		Args: cobra.ExactArgs(1),
	}
	flags := accesslog.BindStats(cmd, true)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		f, err := flags.Collect(cmd)
		if err != nil {
			return err
		}
		resp, err := deps.PDM.Nodes.ListAccessLogStats(cmd.Context(), args[0], &pdmnodes.ListAccessLogStatsParams{
			AuthId: f.AuthID, AuthIdExact: f.AuthIDExact, Bucket: f.Bucket, Client: f.Client,
			MaxStatus: f.MaxStatus, Method: f.Method, MinStatus: f.MinStatus, Path: f.Path,
			PathGroup: f.PathGroup, Search: f.Search, Since: f.Since, Top: f.Top, Until: f.Until,
			UserAgent: f.UserAgent,
		})
		if err != nil {
			return fmt.Errorf("read the access-log statistics of node %q: %w", args[0], err)
		}
		if resp == nil {
			return fmt.Errorf("read the access-log statistics of node %q: empty response from server", args[0])
		}
		res, err := accesslog.StatsResult(accesslog.StatsInput{
			Since: int64(resp.Since), Until: int64(resp.Until), InvalidLines: int64(resp.InvalidLines),
			Complete: bool(resp.Complete), Stopped: resp.Stopped, Total: resp.Total,
			Lists: []accesslog.NamedList{
				{Name: "auth-ids", Data: resp.AuthIds}, {Name: "clients", Data: resp.Clients},
				{Name: "user-agents", Data: resp.UserAgents},
				{Name: "statuses", Data: resp.Statuses}, {Name: "path-groups", Data: resp.PathGroups},
			},
			Raw: resp,
		})
		if err != nil {
			return err
		}
		return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
	}
	return cmd
}
