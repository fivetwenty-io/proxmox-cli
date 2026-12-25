package pdm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	pveclient "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/client"
	pdmremotes "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/remotes"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/config"
	"github.com/fivetwenty-io/proxmox-cli/internal/optionschema"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// validRemoteTypes are the remote-entry type enum values accepted by
// POST /remotes/remote, per the PDM API schema.
var validRemoteTypes = []string{"pve", "pbs"}

// validRemoteRrdTimeframes are the RRD time-frame enum values accepted by
// GET /remotes/remote/{id}/rrddata, per the PDM API schema.
var validRemoteRrdTimeframes = []string{"hour", "day", "week", "month", "year", "decade"}

// validRemoteRrdConsolidations are the RRD consolidation-function enum
// values accepted by GET /remotes/remote/{id}/rrddata, per the PDM API schema.
var validRemoteRrdConsolidations = []string{"MAX", "AVERAGE"}

// remoteSecretKeys are the credential fields that must never be echoed back
// to the user. They are forwarded to the API on add/update but the API's GET
// responses include the stored value, so it must be stripped from ls/show output.
var remoteSecretKeys = []string{"token"}

// resolveRemoteSecretRef resolves a ${NAME} or keychain:PATH reference. It is
// config.ResolveSecret, the resolver context secrets use, held in a variable so
// tests can drive the keychain branch without touching a real keychain.
var resolveRemoteSecretRef = config.ResolveSecret

// resolveRemoteToken turns a --token value into the secret to send. A value
// shaped like a reference (${NAME}, $NAME, or keychain:PATH) is resolved through
// the same resolver context secrets use, and a reference that cannot be resolved
// is an error rather than a literal, so a mistyped variable name can never be
// registered as the remote's access token. Any other value is the literal
// secret, which draws a warning on stderr because it is now in shell history
// and the process list. No error text quotes the value.
func resolveRemoteToken(cmd *cobra.Command, value string) (string, error) {
	if !config.IsSecretReference(value) {
		if value != "" {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "WARN: --token carries the access token inline, where shell "+
				"history and the process list can see it; prefer ${ENV_VAR} or keychain:PATH")
		}
		return value, nil
	}

	ref := value
	// Rewrite $NAME as ${NAME} so an unset variable is reported, not used as a literal.
	if strings.HasPrefix(ref, "$") && !strings.HasPrefix(ref, "${") {
		ref = "${" + ref[1:] + "}"
	}

	resolved, err := resolveRemoteSecretRef(ref)
	if err != nil {
		return "", fmt.Errorf("--token: %w", err)
	}
	if resolved == "" {
		return "", fmt.Errorf("--token: reference %q resolved to an empty value", value)
	}

	return resolved, nil
}

// stripRemoteSecrets deletes every key in remoteSecretKeys from fields, in place.
func stripRemoteSecrets(fields map[string]any) {
	for _, k := range remoteSecretKeys {
		delete(fields, k)
	}
}

// newRemoteCmd builds `pmx pdm remote` — manage the PVE/PBS remotes this
// Proxmox Datacenter Manager instance manages (/remotes/remote CRUD), and
// inspect a remote's version, TLS certificate, RRD metrics, cached tasks,
// update summary, and metric-collection status.
func newRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Manage remotes registered with this Proxmox Datacenter Manager",
		Long: "List, inspect, add, update, and remove the PVE/PBS remotes this " +
			"Proxmox Datacenter Manager instance manages, and inspect a remote's " +
			"version, package versions, TLS certificate, RRD metrics, cached tasks, " +
			"update summary, and metric-collection status. The status of all remotes " +
			"can be read at once.",
	}
	cmd.AddCommand(
		newRemoteStatusCmd(),
		newRemotePackageVersionsCmd(),
		newRemoteLsCmd(),
		newRemoteShowCmd(),
		newRemoteAddCmd(),
		newRemoteUpdateCmd(),
		newRemoteDeleteCmd(),
		newRemoteVersionCmd(),
		newRemoteProbeCertificateCmd(),
		newRemoteRrddataCmd(),
		newRemoteTaskCmd(),
		newRemoteUpdatesCmd(),
		newRemoteMetricCollectionCmd(),
	)
	return cmd
}

