package pdm

import (
	"fmt"

	"github.com/spf13/cobra"

	pdmremotes "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/remotes"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// newRemoteTaskMigrationsCmd builds `pmx pdm remote task migrations`
// (GET /remotes/tasks/migrations).
func newRemoteTaskMigrationsCmd() *cobra.Command {
	var view string
	cmd := &cobra.Command{
		Use:   "migrations",
		Short: "List running guest migrations across the remotes",
		Long: "List the guest migrations that are running on the remotes, with the guest, the source, " +
			"the target, and the task UPID. Finished migrations are not listed, so use " +
			"'pdm remote task ls' to find them. --view limits the list to a saved resource view.",
		Example: `  pmx pdm remote task migrations
  pmx pdm remote task migrations --view production`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			params := &pdmremotes.ListTasksMigrationsParams{}
			if cmd.Flags().Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Remotes.ListTasksMigrations(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("list migration tasks: %w", err)
			}
			items := nonNilItems(rawItemsOf(resp))
			rows := make([][]string, 0, len(items))
			for _, e := range decodeRawList(items) {
				rows = append(rows, []string{
					scalarString(e["remote"]), scalarString(e["node"]), scalarString(e["guest-type"]),
					scalarString(e["vmid"]), scalarString(e["target-remote"]), scalarString(e["target-node"]),
					scalarString(e["upid"]),
				})
			}
			res := output.Result{
				Headers: []string{"REMOTE", "NODE", "TYPE", "VMID", "TARGET REMOTE", "TARGET NODE", "UPID"},
				Rows:    rows,
				Raw:     items,
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().StringVar(&view, "view", "", "only the tasks of the guests in this view")
	return cmd
}
