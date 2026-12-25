package pdm

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pdmceph "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/ceph"

	"github.com/fivetwenty-io/proxmox-cli/internal/apiclient"
	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// cephFlagToggles holds one value for each global OSD flag that
// `ceph flags-update` can set.
type cephFlagToggles struct {
	noautoscale, nobackfill, nodeepScrub, nodown, noin, noout bool
	norebalance, norecover, noscrub, notieragent, noup, pause bool
}

// newCephFlagsUpdateCmd builds `pmx pdm ceph flags-update <cluster>`
// (PUT /ceph/clusters/{cluster}/flags).
func newCephFlagsUpdateCmd() *cobra.Command {
	var t cephFlagToggles
	cmd := &cobra.Command{
		Use:   "flags-update <cluster>",
		Short: "Set or clear the global OSD flags of a Ceph cluster",
		Long: "Set or clear global OSD flags of a Ceph cluster. Give --<flag> to set a flag and " +
			"--<flag>=false to clear it, and flags that are not given keep their state. Setting " +
			"--pause stops all client reads and writes on the cluster until it is cleared. The change " +
			"runs as a task on the remote that the cluster is reached through. The command blocks until it " +
			"finishes unless --async is set. " + cli.WaitBoundHelp,
		Example: `  pmx pdm ceph flags-update <cluster> --noout
  pmx pdm ceph flags-update <cluster> --noout=false --norebalance=false`,
		Args: cobra.ExactArgs(1),
	}

	specs := []struct {
		name, help string
		value      *bool
	}{
		{"noautoscale", "stop the PG autoscaler from changing pool PG counts", &t.noautoscale},
		{"nobackfill", "suspend backfilling of PGs", &t.nobackfill},
		{"nodeep-scrub", "disable deep scrubbing", &t.nodeepScrub},
		{"nodown", "ignore OSD failure reports, so that OSDs are not marked down", &t.nodown},
		{"noin", "do not mark OSDs back in when they start", &t.noin},
		{"noout", "do not mark OSDs out automatically", &t.noout},
		{"norebalance", "suspend rebalancing of PGs", &t.norebalance},
		{"norecover", "suspend recovery of PGs", &t.norecover},
		{"noscrub", "disable scrubbing", &t.noscrub},
		{"notieragent", "suspend cache tiering activity", &t.notieragent},
		{"noup", "do not let OSDs start", &t.noup},
		{"pause", "pause reads and writes, which stops all client I/O", &t.pause},
	}
	for _, s := range specs {
		cmd.Flags().BoolVar(s.value, s.name, false, s.help)
	}

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		deps := cli.GetDeps(cmd)
		cluster := args[0]

		changed := false
		set := func(name string, v *bool) *bool {
			if !cmd.Flags().Changed(name) {
				return nil
			}
			changed = true
			return v
		}
		params := &pdmceph.UpdateClustersFlagsParams{
			Noautoscale: set("noautoscale", &t.noautoscale),
			Nobackfill:  set("nobackfill", &t.nobackfill),
			NodeepScrub: set("nodeep-scrub", &t.nodeepScrub),
			Nodown:      set("nodown", &t.nodown),
			Noin:        set("noin", &t.noin),
			Noout:       set("noout", &t.noout),
			Norebalance: set("norebalance", &t.norebalance),
			Norecover:   set("norecover", &t.norecover),
			Noscrub:     set("noscrub", &t.noscrub),
			Notieragent: set("notieragent", &t.notieragent),
			Noup:        set("noup", &t.noup),
			Pause:       set("pause", &t.pause),
		}

		if !changed {
			return fmt.Errorf("no Ceph flags to change on cluster %q: pass at least one flag", cluster)
		}

		resp, err := deps.PDM.Ceph.UpdateClustersFlags(cmd.Context(), cluster, params)
		if err != nil {
			return fmt.Errorf("update flags of Ceph cluster %q: %w", cluster, err)
		}
		var raw json.RawMessage
		if resp != nil {
			raw = *resp
		}
		return finishCephFlagsTask(cmd, deps, raw, fmt.Sprintf("Flags of Ceph cluster %q updated.", cluster))
	}
	return cmd
}

// finishCephFlagsTask follows the task that changes the flags. It runs on the
// remote the cluster is reached through, so the server names it with a remote
// UPID ([<product>:]<remote>!UPID:...), which is polled through that remote.
func finishCephFlagsTask(cmd *cobra.Command, deps *cli.Deps, raw json.RawMessage, msg string) error {
	if s := string(raw); s == "" || s == "null" || s == `""` {
		return deps.Out.Render(cmd.OutOrStdout(), output.Result{Message: msg}, deps.Format)
	}

	upid, err := apiclient.RemoteUPIDFromRaw(raw)
	if err != nil {
		return err
	}
	prefix, _, qualified := strings.Cut(upid, "!UPID:")
	if !qualified {
		// Without a remote name there is nothing to poll, so hand back the UPID.
		return cli.RenderUPID(cmd, deps, upid)
	}
	if remote, found := strings.CutPrefix(prefix, "pbs:"); found {
		return finishRemoteAsync(cmd, deps, remote, raw, msg)
	}
	return finishPveRemoteAsync(cmd, deps, strings.TrimPrefix(prefix, "pve:"), raw, msg)
}

// newCephOsdCmd builds `pmx pdm ceph osd`, which marks the OSDs of a Ceph
// cluster in or out.
func newCephOsdCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "osd",
		Short: "Mark Ceph OSDs in or out",
		Long:  "Mark the OSDs of a Ceph cluster in or out of the data placement.",
	}
	cmd.AddCommand(newCephOsdMarkCmd("in"), newCephOsdMarkCmd("out"))
	return cmd
}

// newCephOsdMarkCmd builds `pmx pdm ceph osd in|out <cluster> <osdid>`
// (POST /ceph/clusters/{cluster}/osd/{osdid}/in|out).
func newCephOsdMarkCmd(state string) *cobra.Command {
	long := "Mark an OSD as in, so that the cluster places data on it again. This moves data."
	if state == "out" {
		long = "Mark an OSD as out, so that the cluster drains its data to other OSDs. This moves data."
	}

	var yes bool
	cmd := &cobra.Command{
		Use:     state + " <cluster> <osdid>",
		Short:   "Mark an OSD as " + state,
		Long:    long + " Pass --yes/-y to confirm, or answer the prompt on a terminal.",
		Example: "  pmx pdm ceph osd " + state + " <cluster> 3 --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			cluster, osdid := args[0], args[1]

			ok, err := cli.ConfirmDestructive(cmd, yes,
				fmt.Sprintf("mark OSD %q of Ceph cluster %q %s", osdid, cluster, state),
				fmt.Sprintf("Mark OSD %s of Ceph cluster %s %s?", osdid, cluster, state))
			if err != nil {
				return err
			}
			if !ok {
				res := output.Result{Message: "Nothing was changed."}
				return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
			}

			mark := deps.PDM.Ceph.CreateClustersOsdIn
			if state == "out" {
				mark = deps.PDM.Ceph.CreateClustersOsdOut
			}
			if err := mark(cmd.Context(), cluster, osdid); err != nil {
				return fmt.Errorf("mark OSD %q of Ceph cluster %q %s: %w", osdid, cluster, state, err)
			}

			res := output.Result{Message: fmt.Sprintf("OSD %q of Ceph cluster %q marked %s.", osdid, cluster, state)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "confirm the operation without prompting")
	return cmd
}