// remoteListEntry is the decoded shape of one element of GET /remotes/remote.
// Token is deliberately omitted from this struct: it is write-only
// credential material and must never be rendered (the Raw output goes
// through stripRemoteSecrets for the same reason).
type remoteListEntry struct {
	Id     string   `json:"id"`
	Type   string   `json:"type"`
	Authid string   `json:"authid"`
	Nodes  []string `json:"nodes"`
	WebUrl *string  `json:"web-url,omitempty"`

	Folder  *string            `json:"folder,omitempty"`
	Disable *pveclient.PVEBool `json:"disable,omitempty"`
	Cluster *pveclient.PVEBool `json:"cluster,omitempty"`
}

// remoteNode is one cluster node address of a remote, decoded from PDM's
// property-string form: `host`, or `hostname=host,fingerprint=XX` with any
// other keys kept in extra.
type remoteNode struct {
	host        string
	fingerprint string
	extra       []string
}

// parseRemoteNode decodes one element of a remote's nodes list. The bare form
// `host` and the keyed form `hostname=host` both name the host; `fingerprint=`
// names its certificate fingerprint; every other `key=value` pair is kept
// verbatim so no field PDM adds later is silently dropped from the table.
func parseRemoteNode(spec string) remoteNode {
	var node remoteNode

	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		key, value, keyed := strings.Cut(part, "=")

		switch {
		case !keyed && node.host == "":
			node.host = part
		case keyed && key == "hostname" && node.host == "":
			node.host = value
		case keyed && key == "fingerprint":
			node.fingerprint = value
		default:
			node.extra = append(node.extra, strings.ReplaceAll(part, "=", " "))
		}
	}

	return node
}

// formatRemoteNodes renders a remote's nodes list for the table: each node as
// `host (fingerprint X)`, a node without a fingerprint as its bare host, and
// the nodes joined by "; ". The API's own property-string form joins a node's
// host and fingerprint with a comma, which made a multi-node list read as an
// ambiguous run of commas. An element that carries a fingerprint but no host
// belongs to the node before it. JSON and YAML output are not affected.
func formatRemoteNodes(specs []string) string {
	var nodes []remoteNode

	for _, spec := range specs {
		node := parseRemoteNode(spec)

		if node.host == "" && len(nodes) > 0 && len(node.extra) == 0 {
			prev := &nodes[len(nodes)-1]
			if prev.fingerprint == "" {
				prev.fingerprint = node.fingerprint
				continue
			}
		}

		nodes = append(nodes, node)
	}

	cells := make([]string, 0, len(nodes))

	for _, node := range nodes {
		details := append([]string(nil), node.extra...)
		if node.fingerprint != "" {
			details = append([]string{"fingerprint " + node.fingerprint}, details...)
		}

		if len(details) == 0 {
			cells = append(cells, node.host)
			continue
		}

		cells = append(cells, fmt.Sprintf("%s (%s)", node.host, strings.Join(details, ", ")))
	}

	return strings.Join(cells, "; ")
}

