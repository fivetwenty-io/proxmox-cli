package pdm

import (
	"fmt"

	"github.com/spf13/cobra"

	pdmpbs "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pbs"
	pdmpve "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/pve"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// newPbsResourcesCmd builds `pmx pdm pbs resources <remote>`.
func newPbsResourcesCmd() *cobra.Command {
	var maxAge int64
	cmd := &cobra.Command{
		Use:   "resources <remote>",
		Short: "List the node and datastores of a PBS remote",
		Long: "List the node and the datastores of a PBS remote, with their usage " +
			"(GET /pbs/remotes/{remote}/resources). Answers may be cached; --max-age 0 asks for fresh data.",
		Example: "  pmx pdm pbs resources pbs-main",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote := args[0]

			params := &pdmpbs.ListRemotesResourcesParams{}
			if cmd.Flags().Changed("max-age") {
				params.MaxAge = &maxAge
			}
			resp, err := deps.PDM.Pbs.ListRemotesResources(cmd.Context(), remote, params)
			if err != nil {
				return fmt.Errorf("list resources of PBS remote %q: %w", remote, err)
			}

			entries := decodeRawList(rawItemsOf(resp))
			headers := []string{"TYPE", "ID", "NAME", "CPU", "MEM", "MAXMEM", "DISK", "MAXDISK", "UPTIME",
				"MAINTENANCE", "ERROR"}
			keys := []string{"type", "id", "name", "cpu", "mem", "maxmem", "disk", "maxdisk", "uptime",
				"maintenance", "error"}
			rows := make([][]string, 0, len(entries))
			for _, e := range entries {
				row := make([]string, len(keys))
				for i, k := range keys {
					row[i] = scalarString(e[k])
				}
				rows = append(rows, row)
			}

			res := output.Result{Headers: headers, Rows: rows, Raw: entries}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().Int64Var(&maxAge, "max-age", 0, "maximum age in seconds of cached data")
	return cmd
}

// newPveNodeCapabilitiesCmd builds `pmx pdm pve node capabilities`.
func newPveNodeCapabilitiesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capabilities",
		Short: "Show what a PVE remote's node supports",
		Long:  "Show what a node of a PVE remote supports for its guests.",
	}
	cmd.AddCommand(newPveNodeCapabilitiesCPUCmd())
	return cmd
}

// pveCPUModel is one QEMU CPU model a node supports.
type pveCPUModel struct {
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
	Custom bool   `json:"custom"`
}

// newPveNodeCapabilitiesCPUCmd builds `pmx pdm pve node capabilities cpu`.
func newPveNodeCapabilitiesCPUCmd() *cobra.Command {
	var arch string
	cmd := &cobra.Command{
		Use:   "cpu <remote> <node>",
		Short: "List the QEMU CPU models a PVE remote's node supports",
		Long: "List the QEMU CPU models that a node of a PVE remote supports, including custom models " +
			"(GET /pve/remotes/{remote}/nodes/{node}/capabilities/qemu/cpu).",
		Example: "  pmx pdm pve node capabilities cpu pve-main pve1",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			remote, node := args[0], args[1]

			params := &pdmpve.ListRemotesNodesCapabilitiesQemuCpuParams{}
			if cmd.Flags().Changed("arch") {
				params.Arch = &arch
			}
			resp, err := deps.PDM.Pve.ListRemotesNodesCapabilitiesQemuCpu(cmd.Context(), remote, node, params)
			if err != nil {
				return fmt.Errorf("list CPU models of node %q on PVE remote %q: %w", node, remote, err)
			}
			items := rawItemsOf(resp)
			models, err := nodeDecodeArray[pveCPUModel](items)
			if err != nil {
				return fmt.Errorf("decode CPU models of node %q on PVE remote %q: %w", node, remote, err)
			}

			rows := make([][]string, 0, len(models))
			for _, m := range models {
				rows = append(rows, []string{m.Name, m.Vendor, boolPtrString(&m.Custom)})
			}
			res := output.Result{Headers: []string{"NAME", "VENDOR", "CUSTOM"}, Rows: rows, Raw: decodeRawList(items)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().StringVar(&arch, "arch", "", "CPU architecture of the node, such as x86_64 or aarch64")
	return cmd
}
