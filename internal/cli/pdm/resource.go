package pdm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	pdmresources "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/resources"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// validResourceTypes are the resource-type enum values accepted by
// --resource-type on `resource ls` (GET /resources/list), per the PDM API schema.
var validResourceTypes = []string{"storage", "qemu", "lxc", "network", "datastore", "node"}

// newResourceCmd builds `pmx pdm resource` — list and inspect the aggregated
// PVE/PBS resources this Proxmox Datacenter Manager instance collects from
// its managed remotes (/resources).
func newResourceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resource",
		Short: "List and inspect aggregated resources across managed remotes",
		Long: "List PVE/PBS resources (guests, storages, nodes, datastores, networks) collected " +
			"from every managed remote, and inspect resource counts, subscription status, and " +
			"top entities by CPU/memory usage.",
	}
	cmd.AddCommand(
		newResourceLsCmd(),
		newResourceLocationInfoCmd(),
		newResourceStatusCmd(),
		newResourceSubscriptionCmd(),
		newResourceTopEntitiesCmd(),
	)
	return cmd
}

// resourceListWrapper is the decoded shape of one element of GET
// /resources/list: a per-remote envelope carrying either an error or that
// remote's resources.
type resourceListWrapper struct {
	Error     *string           `json:"error,omitempty"`
	Remote    string            `json:"remote"`
	Resources []json.RawMessage `json:"resources"`
}

// resourceTypeOf returns the resource kind to show in the TYPE column. PDM
// ids lead with the literal segment "remote" ("remote/<remote>/guest/100"), so
// the id prefix names nothing useful; the entry's "type" field does. The id
// prefix remains as the fallback for an entry without that field.
func resourceTypeOf(entry map[string]any, id string) string {
	if typ, ok := entry["type"].(string); ok && typ != "" {
		return typ
	}

	before, _, ok := strings.Cut(id, "/")
	if !ok {
		return ""
	}

	return before
}

// newResourceLsCmd builds `pmx pdm resource ls` — list every resource
// collected from every managed remote (GET /resources/list).
//
// The API groups resources by remote, and each individual resource entry is
// one of several kinds (PVE guest, node, storage, network; PBS datastore,
// node) with no fields shared across every kind except "id". This command
// flattens the per-remote groups into one row per resource. TYPE is the
// resource's own "type" field (pve-qemu, pve-storage, pbs-datastore, ...); an
// entry that carries none falls back to the first segment of its id. A remote
// that failed to respond renders as a single "error" row instead of being
// silently dropped.
func newResourceLsCmd() *cobra.Command {
	var (
		folder       string
		maxAge       int64
		resourceType string
		search       string
		view         string
	)
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List resources from every managed remote",
		Long: "List PVE/PBS resources collected from every managed remote (GET /resources/list). " +
			"Each row is one resource; a remote that failed to respond renders as a single " +
			"\"error\" row instead of being silently dropped.",
		Example: `  pmx pdm resource ls
  pmx pdm resource ls --resource-type qemu --search web`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			fl := cmd.Flags()

			if resourceType != "" && !stringInSlice(resourceType, validResourceTypes) {
				return fmt.Errorf("list resources: --resource-type must be one of %s (got %q)",
					strings.Join(validResourceTypes, ", "), resourceType)
			}

			params := &pdmresources.ListListParams{}
			if fl.Changed("folder") {
				params.Folder = new(folder)
			}
			if fl.Changed("max-age") {
				params.MaxAge = new(maxAge)
			}
			if fl.Changed("resource-type") {
				params.ResourceType = new(resourceType)
			}
			if fl.Changed("search") {
				params.Search = new(search)
			}
			if fl.Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Resources.ListList(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("list resources: %w", err)
			}

			type resourceRow struct {
				remote, typ, id, name, node, status string
				lock                                string
				raw                                 map[string]any
			}
			var rows []resourceRow

			for _, wrapperRaw := range rawItemsOf(resp) {
				var w resourceListWrapper

				err := json.Unmarshal(wrapperRaw, &w)
				if err != nil {
					return fmt.Errorf("decode resource wrapper: %w", err)
				}

				if w.Error != nil {
					rows = append(rows, resourceRow{
						remote: w.Remote,
						typ:    "error",
						status: *w.Error,
						raw:    map[string]any{"remote": w.Remote, "error": *w.Error},
					})
					continue
				}

				for _, resRaw := range w.Resources {
					var m map[string]any

					err := json.Unmarshal(resRaw, &m)
					if err != nil {
						return fmt.Errorf("decode resource entry: %w", err)
					}
					m["remote"] = w.Remote

					id, _ := m["id"].(string)
					typ := resourceTypeOf(m, id)
					name, _ := m["name"].(string)
					node, _ := m["node"].(string)
					status, _ := m["status"].(string)
					lock, _ := m["lock"].(string)

					rows = append(rows, resourceRow{
						remote: w.Remote, typ: typ, id: id, name: name, node: node, status: status, lock: lock, raw: m,
					})
				}
			}

			sort.Slice(rows, func(i, j int) bool {
				if rows[i].remote != rows[j].remote {
					return rows[i].remote < rows[j].remote
				}
				return rows[i].id < rows[j].id
			})

			headers := []string{"REMOTE", "TYPE", "ID", "NAME", "NODE", "STATUS", "LOCK"}
			tableRows := make([][]string, 0, len(rows))
			raws := make([]map[string]any, 0, len(rows))

			for _, r := range rows {
				tableRows = append(tableRows, []string{r.remote, r.typ, r.id, r.name, r.node, r.status, r.lock})
				raws = append(raws, r.raw)
			}

			res := output.Result{Headers: headers, Rows: tableRows, Raw: raws}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.Int64Var(&maxAge, "max-age", 0, "maximum age (seconds) of cached remote resources")
	f.StringVar(&resourceType, "resource-type", "",
		"only list this resource type: storage|qemu|lxc|network|datastore|node")
	f.StringVar(&search, "search", "", "search term to filter resources")
	f.StringVar(&view, "view", "", "view name")
	f.StringVar(&folder, "folder", "",
		"only list resources of remotes "+
			"in this remote folder (parent and folder names joined by '/')")
	return cmd
}