// newRemoteLsCmd builds `pmx pdm remote ls` — list every managed remote
// (GET /remotes/remote).
func newRemoteLsCmd() *cobra.Command {
	var folder string
	cmd := &cobra.Command{
		Use:     "ls",
		Short:   "List managed remotes",
		Long:    "List every PVE/PBS remote this Proxmox Datacenter Manager instance is managing.",
		Example: "  pmx pdm remote ls",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)

			params := &pdmremotes.ListRemoteParams{}
			if cmd.Flags().Changed("folder") {
				params.Folder = &folder
			}

			resp, err := deps.PDM.Remotes.ListRemote(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("list remotes: %w", err)
			}

			items := rawItemsOf(resp)
			table, err := cli.DecodePairedRows[remoteListEntry](items, "remote")
			if err != nil {
				return err
			}
			for i := range table {
				stripRemoteSecrets(table[i].Raw)
			}
			sort.Slice(table, func(i, j int) bool { return table[i].Entry.Id < table[j].Entry.Id })

			headers := []string{"ID", "TYPE", "AUTHID", "NODES", "WEB-URL", "FOLDER", "DISABLED", "CLUSTER"}
			rows := make([][]string, 0, len(table))
			raws := make([]map[string]any, 0, len(table))

			for _, t := range table {
				e := t.Entry
				rows = append(rows, []string{
					e.Id, e.Type, e.Authid, formatRemoteNodes(e.Nodes), strPtrString(e.WebUrl),
					strPtrString(e.Folder), pveBoolPtrString(e.Disable), pveBoolPtrString(e.Cluster),
				})
				raws = append(raws, t.Raw)
			}

			res := output.Result{Headers: headers, Rows: rows, Raw: raws}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().StringVar(&folder, "folder", "",
		"only list remotes "+
			"in this remote folder (parent and folder names joined by '/')")
	return cmd
}

// newRemoteShowCmd builds `pmx pdm remote show <id>` — show a single
// remote's configuration (GET /remotes/remote/{id}/config).
func newRemoteShowCmd() *cobra.Command {
	var withDefaults bool
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a single remote's configuration",
		Long: "Show every populated field of a single managed remote's configuration " +
			"(GET /remotes/remote/{id}/config). The access token is write-only and " +
			"never rendered. The API also omits options left at their built-in " +
			"defaults; pass --defaults to also list those, with the value they " +
			"effectively have.",
		Example: "  pmx pdm remote show pve-main",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			resp, err := deps.PDM.Remotes.ListRemoteConfig(cmd.Context(), id)
			if err != nil {
				return fmt.Errorf("get remote %q: %w", id, err)
			}

			fields, err := flattenToMap(resp)
			if err != nil {
				return fmt.Errorf("decode remote %q: %w", id, err)
			}
			stripRemoteSecrets(fields)

			single := stringMap(fields)
			var raw any = fields
			if withDefaults {
				single, raw = optionschema.MergeDefaults(remoteOptionSchemas, single, raw, optionschema.MergeOpts{})
			}

			res := output.Result{Single: single, Raw: raw}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().BoolVar(&withDefaults, "defaults", false,
		"include the unset options with their built-in default values")
	return cmd
}

// remoteFlags collects the remote attribute flags shared by `add` and
// `update`. Every field maps directly onto a CreateRemoteParams /
// UpdateRemoteParams field of the same name.
type remoteFlags struct {
	authid string
	token  string
	nodes  []string
	webUrl string

	folder  string
	disable bool

	// add-only
	createToken string

	// update-only
	del       []string
	digest    string
	aclDigest string
}

// registerCommon binds the attribute flags accepted by both `add` and `update`.
func (rf *remoteFlags) registerCommon(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&rf.authid, "authid", "", "authentication ID on the remote (e.g. 'root@pam' or an API token)")
	f.StringVar(&rf.token, "token", "",
		"the access token's secret: ${ENV_VAR}, $ENV_VAR, or keychain:PATH is resolved by pmx; "+
			"anything else is sent literally (sensitive)")
	f.StringArrayVar(&rf.nodes, "node", nil, "cluster node address of the remote (repeatable)")
	f.StringVar(&rf.webUrl, "web-url", "", "configuration for the web UI URL link generation")
	f.StringVar(&rf.folder, "folder", "", "remote folder to place the remote in (parent and folder names joined by '/')")
	f.BoolVar(&rf.disable, "disable", false, "disable the remote (--disable=false enables it)")
}

// registerAdd binds every flag `add` accepts, including the create-only
// create-token field.
func (rf *remoteFlags) registerAdd(cmd *cobra.Command) {
	rf.registerCommon(cmd)
	cmd.Flags().StringVar(&rf.createToken, "create-token", "",
		"create this API token on the remote and use it instead of the existing authentication details")
}

