# API Coverage Audit

This report compares every `pmx` subtree command against the Proxmox VE API it
wraps. It identifies flags, parameters, and subcommands the underlying API
supports but the CLI does not yet expose.

Three sources were compared for each command:

1. The Proxmox VE API specification (`apidoc.json`), which is the source of
   truth for every endpoint, method, and parameter.
2. The `proxmox-apiclient-go` Go binding, generated from that specification.
3. The `pmx` CLI commands and the flags they define.

> **Remediation note (2026-06-26, extended 2026-07-04).** Every gap identified
> in this audit — high severity and medium severity alike — has since been
> closed in the CLI. The sections below (High-severity gaps through The
> deprecated-endpoint case in pool) describe the state as it was on the audit
> date and are kept only as the historical record of what was found and when
> it was fixed; none of the "missing" language in them is still true. Read
> [Coverage status as of 2026-07-04](#coverage-status-as-of-2026-07-04) below
> for the current picture instead.
>
> Fixed in the first pass (2026-06-26): appliance and container template
> management (`pmx pve storage`), single-task status (`pmx pve task`), OIDC login
> (`pmx auth login --oidc`), SDN fabric redistribute and interfaces flags
> plus per-node SDN status views, storage OCI pull and upload checksums, QEMU
> convenience and discovery flags, node config/ceph/replication reads and
> console-proxy and execute commands, cluster firewall single-item reads and
> bulk/cpu-flags previews, the LXC container-to-template command, and pool
> modernization to non-deprecated endpoints. The client pin was bumped to
> v3.2.10.
>
> Fixed in a follow-up completion pass (2026-07-04): the remaining ten true
> gaps a corrected, per-method re-audit turned up (the original ~60-gap
> estimate had counted methods that were already wired through map-dispatch
> call sites, `Raw` passthroughs, or same-named methods on a different
> service). See [Coverage status as of 2026-07-04](#coverage-status-as-of-2026-07-04).

## Audit date and versions

- Audited: 2026-06-26
- CLI: current `main` (`internal/cli/`)
- API client referenced by the CLI: `proxmox-apiclient-go` v3.2.8
- API client checkout used for the audit: v3.2.10
- Specification: `proxmox-apiclient-go/_data/apidoc.json`

## The short version

The CLI is in excellent shape. Across all ten subtrees, no command is missing a
core create, update, or delete verb, and the common parameters on those verbs are
already exposed. Most of what remains is read-only convenience, deprecated
parameters that Proxmox itself discourages, or internal endpoints that have no
place in an operator CLI.

Two stand out.

First, the Go client has **zero coverage gaps**. Every endpoint in the
specification has a corresponding method in `proxmox-apiclient-go`. None of the gaps
below require a client change — every remediation is CLI wiring against methods
that already exist. No client release is needed; the only client-related task is
the routine version bump described below.

Second, only three gaps rise to high severity, each a single contained piece of
work:

- `pmx pve storage` cannot list or download appliance and container templates (the
  `pveam` equivalent).
- `pmx pve task` cannot read a single task's status in one shot.
- `pmx auth` cannot complete an OpenID Connect login, even though Proxmox
  supports OIDC realms and the client exposes the handshake.

## Coverage at a glance

| Subtree | Leaf commands | Endpoint coverage | Missing params | Missing subcommands | Client gaps | High-severity gaps |
|---|---|---|---|---|---|---|
| access | 39 | 42 / 48 | 3 (all deprecated) | 4 (auth primitives) | 0 | 0 |
| api | 7 | login params 7 / 7 | 0 | 1 (OIDC login) | 0 | 1 |
| cluster | ~189 | 160 / 181 | 4 (backup, legacy) | 21 (12 are index GETs) | 0 | 0 |
| lxc | 51 | 38 / 43 | 2 (`unused[n]`) | 1 (template convert) | 0 | 0 |
| node | ~95 | ~140 | 2 (`location`, `mailnotification`) | ~24 (~11 medium) | 0 | 0 |
| pool | 5 | 7 / 7 | 0 | 0 | 0 | 0 |
| qemu | ~60 | create ~88 / 91 | minor only | ~5 (internal) | 0 | 0 |
| sdn | 72 | 36 / 38 | 2 (`redistribute`, `interfaces`) | 2 + 12 node views | 0 | 0 |
| storage | 22 | 24 / 27 | 2 (upload checksum) | 2 (aplinfo, oci pull) | 0 | 1 |
| task | 5 | 4 / 5 | 0 | 1 (status) | 0 | 1 |

"Endpoint coverage" counts endpoints reached by at least one CLI command and
excludes pure directory-index endpoints where noted. Parameter counts exclude
path and context values (such as node and VM ID) that the CLI supplies
positionally. Both tables reflect the audit date; see the next section for the
current state.

## Coverage status as of 2026-07-04

A follow-up pass re-verified this audit against the CLI as it stands today,
after the `proxmox-apiclient-go` client pin moved to v3.3.0. The pass corrected
the original gap estimate: a plain textual grep for `.Nodes.<Method>(` /
`.Cluster.<Method>(` had missed methods that were already called indirectly —
through a map-dispatch value (used as a func reference rather than a direct
call), through a `Raw` HTTP passthrough that bypasses the typed method, or
through a same-named method that actually belongs to a different service
(node-scoped vs. cluster-scoped SDN views share names like `GetSdnZones`).
Reading every call site individually brought the true remaining gap count
from roughly sixty down to ten, all of which are now closed:

| Area | Command added | What it exposes |
|---|---|---|
| Node Ceph | `pmx pve node ceph cmd-safety` | Whether a stop/destroy action on a Ceph service is currently safe to perform |
| Node Ceph | `pmx pve node ceph osd lv-info <osdid>` | LVM logical-volume detail (name, path, size, UUID, volume group) backing an OSD |
| Node Ceph | `pmx pve node ceph osd metadata <osdid>` | Detailed OSD runtime metadata, including backing devices |
| SDN | `pmx pve sdn zone show <zone>` | Cluster-config single-item zone detail, distinct from the per-node runtime `sdn status zones get` |
| SDN | `pmx pve sdn vnet show <vnet>` | Cluster-config single-item VNet detail |
| SDN | `pmx pve sdn subnet show <vnet> <subnet>` | Cluster-config single-item subnet detail |
| Pool | `pmx pve pool show <poolid>` | Single-item pool detail; later folded into `pool get` (with `show` kept as an alias) since both rendered the same data |
| QEMU firewall | `pmx pve qemu firewall log`, `refs`, `ipset update-member` | Brings VM firewall command parity with the equivalent LXC container commands |

Two related, non-coverage fixes landed alongside the gap closure:

- `pmx pve qemu console` and `pmx pve lxc console` now call the typed
  `CreateQemu{Vncproxy,Termproxy,Spiceproxy}` / `CreateLxc{...}` client
  methods instead of a raw HTTP passthrough; the CLI surface, flags, and
  output are unchanged.
- Connecting to a context with `tls.tofu: true` (or `pmx context add --tofu`)
  now offers interactive Trust-On-First-Use certificate pinning on an unknown
  self-signed certificate instead of failing outright; see the
  [README](../README.md#tls-trust) for the full behavior. This is opt-in and
  does not change the default (CA-chain-only) verification behavior.

No coverage gaps remain open as of this pass.

### Endpoints added by the SDK 3.10 client bump

These three commands cover Proxmox VE API endpoints that did not exist at the time of the audit above; they were added once the `proxmox-apiclient-go` client pin moved to v3.10, and are not part of the ten-gap count.

| Area | Command added | What it exposes |
|---|---|---|
| Node Ceph | `pmx pve node ceph releases` | The Ceph releases the node's package sources offer, with available, default, and unsupported flags; answers without a configured Ceph cluster |
| Node Ceph | `pmx pve node ceph restart-bulk` | Rolling restart of the node's OSDs one at a time, with --dry-run printing the worker's plan, --only-outdated, --resume, and --set-noout=false |
| Cluster Ceph | `pmx pve cluster ceph restart-bulk` | Rolling restart of one Ceph daemon type (mon, mgr, mds, or osd) across the cluster, with --dry-run printing the worker's plan and --only-outdated for OSDs |

### Endpoints added by the SDK 3.11 client bump

These three commands cover Proxmox VE API endpoints that arrived with the `proxmox-apiclient-go` v3.11 client. They manage the Ceph health checks an operator has muted, and like the 3.10 additions they are not part of the ten-gap count. Muting needs `Sys.Modify` on `/`, and reading the list needs `Sys.Audit` or `Datastore.Audit` on `/`.

| Area | Command added | What it exposes |
|---|---|---|
| Cluster Ceph | `pmx pve cluster ceph health-mute list` | The muted Ceph health checks, with whether each mute is sticky, when it expires, and what the check reports, on servers running pve-manager 9.2.12 or newer |
| Cluster Ceph | `pmx pve cluster ceph health-mute create` | Mutes one health check by code, with --ttl for an expiry and --sticky to keep the mute when the check gets worse, and it is also reachable as `mute` |
| Cluster Ceph | `pmx pve cluster ceph health-mute delete` | Unmutes one health check by code so it counts towards the cluster status again, and it is also reachable as `unmute` |

### Endpoints added by the SDK 3.14 client bump

These commands cover Proxmox VE and Proxmox Backup Server API endpoints that arrived with the `proxmox-apiclient-go` v3.14 client. Like the earlier client additions, they are not part of the ten-gap count.

| Area | Command added | What it exposes |
|---|---|---|
| Qemu guest agent | `pmx pve qemu agent <vmid> get-cpustats`, `get-disks`, `get-diskstats`, `get-load` | The four guest-agent statistics queries, which return CPU counters, the disk list, per-disk I/O counters, and the load average from inside the guest |
| Storage plugins | `pmx pve storage plugin list`, `pmx pve storage plugin show <type>` | The server's storage plugin index, with each plugin's display name, origin, supported and default content types, and (in json and yaml) its property schema. `list` takes `--origin builtin|custom` |
| Storage plugins | `/plugins` and `/plugins/storage` (`ListPlugins`, `ListStorage`) | Index-only. Both endpoints only list the names of their child paths, so no command wraps them, and `plugin list` reads the real index below them |
| Node maintenance | `pmx pve node maintenance enable`, `pmx pve node maintenance disable` | Requests or leaves HA node maintenance mode (`PUT /nodes/{node}/maintenance`). `enable` migrates HA-managed guests away, so it asks for confirmation or `--yes` |
| SAN | `pmx pve cluster san list\|status`, `pmx pve node san list\|luns`, `pmx pve node san iscsi list\|status\|targets`, `pmx pve node san nvmeof list\|controllers\|status`, `pmx pve node san nvmeof controller delete`, `pmx pve node scan nvmeof` | Cluster-wide and per-node SAN reads, the NVMe-oF discovery scan, and the controller disconnect, which asks for confirmation and runs as a task |
| Multipath | `pmx pve cluster multipath list`, `override show\|set`, `wwid list\|show\|create\|set\|delete` | The cluster-wide multipath maps by WWID and the verbatim override sections; `wwid delete` asks for confirmation, and every change accepts `--digest` |
| Node access log | `pmx pve node access-log`, `pmx pve node access-log stats`, `pmx pbs node access-log`, `pmx pbs node access-log stats` | The API proxy request log with every server filter under its API name, cursor paging (the next cursor goes to stderr on table output), and a statistics summary. PBS adds `--user-agent` |
| Node apt history and changelogs | `pmx pve node apt {history,termlog,installed-changelog,transaction-changelogs,update-changelogs}`, and the same five under `pmx pbs node apt` | Package transaction history with time filters, the terminal log of a transaction as plain text, and the changelogs of installed packages, of a transaction, and of pending updates, with the entries in the json and yaml output |

### Endpoints added by the SDK 3.16 client bump: the Datacenter Manager itself

These commands cover Proxmox Datacenter Manager endpoints that act on the Datacenter Manager and arrived with the `proxmox-apiclient-go` v3.16 client. Like the earlier client additions, they are not part of the ten-gap count.

| Area | Command added | What it exposes |
|---|---|---|
| PDM remote folders | `pmx pdm config folder ls\|add\|update\|delete`, `pmx pdm config folder notes show\|update` | The folders that remotes are organized in and their notes. `delete` asks for `--yes`, and a notes update sends the digest of the current notes unless `--digest` is given |
| PDM Ceph | `pmx pdm ceph flags-update <cluster>`, `pmx pdm ceph osd in\|out <cluster> <osdid>` | The global OSD flags of a remote's Ceph cluster, followed as a remote task, and marking an OSD in or out, which asks for confirmation |
| PDM node | `pmx pdm node apt {history,termlog,installed-changelog,transaction-changelogs,update-changelogs}`, `pmx pdm node access-log`, `pmx pdm node access-log stats` | The same package history and request log views as the `pve` and `pbs` trees |
| PDM remotes | `pmx pdm remote status`, `pmx pdm remote task migrations`, `pmx pdm remote package-versions <remote>` | The status of each remote, the guest migration tasks, and the package versions on a remote's nodes |
| PDM access | `pmx pdm user passwd <userid>`, `pmx pdm permission projection` | Password changes, and the effective privilege masks of the ticket session |
| PDM Ceph | `/ceph/clusters/{cluster}/osd/{osdid}` (`GetClustersOsd`) | Index-only. The endpoint only lists the names of its child paths, so no command wraps it |

### Proxmox Datacenter Manager remote operations added by the SDK 3.16 client bump

These commands act on the PVE and PBS remotes of a Proxmox Datacenter Manager.

| Area | Command added | What it exposes |
|---|---|---|
| Remote guest configuration | `pmx pdm pve qemu update`, `pmx pdm pve lxc update` | The CPU, memory, and general options, the name or hostname, tags, and notes, with `--delete`, `--revert`, and `--digest`. The server rejects every other option |
| Remote guest power | `pmx pdm pve qemu reboot\|reset\|suspend`, `pmx pdm pve lxc reboot`, and `--overrule-shutdown` on both `stop` commands | `suspend --todisk` hibernates the VM |
| Remote bulk actions | `pmx pdm pve bulk start\|shutdown\|hibernate\|migrate` | One task on the remote for the guests listed in `--vmid` |
| Remote nodes | `pmx pdm pve node update\|reboot\|shutdown`, `pmx pdm pbs reboot\|shutdown` | Node notes and node power, which asks for confirmation |
| Remote reads | `pmx pdm pbs resources`, `pmx pdm pve node capabilities cpu` | The node and datastores of a PBS remote, and the CPU models of a PVE node |
| Remote apt history | `apt {history,termlog,installed-changelog,transaction-changelogs,update-changelogs}` under `pmx pdm pve node` and `pmx pdm pbs node` | The package history and changelogs of a remote's node |
| Remote index endpoints | `/pve/remotes/{remote}/bulk-action`, `.../bulk-action/guest`, `.../nodes/{node}/capabilities`, `.../capabilities/qemu` (`ListRemotesBulkAction`, `ListRemotesBulkActionGuest`, `ListRemotesNodesCapabilities`, `ListRemotesNodesCapabilitiesQemu`) | Index-only. They only list the names of their child paths, so no command wraps them |

## High-severity gaps (historical, resolved)

These three blocked real operator workflows at audit time; each has since been
closed (see the remediation note at the top). Each mapped to a client method
that already existed.

### Storage cannot manage appliance and container templates

`pmx pve storage` exposes no command for the appliance index. Proxmox uses this index
(the `pveam` workflow) to list available LXC and appliance templates and to
download one onto a storage. Both endpoints are wrapped by the client but unwired
in the CLI:

- `GET /nodes/{node}/aplinfo` lists available templates (`nodes.ListAplinfo`).
- `POST /nodes/{node}/aplinfo` downloads a template to a storage, taking
  `storage` and `template` (`nodes.CreateAplinfo`).

Suggested shape: `pmx pve storage aplinfo list` and `pmx pve storage aplinfo download`.

### Task status cannot be read without blocking

`pmx pve task` can list tasks, stream a log, wait for completion, and stop a task,
but it cannot fetch a single task's current status in one call. Today the only
way to learn a task's exit status is `pmx pve task wait`, which blocks until the task
finishes. The status endpoint and its typed response already exist
(`GET /nodes/{node}/tasks/{upid}/status`, `nodes.ListTasksStatus`).

Suggested shape: `pmx pve task status <upid>`.

### OpenID Connect login is not supported

`pmx auth login` covers password, API token, and TOTP/two-factor
authentication, but not OIDC. Proxmox supports OpenID Connect realms, and the
client exposes both handshake calls (`CreateOpenidAuthUrl` and
`CreateOpenidLogin`), yet no CLI command drives them. An operator on an
OIDC-only realm cannot log in.

Suggested shape: `pmx auth login --oidc`, which would request the
authorization URL, accept the pasted redirect, and complete the login.

## Medium-severity gaps (historical, resolved)

These would have added coverage without blocking any core workflow; all are
now closed (see the remediation note at the top).

### sdn — fabric configuration is incomplete

Two parameters on the SDN fabric commands have no flag, which prevents fully
defining a non-WireGuard fabric from the CLI:

- `fabric create` and `fabric set` are missing `redistribute`, which controls
  BGP and OSPF route redistribution.
- `fabric node create` and `fabric node set` are missing `interfaces`, the
  per-node interface list that OpenFabric and OSPF nodes require.

Both struct fields already exist as `[]json.RawMessage`, so the work is a CLI
flag plus a decision on the value shape that operators will type. Separately, twelve
read-only `GET /nodes/{node}/sdn/...` status views (applied zones, vnets, fabric
neighbors, and routes) are unexposed; they are the only way to inspect applied
per-node SDN state and verify an `apply`.

### storage — OCI pull and upload checksums

- `POST /nodes/{node}/storage/{storage}/oci-registry-pull` pulls an OCI
  container image and is entirely unwired (`nodes.CreateStorageOciRegistryPull`).
- `pmx pve storage upload` cannot send `checksum` or `checksum-algorithm`, so
  uploads cannot be integrity-checked even though `pmx pve storage download-url`
  already supports both. The asymmetry is worth closing for consistency.

### qemu — convenience flags and discovery

Configuration coverage is otherwise near-complete (`create` and `config set`
each expose roughly ninety flags). The gaps are:

- `autostart` is missing on `create` and `config set`.
- The `--cdrom` convenience flag is missing; the workaround is
  `--ide 2=...,media=cdrom`.
- `agent set-user-password` is missing `crypted`, so a pre-hashed password
  cannot be set.
- There is no cluster-wide VM listing (`pmx pve qemu list` is per-node only) and no
  helper to discover valid `--cpu` or `--machine` values.

### node — reads, console proxies, and one config field

`node` is the most complete subtree audited; no create or update verb is missing.
The medium items are mostly read-only or proxy endpoints:

- `config set` is missing the `location` field.
- No `task status` read, no single `replication get`.
- Ceph log, CRUSH rules, CRUSH map, and the config-database views
  (`cfg db`, `cfg raw`, `cfg value`) are unexposed; only the `cfg` index is
  wired.
- The console and proxy verbs (`termproxy`, `vncshell`, `spiceshell`) and the
  batch `execute` endpoint are unexposed.

### cluster — single-item reads

Every write verb is present and fully parameterised. The gaps are read-only:

- No get-single for firewall rules, aliases, group rules, or ipset CIDRs (only
  list).
- No `ha rules get`.
- `GET /cluster/bulk-action/guest` (preview the guests a bulk action would
  affect) and `GET /cluster/qemu/cpu-flags` (supported CPU flags) are unexposed.

### lxc — convert a container to a template

There is no dedicated command to convert an existing container into a template
(`POST /nodes/{node}/lxc/{vmid}/template`, `nodes.CreateLxcTemplate`). The
`pmx pve lxc template` name is already taken by the appliance-download wrapper, and
the only current path is `pmx pve lxc config set --template`.

### access — none

`access` is the best-covered namespace. Every non-deprecated parameter on every
wired command is exposed, and there are no medium-severity gaps.

## Low-severity gaps

Safe to leave open or document rather than build.

- **Deprecated parameters.** Several commands omit parameters that Proxmox itself
  has deprecated, where a supported replacement is already exposed:
  - `access domain sync` omits `full` and `purge` (replaced by
    `--remove-vanished`); `access domain create/set` omits `secure` (replaced by
    the exposed `--mode`).
  - `cluster backup create/set` omits `dow`, `starttime`, and `mailnotification`
    (replaced by `--schedule` and `--notification-mode`); it also omits `quiet`.
  - `node vzdump` omits `mailnotification` (replaced by `--notification-mode`).
  These are best handled by a short note in the help text, not new flags.
- **Restore-only fields.** `lxc create` and `lxc config set` omit `unused[n]`,
  which is meaningful only during restore.
- **Migration internals.** `qemu start` and `qemu stop` omit incoming-migration
  fields (`migration_network`, `migration_type`, `targetstorage`,
  `with-conntrack-state`, `migratedfrom`) that the migration commands set
  internally.
- **Index endpoints.** Across `cluster` (12), `node` (several), `sdn` (2), and
  others, bare directory-index GET endpoints stay unexposed by design, since
  their data is already reachable through child commands. A 2026-07-04
  re-review of this design choice, including `pmx pve cluster jobs` (which lists
  only its `realm-sync` child) and the per-node Ceph directory index,
  confirmed the same judgment holds and left them unexposed.
- **Internal and websocket endpoints.** `dbus-vmstate`, `mtunnel`,
  `vncwebsocket`, `vncticket`, and the access ticket primitives are transport or
  session internals, not operator commands.
- **Auth flow documentation.** The `--otp` and `--tfa-challenge` two-step
  challenge sequence on `auth login` would benefit from a documentation
  example.

## The deprecated-endpoint case in pool (resolved)

At audit time, `pmx pve pool get`, `set`, and `delete` routed through the
deprecated `/pools/{poolid}` endpoint variants rather than the current
`/pools` forms that accept a pool ID as a query parameter, so nested resource
pools (introduced in Proxmox VE 8.x) were not supported. This has since been
fixed: `get`, `set`, `create`, and `delete` all use the current, non-deprecated
`/pools` endpoint. A separate `pmx pve pool show` command briefly targeted the
deprecated-but-still-live single-item `GET /pools/{poolid}` endpoint; it was
folded into `pool get` (which keeps `show` as an alias) because both rendered
the same data and the list-filtered endpoint is the one Proxmox VE recommends.

## The client is complete, and the version pin is current

No namespace turned up a single endpoint missing from `proxmox-apiclient-go`. In the
two largest namespaces the counts match exactly: the specification lists 181
non-SDN cluster endpoints and the client exposes 181; every SDN endpoint, every
node-management endpoint, and every access endpoint likewise has a method. The
client is generated from the specification, and the generation is current.

At audit time the one client-side action was housekeeping: bumping the pin
from v3.2.8 to v3.2.10. That bump has since happened, and the pin has moved
again to v3.3.0, which also brought in the opt-in TLS Trust-On-First-Use
support described in the [README](../README.md#tls-trust).

## Suggested order of work (historical, all complete)

This was the order followed to close the gaps above; it is kept for
reference only, since every item is now done.

1. **High severity, CLI only.** Add `pmx pve storage aplinfo` (list and download),
   `pmx pve task status`, and `pmx auth login --oidc`. Done.
2. **Medium, completeness.** SDN fabric `redistribute` and `interfaces`; storage
   `oci-registry-pull` and upload checksums; the qemu convenience and discovery
   flags; the lxc template-convert command. Done.
3. **Medium, read-only surface.** The single-item reads in `cluster` and `node`,
   the SDN per-node status views, and the node ceph and console-proxy endpoints.
   Done.
4. **Housekeeping.** Bump the `proxmox-apiclient-go` pin from v3.2.8 to v3.2.10, and
   modernise `pool` onto the non-deprecated endpoints to gain nested-pool
   support. Done; the pin has since moved again to v3.3.0.
5. **Documentation.** Note the deprecated parameters and their replacements in
   help text rather than adding flags for them. Done.
6. **Completion pass (2026-07-04).** The ten true remaining gaps a corrected
   per-method audit found: node Ceph command-safety and OSD LV-info/metadata,
   SDN zone/vnet/subnet single-item show, pool single-item show, and QEMU
   firewall command parity with LXC (`log`, `refs`, `ipset update-member`).
   Done — see [Coverage status as of 2026-07-04](#coverage-status-as-of-2026-07-04).
