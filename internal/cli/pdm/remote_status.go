package pdm

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	pdmremotes "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/remotes"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/epoch"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// remoteStatusEntry mirrors one element of GET /remotes/status.
type remoteStatusEntry struct {
	Remote         string   `json:"remote"`
	Status         string   `json:"status"`
	Error          string   `json:"error"`
	LastCollection *int64   `json:"last-collection"`
	SameCluster    []string `json:"same-cluster"`
	Unreachable    []struct {
		Hostname string `json:"hostname"`
		Error    string `json:"error"`
	} `json:"unreachable-endpoints"`
	Versions map[string]any `json:"versions"`
}

// newRemoteStatusCmd builds `pmx pdm remote status` (GET /remotes/status).
func newRemoteStatusCmd() *cobra.Command {
	var (
		folder  string
		refresh bool
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the status of each remote",
		Long: "Show the status of each remote, with the time of the last metric collection, the " +
			"installed version of each node, other remotes that manage the same cluster, and the " +
			"endpoints that could not be reached. The data is what was last collected. Only " +
			"--refresh-versions contacts the remotes.",
		Example: `  pmx pdm remote status
  pmx pdm remote status --folder production --refresh-versions`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			params := &pdmremotes.ListStatusParams{}
			if cmd.Flags().Changed("folder") {
				params.Folder = new(folder)
			}
			if cmd.Flags().Changed("refresh-versions") {
				params.RefreshVersions = new(refresh)
			}

			resp, err := deps.PDM.Remotes.ListStatus(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("get the status of the remotes: %w", err)
			}
			items := nonNilItems(rawItemsOf(resp))
			entries, err := nodeDecodeArray[remoteStatusEntry](items)
			if err != nil {
				return fmt.Errorf("decode remote status: %w", err)
			}

			rows := make([][]string, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, remoteStatusRow(e))
			}
			res := output.Result{
				Headers: []string{
					"REMOTE", "STATUS", "LAST COLLECTION", "VERSIONS", "SAME CLUSTER", "UNREACHABLE", "ERROR",
				},
				Rows: rows,
				Raw:  items,
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&folder, "folder", "", "only the remotes in this folder path")
	f.BoolVar(&refresh, "refresh-versions", false, "contact the remotes to refresh the installed versions")
	return cmd
}

func remoteStatusRow(e remoteStatusEntry) []string {
	last := ""
	if e.LastCollection != nil {
		last = epoch.Format(*e.LastCollection)
	}
	versions := make([]string, 0, len(e.Versions))
	for _, node := range slices.Sorted(maps.Keys(e.Versions)) {
		versions = append(versions, node+"="+scalarString(e.Versions[node]))
	}
	unreachable := make([]string, 0, len(e.Unreachable))
	for _, u := range e.Unreachable {
		unreachable = append(unreachable, u.Hostname+": "+u.Error)
	}
	return []string{
		e.Remote, e.Status, last, strings.Join(versions, ","), strings.Join(e.SameCluster, ","),
		strings.Join(unreachable, "; "), e.Error,
	}
}

// remotePackageEntry mirrors one element of GET
// /remotes/remote/{id}/package-versions.
type remotePackageEntry struct {
	Node           string `json:"node"`
	LastRefresh    int64  `json:"last-refresh"`
	RunningKernel  string `json:"running-kernel"`
	RunningVersion string `json:"running-version"`
	Versions       []struct {
		Package string `json:"package"`
		Version string `json:"version"`
		State   string `json:"state"`
	} `json:"versions"`
}

// newRemotePackageVersionsCmd builds `pmx pdm remote package-versions <remote>`.
func newRemotePackageVersionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "package-versions <remote>",
		Short: "Show the package versions of a remote's nodes",
		Long: "Show the versions of the main packages on each node of a remote, with the running " +
			"kernel and version. The data is as of the last update refresh.",
		Example: `  pmx pdm remote package-versions cluster-a`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			resp, err := deps.PDM.Remotes.ListRemotePackageVersions(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("get the package versions of remote %q: %w", args[0], err)
			}
			var items []json.RawMessage
			if resp != nil {
				items = rawItemsOf(resp)
			}
			items = nonNilItems(items)
			entries, err := nodeDecodeArray[remotePackageEntry](items)
			if err != nil {
				return fmt.Errorf("decode package versions of remote %q: %w", args[0], err)
			}

			rows := [][]string{}
			for _, e := range entries {
				row := func(pkg, version, state string) []string {
					return []string{
						e.Node, pkg, version, state, e.RunningKernel, e.RunningVersion, epoch.Format(e.LastRefresh),
					}
				}
				if len(e.Versions) == 0 {
					rows = append(rows, row("", "", ""))
				}
				for _, v := range e.Versions {
					rows = append(rows, row(v.Package, v.Version, v.State))
				}
			}
			res := output.Result{
				Headers: []string{
					"NODE", "PACKAGE", "VERSION", "STATE", "RUNNING KERNEL", "RUNNING VERSION", "LAST REFRESH",
				},
				Rows: rows,
				Raw:  items,
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
}