// registerUpdate binds every flag `update` accepts, including the
// update-only delete/digest fields.
func (rf *remoteFlags) registerUpdate(cmd *cobra.Command) {
	rf.registerCommon(cmd)
	f := cmd.Flags()
	f.StringArrayVar(&rf.del, "delete", nil, "property name to reset to its default (repeatable)")
	f.StringVar(&rf.digest, "digest", "", "only update if the current config digest matches")
	f.StringVar(&rf.aclDigest, "acl-digest", "", "only update if the current ACL config digest matches")
}

// applyUpdate builds the update payload, forwarding optional flags only when set.
func (rf *remoteFlags) applyUpdate(cmd *cobra.Command, p *pdmremotes.UpdateRemoteParams) error {
	fl := cmd.Flags()
	if fl.Changed("authid") {
		p.Authid = &rf.authid
	}
	if fl.Changed("token") {
		token, err := resolveRemoteToken(cmd, rf.token)
		if err != nil {
			return err
		}
		p.Token = &token
	}
	if fl.Changed("node") {
		p.Nodes = rf.nodes
	}
	if fl.Changed("web-url") {
		p.WebUrl = &rf.webUrl
	}
	if fl.Changed("delete") {
		p.Delete = rf.del
	}
	if fl.Changed("digest") {
		p.Digest = &rf.digest
	}
	if fl.Changed("folder") {
		p.Folder = &rf.folder
	}
	if fl.Changed("disable") {
		p.Disable = &rf.disable
	}
	if fl.Changed("acl-digest") {
		p.AclDigest = &rf.aclDigest
	}

	return nil
}

// newRemoteAddCmd builds `pmx pdm remote add <id>` — register a new remote
// (POST /remotes/remote). --type, --authid, --token, and at least one
// --node are required.
func newRemoteAddCmd() *cobra.Command {
	var (
		rf       remoteFlags
		typeFlag string
	)
	cmd := &cobra.Command{
		Use:   "add <id>",
		Short: "Register a new remote",
		Long: "Register a new PVE or PBS remote for this Proxmox Datacenter Manager " +
			"instance to manage (POST /remotes/remote). --type, --authid, --token, and " +
			"at least one --node are required. If --create-token is set, a new API " +
			"token is minted on the remote with that name and used instead of the " +
			"authentication details given here. --token takes the secret literally, or as " +
			"a reference that pmx resolves: ${ENV_VAR}, $ENV_VAR, or keychain:SERVICE[/ACCOUNT]. " +
			"A literal value lands in shell history and the process list, so prefer a reference.",
		Example: `  pmx pdm remote add pve-main --type pve --authid root@pam --token '${PVE_TOKEN_SECRET}' --node pve1
  pmx pdm remote add pbs-main --type pbs --authid root@pam --token '${PBS_TOKEN_SECRET}' --node pbs1`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]
			fl := cmd.Flags()

			if !stringInSlice(typeFlag, validRemoteTypes) {
				return fmt.Errorf("add remote %q: --type must be one of %s (got %q)",
					id, strings.Join(validRemoteTypes, ", "), typeFlag)
			}

			token, err := resolveRemoteToken(cmd, rf.token)
			if err != nil {
				return fmt.Errorf("add remote %q: %w", id, err)
			}

			params := &pdmremotes.CreateRemoteParams{
				Id:     id,
				Type:   typeFlag,
				Authid: rf.authid,
				Token:  token,
				Nodes:  rf.nodes,
			}
			if fl.Changed("create-token") {
				params.CreateToken = &rf.createToken
			}
			if fl.Changed("web-url") {
				params.WebUrl = &rf.webUrl
			}
			if fl.Changed("folder") {
				params.Folder = &rf.folder
			}
			if fl.Changed("disable") {
				params.Disable = &rf.disable
			}

			err = deps.PDM.Remotes.CreateRemote(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("add remote %q: %w", id, err)
			}

			res := output.Result{Message: fmt.Sprintf("Remote %q added.", id)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&typeFlag, "type", "", "remote type: pve|pbs (required)")
	rf.registerAdd(cmd)
	cli.MustMarkRequired(cmd, "type")
	cli.MustMarkRequired(cmd, "authid")
	cli.MustMarkRequired(cmd, "token")
	cli.MustMarkRequired(cmd, "node")
	return cmd
}

