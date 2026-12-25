package pdm

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// newPermissionProjectionCmd builds `pmx pdm permission projection`
// (GET /access/permission-projection).
func newPermissionProjectionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "projection",
		Short: "Show the effective privilege masks of your ticket session",
		Long: "Show the effective privileges of the authenticated ticket session, as one bit mask " +
			"each for the path itself, its children, and its subtree. API tokens have no ticket " +
			"session, so use a context that logs in as a user. A warning on the error stream names " +
			"configuration that the server could not read, which leaves privileges out.",
		Example: `  pmx pdm permission projection
  pmx pdm permission projection -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			resp, err := deps.PDM.Access.ListPermissionProjection(cmd.Context())
			if err != nil {
				return fmt.Errorf("get the permission projection: %w", err)
			}
			if resp == nil {
				return fmt.Errorf("get the permission projection: empty response from server")
			}

			paths := map[string]map[string]json.Number{}
			if len(resp.Paths) > 0 {
				if err := json.Unmarshal(resp.Paths, &paths); err != nil {
					return fmt.Errorf("decode the permission projection: %w", err)
				}
			}
			rows := make([][]string, 0, len(paths))
			for _, p := range slices.Sorted(maps.Keys(paths)) {
				m := paths[p]
				rows = append(rows, []string{p, m["exact"].String(), m["child"].String(), m["subtree"].String()})
			}

			res := output.Result{Headers: []string{"PATH", "EXACT", "CHILD", "SUBTREE"}, Rows: rows, Raw: resp}
			if err := deps.Out.Render(cmd.OutOrStdout(), res, deps.Format); err != nil {
				return err
			}
			if len(resp.Unavailable) > 0 {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"Warning: privileges that depend on %s are missing, because the configuration could not be read.\n",
					strings.Join(resp.Unavailable, " and "))
			}
			return nil
		},
	}
}