// newResourceLocationInfoCmd builds `pmx pdm resource location-info` — show
// the location info of the selected view, or of every remote
// (GET /resources/location-info). The response is a map keyed by remote name,
// so the table has one row per remote, sorted by name.
func newResourceLocationInfoCmd() *cobra.Command {
	var (
		maxAge int64
		view   string
	)
	cmd := &cobra.Command{
		Use:   "location-info",
		Short: "Show the location info of every remote or of a view",
		Long: "Show the cached location info of each remote in the selected view, or of every " +
			"remote when --view is omitted (GET /resources/location-info). The server refreshes " +
			"entries older than --max-age.",
		Example: `  pmx pdm resource location-info
  pmx pdm resource location-info --view production --max-age 0`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			fl := cmd.Flags()

			params := &pdmresources.ListLocationInfoParams{}
			if fl.Changed("max-age") {
				params.MaxAge = new(maxAge)
			}
			if fl.Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Resources.ListLocationInfo(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("get resource location info: %w", err)
			}

			byRemote := map[string]any{}
			if resp != nil && len(*resp) > 0 {
				if err := json.Unmarshal(*resp, &byRemote); err != nil {
					return fmt.Errorf("decode resource location info: %w", err)
				}
			}

			names := make([]string, 0, len(byRemote))
			for name := range byRemote {
				names = append(names, name)
			}
			sort.Strings(names)

			rows := make([][]string, 0, len(names))
			for _, name := range names {
				rows = append(rows, []string{name, scalarString(byRemote[name])})
			}

			res := output.Result{Headers: []string{"REMOTE", "LOCATION"}, Rows: rows, Raw: byRemote}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.Int64Var(&maxAge, "max-age", 0, "maximum age (seconds) of cached location info")
	f.StringVar(&view, "view", "", "view name")
	return cmd
}

// resourceStatusSingle flattens the status summary into one key per value, so
// that each count and statistic is its own table row ("qemu.running",
// "pve_memory_stats.used") instead of a nested JSON blob. Lists, such as the
// failed remotes, stay as compact JSON.
func resourceStatusSingle(fields map[string]any) map[string]string {
	single := make(map[string]string, len(fields))

	for key, value := range fields {
		group, ok := value.(map[string]any)
		if !ok {
			single[key] = scalarString(value)
			continue
		}

		for name, v := range group {
			single[key+"."+name] = scalarString(v)
		}
	}

	return single
}

// newResourceStatusCmd builds `pmx pdm resource status` — show the amount of
// configured/seen resources by type (GET /resources/status).
func newResourceStatusCmd() *cobra.Command {
	var (
		folder string
		maxAge int64
		view   string
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show resource counts and utilization across managed remotes",
		Long: "Show the number of configured and failed remotes, the node, guest, storage, datastore, and " +
			"SDN zone counts by state, and the CPU, memory, and storage usage (GET /resources/status).",
		Example: "  pmx pdm resource status",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			fl := cmd.Flags()

			params := &pdmresources.ListStatusParams{}
			if fl.Changed("folder") {
				params.Folder = new(folder)
			}
			if fl.Changed("max-age") {
				params.MaxAge = new(maxAge)
			}
			if fl.Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Resources.ListStatus(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("get resource status: %w", err)
			}

			fields, err := flattenToMap(resp)
			if err != nil {
				return fmt.Errorf("decode resource status: %w", err)
			}

			res := output.Result{Single: resourceStatusSingle(fields), Raw: fields}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.Int64Var(&maxAge, "max-age", 0, "maximum age (seconds) of cached remote resources")
	f.StringVar(&view, "view", "", "view name")
	f.StringVar(&folder, "folder", "",
		"only count resources of remotes "+
			"in this remote folder (parent and folder names joined by '/')")
	return cmd
}

// resourceSubscriptionEntry is the decoded shape of one element of
// GET /resources/subscription.
type resourceSubscriptionEntry struct {
	Error  *string `json:"error,omitempty"`
	Remote string  `json:"remote"`
	State  string  `json:"state"`
}

// newResourceSubscriptionCmd builds `pmx pdm resource subscription` — show
// the subscription status of every managed remote (GET /resources/subscription).
func newResourceSubscriptionCmd() *cobra.Command {
	var (
		maxAge  int64
		verbose bool
		view    string
	)
	cmd := &cobra.Command{
		Use:     "subscription",
		Short:   "Show the subscription status of every managed remote",
		Long:    "Show the subscription status of every managed remote (GET /resources/subscription).",
		Example: "  pmx pdm resource subscription --verbose",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			fl := cmd.Flags()

			params := &pdmresources.ListSubscriptionParams{}
			if fl.Changed("max-age") {
				params.MaxAge = new(maxAge)
			}
			if fl.Changed("verbose") {
				params.Verbose = new(verbose)
			}
			if fl.Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Resources.ListSubscription(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("list resource subscriptions: %w", err)
			}

			items := rawItemsOf(resp)
			table, err := cli.DecodePairedRows[resourceSubscriptionEntry](items, "resource subscription")
			if err != nil {
				return err
			}
			sort.Slice(table, func(i, j int) bool { return table[i].Entry.Remote < table[j].Entry.Remote })

			headers := []string{"REMOTE", "STATE", "ERROR"}
			rows := make([][]string, 0, len(table))
			raws := make([]map[string]any, 0, len(table))

			for _, t := range table {
				rows = append(rows, []string{t.Entry.Remote, t.Entry.State, strPtrString(t.Entry.Error)})
				raws = append(raws, t.Raw)
			}

			res := output.Result{Headers: headers, Rows: rows, Raw: raws}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.Int64Var(&maxAge, "max-age", 0, "maximum age (seconds) of cached subscription state")
	f.BoolVar(&verbose, "verbose", false, "include per-node subscription information")
	f.StringVar(&view, "view", "", "view name")
	return cmd
}

// validLeaderboardTypes are the list names accepted by --leaderboard-type on
// `resource top-entities`, per the PDM API schema.
var validLeaderboardTypes = []string{
	"guest-cpu", "guest-memory", "guest-net-in", "guest-net-out", "guest-disk-read", "guest-disk-write",
	"node-cpu", "node-memory", "storage-usage",
}

// guestIORanking is one element of the guest-io list: the guests ranked by one
// byte rate, such as guest-net-in.
type guestIORanking struct {
	Ranking string            `json:"ranking"`
	Entries []json.RawMessage `json:"entries"`
}

// newResourceTopEntitiesCmd builds `pmx pdm resource top-entities` — show
// the resources with the highest usage across every managed remote (GET
// /resources/top-entities). Each list is already ranked by the server, so
// rows preserve API order and are not re-sorted.
func newResourceTopEntitiesCmd() *cobra.Command {
	var (
		leaderboards []string
		timeframe    string
		view         string
	)
	cmd := &cobra.Command{
		Use:   "top-entities",
		Short: "Show the top entities by resource usage",
		Long: "Show the resources with the highest usage across every managed remote (GET " +
			"/resources/top-entities). Without --leaderboard-type the server calculates the " +
			"guest-cpu, node-cpu, and node-memory lists. Each list is already ranked by the server; " +
			"rows preserve that order and are not re-sorted. The guest I/O rankings always use daily " +
			"history and ignore --timeframe.",
		Example: `  pmx pdm resource top-entities --timeframe day
  pmx pdm resource top-entities --leaderboard-type guest-memory --leaderboard-type storage-usage`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			fl := cmd.Flags()

			if timeframe != "" && !stringInSlice(timeframe, validRemoteRrdTimeframes) {
				return fmt.Errorf("get top entities: --timeframe must be one of %s (got %q)",
					strings.Join(validRemoteRrdTimeframes, ", "), timeframe)
			}
			for _, l := range leaderboards {
				if !stringInSlice(l, validLeaderboardTypes) {
					return fmt.Errorf("get top entities: --leaderboard-type must be one of %s (got %q)",
						strings.Join(validLeaderboardTypes, ", "), l)
				}
			}

			params := &pdmresources.ListTopEntitiesParams{}
			if fl.Changed("leaderboard-type") {
				params.LeaderboardType = leaderboards
			}
			if fl.Changed("timeframe") {
				params.Timeframe = new(timeframe)
			}
			if fl.Changed("view") {
				params.View = new(view)
			}

			resp, err := deps.PDM.Resources.ListTopEntities(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("get top entities: %w", err)
			}

			type group struct {
				metric string
				items  []json.RawMessage
			}
			groups := []group{
				{"guest-cpu", resp.GuestCpu},
				{"guest-memory", resp.GuestMemory},
				{"node-cpu", resp.NodeCpu},
				{"node-memory", resp.NodeMemory},
				{"storage-usage", resp.StorageUsage},
			}
			for _, raw := range resp.GuestIo {
				var r guestIORanking
				if err := json.Unmarshal(raw, &r); err != nil {
					return fmt.Errorf("decode top-entities guest-io ranking: %w", err)
				}
				groups = append(groups, group{r.Ranking, r.Entries})
			}

			headers := []string{"METRIC", "REMOTE", "RESOURCE-ID"}
			var rows [][]string
			var raws []map[string]any

			for _, g := range groups {
				for _, raw := range g.items {
					var m map[string]any

					err := json.Unmarshal(raw, &m)
					if err != nil {
						return fmt.Errorf("decode top-entities %s entry: %w", g.metric, err)
					}

					remote, _ := m["remote"].(string)
					id := ""
					if resMap, ok := m["resource"].(map[string]any); ok {
						id, _ = resMap["id"].(string)
					}
					m["metric"] = g.metric

					rows = append(rows, []string{g.metric, remote, id})
					raws = append(raws, m)
				}
			}

			res := output.Result{Headers: headers, Rows: rows, Raw: raws}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&leaderboards, "leaderboard-type", nil,
		"only calculate this list: "+strings.Join(validLeaderboardTypes, "|")+" (repeatable)")
	f.StringVar(&timeframe, "timeframe", "", "RRD time frame: hour|day|week|month|year|decade")
	f.StringVar(&view, "view", "", "view name")
	return cmd
}