// newRemoteUpdateCmd builds `pmx pdm remote update <id>` — update an
// existing managed remote (PUT /remotes/remote/{id}). Only flags explicitly
// set are sent; use --delete to reset properties to their default instead.
// The remote's type cannot be changed after creation.
func newRemoteUpdateCmd() *cobra.Command {
	var rf remoteFlags
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update a managed remote",
		Long: "Update an existing managed remote (PUT /remotes/remote/{id}). Only " +
			"flags explicitly set are sent; use --delete to reset properties to their " +
			"default instead. The remote's type cannot be changed after creation.",
		Example: "  pmx pdm remote update pve-main --node pve1 --node pve2",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			if !anyFlagChanged(cmd.Flags()) {
				return fmt.Errorf("update remote %q: no changes requested: pass at least one flag", id)
			}

			params := &pdmremotes.UpdateRemoteParams{}
			if err := rf.applyUpdate(cmd, params); err != nil {
				return fmt.Errorf("update remote %q: %w", id, err)
			}

			err := deps.PDM.Remotes.UpdateRemote(cmd.Context(), id, params)
			if err != nil {
				return fmt.Errorf("update remote %q: %w", id, err)
			}

			res := output.Result{Message: fmt.Sprintf("Remote %q updated.", id)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	rf.registerUpdate(cmd)
	return cmd
}

// newRemoteDeleteCmd builds `pmx pdm remote delete <id>` — remove a managed
// remote (DELETE /remotes/remote/{id}).
func newRemoteDeleteCmd() *cobra.Command {
	var (
		deleteToken bool
		yes         bool
	)
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Remove a managed remote",
		Long: "Remove a remote this instance is managing (DELETE /remotes/remote/{id}). " +
			"Pass --delete-token to also delete the API token on the remote. This is " +
			"destructive: pass --yes/-y to confirm.",
		Example: "  pmx pdm remote delete pve-main --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			if !yes {
				return fmt.Errorf("refusing to delete remote %q without confirmation: pass --yes/-y", id)
			}

			params := &pdmremotes.DeleteRemoteParams{}
			if cmd.Flags().Changed("delete-token") {
				params.DeleteToken = &deleteToken
			}

			err := deps.PDM.Remotes.DeleteRemote(cmd.Context(), id, params)
			if err != nil {
				return fmt.Errorf("delete remote %q: %w", id, err)
			}

			res := output.Result{Message: fmt.Sprintf("Remote %q deleted.", id)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&deleteToken, "delete-token", false, "also delete the API token on the remote")
	f.BoolVarP(&yes, "yes", "y", false, "confirm the destructive operation without prompting")
	return cmd
}

// newRemoteVersionCmd builds `pmx pdm remote version <id>` — query a
// remote's Proxmox version (GET /remotes/remote/{id}/version).
func newRemoteVersionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "version <id>",
		Short:   "Query a remote's version",
		Long:    "Query the Proxmox version running on a managed remote (GET /remotes/remote/{id}/version).",
		Example: "  pmx pdm remote version pve-main",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			resp, err := deps.PDM.Remotes.ListRemoteVersion(cmd.Context(), id)
			if err != nil {
				return fmt.Errorf("get version of remote %q: %w", id, err)
			}

			fields, err := flattenToMap(resp)
			if err != nil {
				return fmt.Errorf("decode version of remote %q: %w", id, err)
			}

			res := output.Result{Single: stringMap(fields), Raw: fields}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	return cmd
}

// newRemoteProbeCertificateCmd builds `pmx pdm remote probe-certificate
// <id>` — re-probe a configured node's TLS certificate without using the
// pinned fingerprint, to detect rotation (POST
// /remotes/remote/{id}/probe-certificate).
func newRemoteProbeCertificateCmd() *cobra.Command {
	var node string
	cmd := &cobra.Command{
		Use:   "probe-certificate <id>",
		Short: "Re-probe a remote node's TLS certificate",
		Long: "Re-probe a configured node's TLS certificate without using the pinned " +
			"fingerprint, to detect a rotated certificate (POST " +
			"/remotes/remote/{id}/probe-certificate). This never modifies the remote's " +
			"stored configuration. It shows whether the certificate is trusted and, when it " +
			"isn't, the certificate details and fingerprint.",
		Example: "  pmx pdm remote probe-certificate pve-main --node pve1",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			params := &pdmremotes.CreateRemoteProbeCertificateParams{Node: node}

			resp, err := deps.PDM.Remotes.CreateRemoteProbeCertificate(cmd.Context(), id, params)
			if err != nil {
				return fmt.Errorf("probe certificate for remote %q node %q: %w", id, node, err)
			}
			if resp == nil {
				return fmt.Errorf("probe certificate for remote %q node %q: empty response from server", id, node)
			}

			res, err := probeResult(*resp)
			if err != nil {
				return fmt.Errorf("probe certificate for remote %q node %q: %w", id, node, err)
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().StringVar(&node, "node", "", "hostname of the configured node to probe (required)")
	cli.MustMarkRequired(cmd, "node")
	return cmd
}

// remoteRrdEntry is the decoded shape of one element of
// GET /remotes/remote/{id}/rrddata.
type remoteRrdEntry struct {
	Time                         int64    `json:"time"`
	MetricCollectionResponseTime *float64 `json:"metric-collection-response-time,omitempty"`
}

// newRemoteRrddataCmd builds `pmx pdm remote rrddata <id>` — read RRD
// metric-collection data points for a remote (GET
// /remotes/remote/{id}/rrddata).
func newRemoteRrddataCmd() *cobra.Command {
	var (
		timeframe string
		cf        string
	)
	cmd := &cobra.Command{
		Use:   "rrddata <id>",
		Short: "Read a remote's metric-collection RRD data",
		Long: "Read RRD (round-robin database) metric-collection data points for a " +
			"remote over the given time frame and consolidation function (GET " +
			"/remotes/remote/{id}/rrddata).",
		Example: "  pmx pdm remote rrddata pve-main --timeframe day",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			id := args[0]

			if !stringInSlice(timeframe, validRemoteRrdTimeframes) {
				return fmt.Errorf("get rrddata for remote %q: --timeframe must be one of %s (got %q)",
					id, strings.Join(validRemoteRrdTimeframes, ", "), timeframe)
			}
			if !stringInSlice(cf, validRemoteRrdConsolidations) {
				return fmt.Errorf("get rrddata for remote %q: --cf must be one of %s (got %q)",
					id, strings.Join(validRemoteRrdConsolidations, ", "), cf)
			}

			params := &pdmremotes.ListRemoteRrddataParams{Cf: cf, Timeframe: timeframe}

			resp, err := deps.PDM.Remotes.ListRemoteRrddata(cmd.Context(), id, params)
			if err != nil {
				return fmt.Errorf("get rrddata for remote %q: %w", id, err)
			}

			items := rawItemsOf(resp)
			entries := make([]remoteRrdEntry, 0, len(items))

			for _, raw := range items {
				var e remoteRrdEntry

				err := json.Unmarshal(raw, &e)
				if err != nil {
					return fmt.Errorf("decode rrd datapoint for remote %q: %w", id, err)
				}

				entries = append(entries, e)
			}

			headers := []string{"TIME", "METRIC-COLLECTION-RESPONSE-TIME"}
			rows := make([][]string, 0, len(entries))

			for _, e := range entries {
				rows = append(rows, []string{
					strconv.FormatInt(e.Time, 10), float64PtrString(e.MetricCollectionResponseTime),
				})
			}

			res := output.Result{Headers: headers, Rows: rows, Raw: decodeRawList(items)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&timeframe, "timeframe", "", "RRD time frame: hour|day|week|month|year|decade (required)")
	f.StringVar(&cf, "cf", "AVERAGE", "RRD consolidation function: MAX|AVERAGE")
	cli.MustMarkRequired(cmd, "timeframe")
	return cmd
}
