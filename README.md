# pmx

A comprehensive command-line interface for the Proxmox VE, Proxmox Backup
Server, and Proxmox Datacenter Manager APIs, built on
[`proxmox-apiclient-go`](https://github.com/fivetwenty-io/proxmox-apiclient-go).

`pmx` manages multiple named Proxmox contexts, authenticates with API tokens or
password tickets, blocks on long-running tasks by default, and renders every
command as a table (Unicode or ASCII borders), plain text, JSON, or YAML.

Read FiveTwenty's [announcement introducing pmx](https://fivetwenty.io/insights/introducing-proxmox-cli-pmx-pve-pbs-pdm/)
for the background and a tour of the CLI. The [Proxmox CLI insights](https://fivetwenty.io/insights/proxmox/cli/)
collect all published feature guides and operational walkthroughs.

## Features

- Multiple named contexts in `~/.config/pmx/config.yml`, switchable per command
  with `pmx context select` or the `--context` flag.

- Token and password (ticket + CSRF) authentication, with secrets resolved from
  environment variables, the system keychain, or literals.

- Structured output in four formats: `table` (default), `plain`, `json`, and
  `yaml` (JSON/YAML preserve native API types).

- Block-by-default on asynchronous tasks (VM/CT lifecycle, snapshots, services),
  with `--async` to return the task UPID immediately and `--wait-timeout` to
  stop waiting after a number of seconds while the server keeps running the
  task.

- Node administration over SSH and rsync, plus an interactive shell and remote
  exec.

- Proxmox Backup Server support: contexts with `product: pbs` drive the full
  `pmx pbs` command group: datastores, snapshots, sync/prune/GC/verify jobs,
  access control, tape backup, and a raw API passthrough.

- Proxmox Datacenter Manager support: contexts with `product: pdm` drive the
  full `pmx pdm` command group: managed-remote directory, aggregated
  resources/SDN/Ceph, subscription pool management, access control, the
  instance's own node/config administration, automated installation, and
  proxied PVE/PBS remote operations.

- Persona-aware binary: run it as `pmx` for the combined tree, or as `pve`/
  `pbs`/`pdm` (a symlink to the same binary) to hoist that product's commands
  straight onto the root (see [Personas](#personas)).

- JSONL audit logs written to `~/.pmx/logs/`, with secrets redacted.

- Config-driven nested Proxmox VE labs with `pmx lab`, including networking,
  storage, and scoped access (see [Lab environments](#lab-environments-pmx-lab)).

- Read-only audits of the Proxmox VE BOSH CPI's resources with `pmx cpi`, such as
  `pmx cpi disk-audit` for persistent disks (see
  [Auditing BOSH persistent disks](#auditing-bosh-persistent-disks)).

- Semantic exit codes (0–9) for scripting.

## Installation

### Homebrew (macOS and Linux)

```bash
brew install --cask fivetwenty-io/tap/pmx
```

This installs `pmx`, the `pve`/`pbs`/`pdm` persona symlinks, man pages for every command tree, and bash, zsh, and fish completions for `pmx` and for each persona. The macOS binaries are signed with an Apple Developer ID and notarized. Homebrew quarantines cask artifacts, and macOS 26 would otherwise hold the first launch of a quarantined command-line binary at a confirmation prompt, so the cask clears the quarantine flag from `pmx` when it installs. For maintainers, the tap lives in the separate [`fivetwenty-io/homebrew-tap`](https://github.com/fivetwenty-io/homebrew-tap) GitHub repository. GoReleaser generates the cask during a release. The release workflow then adds the install steps that link the personas, the man pages, and the completions, and it pushes the finished cask to the tap with the `HOMEBREW_TAP_GITHUB_TOKEN` repository secret on `proxmox-cli`.

### Download a release archive

Pre-built archives are published on the [Releases page](https://github.com/fivetwenty-io/proxmox-cli/releases)
for `darwin/arm64`, `linux/amd64`, `linux/arm64`, `freebsd/amd64`,
`freebsd/arm64`, and `windows/amd64`. The `darwin` binaries are signed and
notarized.

```bash
# Pick your platform; example: macOS Apple Silicon.
VERSION=1.0.0
PLATFORM=darwin_arm64   # or linux_amd64, linux_arm64, freebsd_amd64, freebsd_arm64
BASE="https://github.com/fivetwenty-io/proxmox-cli/releases/download/v${VERSION}"

curl -fsSLO "${BASE}/pmx_${VERSION}_${PLATFORM}.tar.gz"
curl -fsSLO "${BASE}/pmx_${VERSION}_SHA256SUMS"

# Verify the checksum, then extract.
shasum -a 256 -c "pmx_${VERSION}_SHA256SUMS" --ignore-missing
tar -xzf "pmx_${VERSION}_${PLATFORM}.tar.gz"
```

Each archive contains the `pmx` binary, `README.md`, `LICENSE`, and a
`share/` tree with man pages for every command tree (`pmx`, `pve`, `pbs`,
`pdm`) and shell completions for `pmx` and each persona (mirroring what `make
install` lays down under a prefix; see below):

```
pmx
README.md
LICENSE
share/man/man1/*.1
share/man/man5/*.5
share/bash-completion/completions/{pmx,pve,pbs,pdm}.bash
share/zsh/site-functions/_{pmx,pve,pbs,pdm}
share/fish/vendor_completions.d/{pmx,pve,pbs,pdm}.fish
```

Install the binary and, optionally, the `share/` tree:

```bash
sudo install pmx /usr/local/bin/pmx
sudo cp -r share /usr/local/   # man pages + completions (optional)
```

Windows users download `pmx_${VERSION}_windows_amd64.zip`, verify against the
`SHA256SUMS` file, and place `pmx.exe` on their `PATH`.

Release archives ship only the `pmx` binary; create the `pve`/`pbs`/`pdm`
persona symlinks yourself if you want them (see [Personas](#personas)):

```bash
sudo ln -s pmx /usr/local/bin/pve
sudo ln -s pmx /usr/local/bin/pbs
sudo ln -s pmx /usr/local/bin/pdm
```

### Download a `.deb` or `.rpm` package

Debian/Ubuntu and Fedora/RHEL packages are published alongside the archives
on the [Releases page](https://github.com/fivetwenty-io/proxmox-cli/releases)
for `linux/amd64` and `linux/arm64`, named
`pmx_<version>_linux_<arch>.deb`/`.rpm`. Each package installs `pmx` to
`/usr/bin/pmx`, the `pve`/`pbs`/`pdm` persona symlinks, man pages (gzipped)
under `/usr/share/man/`, shell completions for `pmx` and each persona under
`/usr/share/{bash-completion,zsh,fish}/`, and `LICENSE` under
`/usr/share/doc/pmx/`; no separate symlink or `share/` setup step needed.

```bash
# Debian/Ubuntu
curl -fsSLO "https://github.com/fivetwenty-io/proxmox-cli/releases/download/v${VERSION}/pmx_${VERSION}_linux_amd64.deb"
sudo apt install ./pmx_${VERSION}_linux_amd64.deb

# Fedora/RHEL
curl -fsSLO "https://github.com/fivetwenty-io/proxmox-cli/releases/download/v${VERSION}/pmx_${VERSION}_linux_amd64.rpm"
sudo dnf install ./pmx_${VERSION}_linux_amd64.rpm
```

### Install with `go install`

```bash
go install github.com/fivetwenty-io/proxmox-cli/cmd/pmx@latest
```

`go install` places only the `pmx` binary; it does not create persona
symlinks, man pages, or shell completions.

### Build from source

```bash
make build      # builds ./dist/pmx (+ pve/pbs/pdm symlinks) with version ldflags
make install    # installs pmx + pve/pbs/pdm symlinks, man pages, and completions
```

Requires Go 1.27 or newer.

`make install` follows FHS/GNU conventions and defaults to `PREFIX=/usr/local`
(so it typically needs `sudo`):

```bash
sudo make install                        # /usr/local/{bin,share/man,share/*-completion*}
make install PREFIX=$HOME/.local         # per-user prefix, no sudo
make install DESTDIR=/stage PREFIX=/usr  # staged install, for packagers
make uninstall                           # remove everything the matching install placed
```

`DESTDIR` and `PREFIX` combine (`$(DESTDIR)$(PREFIX)/...`) and both `make
install` and `make uninstall` must be run with the same values to stay in
sync. For a quick local dev loop with no `sudo` and no man pages, use:

```bash
make install-user   # copies pmx + pve/pbs/pdm symlinks to $GOPATH/bin (or ~/go/bin)
```

### Man pages

Every command tree ships a man page, generated from the same command
metadata as `--help`: `man pmx` (root, and the same page for every subcommand
prefixed with `pmx-`, e.g. `man pmx-pve-qemu-start`), `man pve` (the `pve`
persona tree, e.g. `man pve-qemu-start`), and likewise for `pbs`/`pdm`, plus
`man pmx-config` (the `~/.config/pmx/config.yml` format, man section 5).
`make install` installs and gzips all of them; to generate them locally
without installing:

```bash
make man   # writes roff pages to ./dist/man/man1 and ./dist/man/man5
```

## Quick start

```bash
# 1. Add a context authenticated with an API token, and make it active.
#    The Proxmox token id "root@pam!automation" maps to --username + --token-id.
pmx context add lab \
  --host pve.example.com \
  --username root@pam \
  --token-id automation \
  --secret '${PMX_TOKEN}' \
  --select

# 2. Use it. (Proxmox VE commands live under `pve`; see Personas below.
#    This is the same as running the `pve` binary/symlink without the prefix.)
pmx pve cluster status
pmx pve node list
pmx pve --node pve1 qemu list
```

The same flow works for the other products: pass `--product pbs` or
`--product pdm` to `pmx context add` (the default port follows the product:
8006 PVE, 8007 PBS, 8443 PDM) and use the matching command group or binary:

```bash
pmx context add backup --product pbs --host pbs.example.com \
  --username root@pam --token-id automation
pmx auth set-token --context backup --token-id automation --secret '${PBS_TOKEN}'
pmx pbs datastore ls --context backup
```

## Personas

`pmx` inspects how it was invoked (`argv[0]`, with any `.exe` suffix
stripped) to decide which command surface to expose:

- Invoked as `pmx` (or anything else, e.g. `go run`/`go test` temp binary names,
  etc.): the combined tree. Proxmox VE resource groups live under
  `pmx pve`, Proxmox Backup Server groups under `pmx pbs`, Proxmox
  Datacenter Manager groups under `pmx pdm`, and the shared commands below
  sit at the root.

- Invoked as `pve`: the Proxmox VE groups (`cluster`, `qemu`, `lxc`, `node`,
  `storage`, `sdn`, `pool`, `access`, `task`) are hoisted directly onto the
  root: `pve node ls` instead of `pmx pve node ls`.

- Invoked as `pbs`: the Proxmox Backup Server groups (`datastore`,
  `snapshot`, `sync`, and the rest of the [Proxmox Backup
  Server](#proxmox-backup-server-pmx-pbs) subtree) are hoisted the same way:
  `pbs datastore ls` instead of `pmx pbs datastore ls`.

- Invoked as `pdm`: the Proxmox Datacenter Manager groups (`remote`,
  `resource`, `sdn`, `ceph`, `subscription`, `user`, `token`, `acl`, `role`,
  `permission`, `tfa`, `realm`, `config`, `node`, `auto-install`, and the
  proxied `pbs`/`pve` remote-operation subtrees, see [Proxmox Datacenter
  Manager](#proxmox-datacenter-manager-pmx-pdm)) are hoisted the same way:
  `pdm remote ls` instead of `pmx pdm remote ls`. Under this persona `pve`
  and `pbs` at the root are the PDM-proxied remote-operation groups, not the
  native `pve`/`pbs` persona trees.

`pve`, `pbs`, and `pdm` are ordinary symlinks (or copies, on platforms
without symlinks) to the same `pmx` binary. `make build`/`make install`
create them automatically; set them up by hand after a release-archive
install with:

```bash
sudo ln -s pmx /usr/local/bin/pve
sudo ln -s pmx /usr/local/bin/pbs
sudo ln -s pmx /usr/local/bin/pdm
```

Every persona (`pmx`, `pve`, `pbs`, and `pdm`) exposes the same top-level
commands, since these operate on the active context rather than a specific
product:

| Command | Purpose |
|---------|---------|
| `context` (alias `ctx`) | Manage named contexts (local config only) |
| `init` | Scaffold local CLI configuration |
| `auth` | Authenticate against the active context: `login`, `logout`, `status`, `refresh`, `whoami`, `set-token`, `set-password` |
| `version` | Active context's server API version; `version client` for CLI build info; `version ping` for a PBS reachability check |
| `ssh` | Open an SSH session to a resolved node |
| `rsync` | Sync files to/from a resolved node over SSH |
| `api` | Raw `get`/`post`/`put`/`delete` passthrough against the active context |

### Breaking change

Earlier `pmx` releases exposed the Proxmox VE resource groups (`cluster`,
`qemu`, `lxc`, `node`, `storage`, `sdn`, `pool`, `access`, `task`) flat at
the root. They now live under `pmx pve` (or at the root of the `pve`
binary):

```bash
# Before              # Now
pmx node list          pmx pve node list        # or: pve node list
pmx qemu start 100     pmx pve qemu start 100    # or: pve qemu start 100
```

`pmx api` also changed meaning. It used to be the authentication command;
that's now the canonical `pmx auth` (unchanged behavior), and `pmx api` is
the raw API passthrough described above. `pmx pbs version`, `pmx pbs api`,
and `pmx pbs ping` moved out of the `pbs` subtree onto the shared root
commands above: use `pmx version`, `pmx api`, and `pmx version ping`
against a `product: pbs` context (or, via the `pbs` binary: `pbs version`,
`pbs api`, `pbs version ping`).

## Configuration

Configuration lives in `~/.config/pmx/config.yml` (override with `--config`).
Files are written `0600` and directories `0700`, atomically.

```yaml
current-context: lab
default-output: table
contexts:
  lab:
    host: pve.example.com
    port: 8006
    protocol: https
    product: pve               # pve (default), pbs, or pdm; selects the API dialect
    realm: pam
    default-node: pve1
    default-output: table      # per-context output format override
    auth:
      type: token
      username: root@pam
      token-id: automation
      secret: ${PMX_TOKEN}     # ${VAR}, $VAR, keychain:path, or a literal
    tls:
      insecure: false
      fingerprint: ""          # pin a hex SHA-256 cert fingerprint
      ca-cert: ""              # path to a PEM CA bundle for custom trust
      tofu: false              # opt-in Trust-On-First-Use cert pinning
    ssh:
      user: root                   # default -l/--user for `pmx ssh`/`pmx rsync`
      port: 22                     # default -p/--port
      identity: ~/.ssh/id_ed25519  # default -i/--identity
      jump: admin@bastion:22       # bastion for ssh and the API; -J and --api-jump override it
    proxy:
      url: socks5h://proxy.example.com:1080  # socks5, socks5h, or http, with no credentials in the URL
      username: pmx                # user name presented to the proxy
      password: ${PMX_PROXY_PASSWORD}  # resolved like auth.secret
      from-env: false              # true honours $HTTPS_PROXY or $HTTP_PROXY and $NO_PROXY instead of url
    timeout:
      connect: 5s                  # TCP connect, to the proxy when one is set
      tls-handshake: 10s           # TLS handshake
      request: 30s                 # each attempt of one API request, including an upload's body
```

`ssh.jump` tunnels every command through a bastion, both the ssh-based ones (including the `pmx lab` verbs that reach lab guests on their SDN mgmt IPs) and the Proxmox API connection, so a `host:` reachable only from the bastion needs no further setup. API connections go through `ssh -W`, so they reuse the keys, agent, `known_hosts`, and `~/.ssh/config` you already have. TLS is still negotiated against `host:` itself, leaving fingerprint pinning and TOFU unchanged. For one invocation, `-J/--jump` (`--ssh-jump` on `pmx rsync`) overrides the bastion of the ssh-based commands, and `--api-jump` overrides the bastion of the API connection. `ssh.user`, `ssh.port`, and `ssh.identity` configure the node login only. The bastion takes its user and port from the hop string and its key from `~/.ssh/config` or the agent.

The example above sets every key to show its shape. Because it sets both `ssh.jump` and `proxy`, its context would reach the proxy through the bastion. Most contexts need only one of `ssh.jump` and `proxy`, and [Bastions, proxies, and timeouts](#bastions-proxies-and-timeouts) below walks through each case.

Configs written by an earlier version of `pmx` use `targets:` and
`current-target:`. Run `scripts/migrate-config.py` (or
`python3 scripts/migrate-config.py`) to rename those keys in place. The script
is idempotent and supports `--dry-run`.

### TLS trust

By default `pmx` verifies the server certificate against the system CA bundle
(or `tls.ca-cert` / `tls.fingerprint` / `tls.insecure` if the context sets
them). For a self-signed lab or homelab node, set `tls.tofu: true` (or pass
`--tofu` to `pmx context add`) to opt into Trust-On-First-Use pinning, the
same model SSH uses for `known_hosts`. `pmx context copy` carries the
setting over from the source context automatically.

- On an interactive terminal, an unrecognized certificate is shown to you as a
  host + fingerprint prompt; answering `y`/`yes` accepts it for that context
  only, and the accepted fingerprint is cached per context under
  `~/.config/pmx/fingerprints/<context>.json`. Later connections to the same
  context trust that fingerprint without prompting again.

- On a non-interactive run (scripts, CI, piped input), an unrecognized
  certificate is always rejected outright: no prompt, no blocking read on
  stdin. Only fingerprints already cached (or explicitly set via
  `tls.fingerprint`) are trusted.

`tls.tofu` is ignored when `tls.insecure` is set, since that already disables
certificate verification. `tofu` is not a substitute for a real CA-signed
certificate in production; it exists to make self-signed lab nodes usable
without `--insecure`.

### Secret resolution

The `auth.secret` value is resolved in three tiers:

- Environment reference: `${VAR}` or `$VAR`, read from the environment;
  `${VAR}` errors if unset.

- Keychain reference: `keychain:path`, read from the system keychain.

- Literal: any other value is used verbatim, with a one-time stderr warning so
  plaintext secrets in config are visible.

Password login stores a live `session` (ticket + CSRF + expiry) back into the
target; `pmx auth logout` wipes it.

A context's `proxy.password` resolves through the same three tiers, and `pmx context show` redacts it the same way it redacts `auth.secret`.

### Bastions, proxies, and timeouts

A context can reach its API through an ssh bastion, an outbound proxy, or both. The bastion's user and port come from the `ssh.jump` hop string, written as `[user@]host[:port]` or `ssh://[user@]host[:port]`, and its key comes from `~/.ssh/config` or the agent, exactly as it does for `pmx ssh -J`. The API hop runs with `BatchMode=yes` and without a terminal, so it cannot answer a prompt. Run `ssh <bastion>` once to accept the bastion's host key before the first API command, and set `BatchMode` and `ConnectTimeout` in `~/.ssh/config` for every intermediate hop of a chain.

A context behind a bastion only needs the hop:

```yaml
contexts:
  behind-bastion:
    host: pve1.internal
    auth:
      type: token
      username: automation@pve
      token-id: cli
      secret: ${PVE_TOKEN}
    ssh:
      jump: admin@bastion.example.com
```

A context behind a SOCKS5 proxy that asks for credentials keeps the password out of the URL:

```yaml
contexts:
  behind-socks:
    host: pve1.internal
    auth:
      type: token
      username: automation@pve
      token-id: cli
      secret: ${PVE_TOKEN}
    proxy:
      url: socks5h://proxy.example.com:1080
      username: pmx
      password: keychain:pmx-proxy/behind-socks
```

A context can use both, and then the bastion reaches the proxy and the proxy reaches the target. The bastion dials the proxy's address from its own side, so the proxy has to be reachable from the bastion. A `socks5h://` URL also lets the proxy resolve the context's `host` itself, as in this example:

```yaml
contexts:
  double-hop:
    host: pve1.internal
    auth:
      type: token
      username: automation@pve
      token-id: cli
      secret: ${PVE_TOKEN}
    ssh:
      jump: admin@bastion.example.com
    proxy:
      url: socks5h://proxy.dmz.example.com:1080
    timeout:
      connect: 10s
      request: 60s
```

`proxy.url` accepts `socks5://`, `socks5h://`, and `http://`, and pmx does not accept an `https://` proxy yet. `proxy.from-env: true` honours `HTTPS_PROXY` (or `HTTP_PROXY`) and `NO_PROXY` instead of a fixed URL, and pmx never honours `ALL_PROXY`. Without that setting, pmx ignores the proxy variables your shell exports. The proxy password crosses the network in clear text to a `socks5` or `http` proxy. An `http://` proxy carries an `https` context's traffic through a CONNECT tunnel, so TLS still runs end to end. A `protocol: http` context has no TLS to protect it. An `http://` proxy then receives every API request in clear text, including the API credentials in its headers, and a SOCKS5 proxy can read the same clear text as it relays it.

The `timeout` block bounds the API transport, with defaults of `5s` for `connect`, `10s` for `tls-handshake`, and `30s` for `request`. The connect and handshake bounds round up to whole seconds. The request bound applies to each attempt and covers an upload's whole body, so raise it for large transfers over a slow link.

Nine root flags override these settings for one invocation without touching the file:

- `--api-endpoint`

- `--api-jump`

- `--api-proxy`

- `--api-proxy-from-env`

- `--api-ca-cert`

- `--api-fingerprint`

- `--api-connect-timeout`

- `--api-tls-handshake-timeout`

- `--api-request-timeout`

Every flag except `--api-proxy-from-env` has a matching environment variable, such as `PMX_API_JUMP` for `--api-jump`, and a variable that overrides a context prints a `note:` line on standard error. A flag outranks its environment variable, the variable outranks the context's config, and the config outranks the built-in default. `man 5 pmx-config` gives the full rules and their limits.

```bash
# Skip the context's bastion for one command.
pmx --api-jump none pve cluster status

# Send one command through a different proxy. Unlike --api-proxy, the variable
# may carry the proxy's credentials, here read from another variable. The
# password must be percent-encoded if it contains reserved characters.
PMX_API_PROXY="socks5h://pmx:${PROXY_PASSWORD}@other-proxy.example.com:1080" pmx pve node list

# Reach a context that pins its certificate through a local tunnel to the same
# node, skipping any bastion the context sets.
pmx --api-endpoint localhost:18006 --api-jump none pve node list
```

## Contexts

`pmx context` (alias: `pmx ctx`) manages the named Proxmox contexts stored in
the config file, each targeting one product: Proxmox VE, Proxmox Backup
Server, or Proxmox Datacenter Manager. All verbs operate on the local config
and never contact a Proxmox API, except `validate --connect`, which probes
the configured endpoint live.

For a walkthrough of endpoint naming, context selection, credentials, and
reachability checks, see [Managing Proxmox Endpoints With pmx Contexts](https://fivetwenty.io/insights/managing-pmx-contexts/).

```bash
# Add a context. (Or paste the full token id: --token-id 'root@pam!automation')
pmx context add lab \
  --host pve.example.com --username root@pam \
  --token-id automation --secret '${PMX_TOKEN}' --select

# Add a context reached through a bastion and then a SOCKS5 proxy.
pmx context add remote \
  --host pve1.internal --username automation@pve \
  --token-id cli --secret '${REMOTE_PVE_TOKEN}' \
  --ssh-jump admin@bastion.example.com \
  --proxy-url socks5h://proxy.dmz.example.com:1080

# List all contexts (* marks the active one).
pmx context ls

# Show one context (secrets are redacted).
pmx context show lab

# Switch the active context.
pmx ctx select prod
pmx ctx select -         # toggle back to the previous context

# Return to the previous context explicitly.
pmx context previous

# Copy a context to a new name.
pmx context copy lab staging --select

# Rename a context (current/previous pointers follow).
pmx context rename lab lab-old

# List only one product's contexts.
pmx context ls --product pbs

# Edit a context in $EDITOR.
pmx context edit lab

# Remove a context.
pmx context rm old-lab

# Validate one or all contexts (structural checks; add --connect to probe live).
pmx context validate lab
pmx context validate --all
pmx context validate lab --connect
```

The active context is resolved in this order:

1. `--context/-c` flag on any command.
2. `$PMX_CONTEXT` environment variable.
3. `current-context:` in the config file.

Per-context `default-node` and `default-output` fields supply defaults for
`--node` and `--output`. The full resolution order for both fields is:
explicit flag > environment variable (`$PMX_NODE` / `$PMX_OUTPUT`) > context default > built-in default (`""` / `table`).
The node default applies to node-scoped commands; commands whose target's
location is knowable find it themselves unless `--node` is passed
explicitly: guest verbs resolve the guest's actual node from the cluster,
task verbs parse the node from the UPID, replication-job verbs follow the
job's guest, and storage verbs pick a node carrying the storage (see below).

Each context targets one product. The default, `product: pve`, is a Proxmox VE
API endpoint (port 8006); `product: pbs` marks the context as a Proxmox Backup
Server (port 8007 unless `--port` is given) and enables the `pmx pbs` command
group for it (see
[Proxmox Backup Server](#proxmox-backup-server-pmx-pbs) below); `product: pdm`
marks the context as a Proxmox Datacenter Manager (port 8443 unless `--port`
is given) and enables the `pmx pdm` command group for it (see
[Proxmox Datacenter Manager](#proxmox-datacenter-manager-pmx-pdm) below).

```bash
# Add a PBS context (defaults to port 8007), then attach the token secret.
pmx context add backup \
  --product pbs \
  --host pbs.example.com --username root@pam \
  --token-id automation --select
pmx auth set-token --context backup --token-id automation --secret '${PBS_TOKEN}'

# Add a PDM context (defaults to port 8443).
pmx context add dcmgr \
  --product pdm --host pdm.example.com \
  --username root@pam --token-id automation --select
pmx auth set-token --context dcmgr --token-id automation --secret '${PDM_TOKEN}'
```

Passing `--secret '${VAR}'` directly to `context add` also works; prefer an
env or `keychain:` reference over a literal, which lands in shell history
and the config file in plaintext. Single-quote the reference: unquoted,
the shell expands `${VAR}` before `pmx` ever sees it, and the plaintext
secret is what gets stored.

Per-context `ssh.user`, `ssh.port`, and `ssh.identity` fields supply defaults
for `pmx ssh`/`pmx rsync` (and `pmx pve node ssh`/`pmx pve node rsync`):
explicit flag (`-l`/`-p`/`-i` on `pmx ssh`, `--ssh-user`/`--ssh-port`/
`--ssh-identity` on `pmx rsync`) > context `ssh.*` > built-in default
(`root` / `22` / no identity file).

## Authentication

```bash
# Token auth: store the token id + secret on the context (see Quick start).

# Password auth: obtain and persist a ticket + CSRF token.
pmx auth login --username root@pam
pmx auth status            # show the active identity and expiry
pmx auth logout            # invalidate and wipe the stored session

# Two-factor auth (TOTP): first login returns a TFA challenge; re-issue with the
# one-time password and the signed challenge the server returned.
pmx auth login --username root@pam --otp 123456 --tfa-challenge <signed-challenge>

# OIDC login (interactive): prints the authorization URL; open it in a browser,
# authenticate, then paste the full redirect URL at the prompt.
pmx auth login --oidc --realm myoidc

# OIDC login (non-interactive): supply the authorization code and state directly,
# e.g. from a script that completes the browser step out of band.
pmx auth login --oidc --realm myoidc --code <auth-code> --state <state>
```

`auth` is a shared, product-neutral command: `login`, `refresh`, and `whoami` all work
with any context targeting Proxmox VE (PVE), Proxmox Backup Server (PBS), or
Proxmox Datacenter Manager (PDM). The subcommands `status`, `set-token`,
`set-password`, and `logout` also work with any context. The `--otp` flag (one-time password for TOTP-based
two-factor authentication) is PVE-only; PBS and PDM contexts use `--tfa-challenge`
instead. OIDC login via `--oidc` works with all products. The client library handles
per-product API token wire format differences (PVE uses `=` as separator, PBS/PDM use
`:`) automatically, so users configure tokens the same way for all products.

## Output and logging

Every command honors the global `--output/-o` flag (`table`, `ascii`, `plain`,
`json`, `yaml`) or the `PMX_OUTPUT` environment variable. JSON and YAML emit the
full API response with native types; tables show a curated column set, and
`ascii` renders the same tables with ASCII-only borders.

```bash
pmx pve node list -o json | jq '.[].node'
pmx pve cluster resources -o yaml
pmx pve qemu list -o ascii         # ASCII-only table borders
```

Table and ascii output is laid out for the terminal: columns are shortened
to fit its width, widest first, and a shortened cell is marked with `…`. No
cell exceeds 512 columns even when output is piped or redirected, which
bounds an endpoint that returns a large nested payload. Pass `--wide` to
keep every column at its natural width, or set `output.max_width` in the
config file to lay out for a fixed number of columns instead of the
terminal's. `plain`, `json`, and `yaml` are never shortened, so the full
value is always one flag away.

Diagnostic logs are written as JSON Lines to
`~/.pmx/logs/{command}/{subcommand…}/{timestamp}.jsonl` (for example
`~/.pmx/logs/pve/storage/volume/copy/20260714-132051.jsonl`). Set
`log.layout: flat` in the config file (or `PMX_LOG_LAYOUT=flat`) for the
single-directory `{command}[-{subcommand}]-{timestamp}.jsonl` layout instead.
Authorization, cookie, and CSRF headers and `password`/`token`/`secret`
parameters are redacted. The minimum recorded level defaults to `info`;
set `log.level` (`trace`, `debug`, `info`, `warn`, `error`) or
`PMX_LOG_LEVEL` to change it. Suppress log files with `--no-log`; raise
verbosity with `--verbose`, `--debug`, or `--trace`.

Each file is a self-contained audit trail: it opens with an `invocation`
record (command path, positional args with sensitive `key=value` pairs
masked, context, CLI version) and closes with an `exit` record (semantic
exit code, duration, and the error text on failure), so no log file is ever
empty. Passthrough commands whose arguments carry a foreign command line
(`pmx ssh`, `pmx rsync`, `node ssh`/`exec`, `qemu ssh`, `qemu agent exec`)
log only an argument count in place of the argv, since a remote command can
embed credentials in forms no `key=value` scan recognises. Clean up old files with `pmx logs prune --older-than <days>`
(add `--empty` for 0-byte files from older releases, `--dry-run` to
preview), or set `log.retention: <days>` in the config file to both default
that cutoff and run an automatic prune once per day.

`pmx --version` (or `-v`) prints the CLI's own build information (release tag,
short commit, build date, Go toolchain, and OS/arch) without contacting any
server. `make build` and release binaries inject these via ldflags; ad-hoc
`go build` binaries report a dev version with unknown commit. The same
information is available as a command (with `-o json`/`-o yaml` support) via
`pmx version client`.

## Command overview

`pmx` organizes the API into logical groups. VM and container commands that
target a guest by `<vmid|name>` find the guest's node automatically from the
cluster; passing `--node` explicitly pins it (useful to disambiguate duplicate
names). The same applies to task verbs (node parsed from the UPID),
replication-job verbs (node follows the job's guest), and storage verbs (a
node carrying the storage is picked from the cluster). Node-scoped listings
take their node from `--node`/`$PMX_NODE` or the
context's `default-node`; node administration uses the `pmx pve node` subtree. The commands below are shared across every
persona (see [Personas](#personas)); everything else lives under `pmx pve`
(Proxmox VE), `pmx pbs` (Proxmox Backup Server, `product: pbs` contexts), or
`pmx pdm` (Proxmox Datacenter Manager, `product: pdm` contexts).

| Group | Purpose | Sub-commands |
|-------|---------|--------------|
| `init` | Scaffold local CLI configuration | `config` |
| `context` | Named contexts (local config) | `add`, `ls`, `show`, `select`, `previous`, `rm`, `copy`, `edit`, `validate` |
| `auth` | Authenticate against the active context | `login`, `logout`, `status`, `refresh`, `whoami`, `set-token`, `set-password` |
| `version` | Active context's server API version and CLI build info | `version`, `version client`, `version ping` (PBS only) |
| `rsync` | Top-level `rsync` wrapper: sync files to/from a resolved node over SSH (`node:path` operands) | `--ssh-user`, `--ssh-port`, `--ssh-identity`, `--ssh-agent`, `--no-strict` |
| `ssh` | Top-level `ssh` wrapper: open an SSH session to a resolved node | `-l/--user`, `-i/--identity`, `-p/--port`, `-A/--agent`, `--no-strict` |
| `api` | Raw API passthrough against the active context | `get`, `post`, `put`, `delete` |
| `logs` | Local invocation-log maintenance | `prune` |

The top-level alias `pmx ctx` resolves to `pmx context`.

### Proxmox VE (`pmx pve`)

| Group | Purpose | Sub-commands |
|-------|---------|--------------|
| `access` | Users, tokens, groups, roles, ACLs | `user` (with `user token`), `group`, `role`, `acl`, `permissions`, `password` |
| `cluster` | Cluster state | `status`, `resources`, `next-id`, `log`, `tasks` |
| `node` | Node administration and remote access | `list`, `status`, `ssh`, `rsync`, `shell`, `exec`, `console`, `services`, `task`, `permissions` |
| `qemu` | QEMU virtual machines | `list`, `status`, `create`, `start`, `stop`, `shutdown`, `reboot`, `reset`, `suspend`, `resume`, `delete`, `config`, `snapshot`, `security`, `permissions` |
| `lxc` | LXC containers | `list`, `status`, `create`, `template`, `start`, `stop`, `shutdown`, `reboot`, `suspend`, `resume`, `delete`, `config`, `snapshot`, `security`, `permissions` |
| `storage` | Cluster storage configuration | `list`, `get`, `content`, `create`, `set`, `delete`, `upload`, `permissions` |
| `sdn` | Software-defined networking | `zone`, `vnet` (each `list\|show\|create\|delete\|permissions`), `subnet` (`list\|show\|create\|delete`), `apply` |
| `pool` | Resource pools | `list`, `get`, `show`, `create`, `set`, `delete`, `permissions` |
| `task` | Task inspection and control | `list`, `log`, `wait`, `stop` |

`pmx pbs` (Proxmox Backup Server, contexts with `product: pbs`) is documented
separately: see [Proxmox Backup Server](#proxmox-backup-server-pmx-pbs) below.
`pmx pdm` (Proxmox Datacenter Manager, contexts with `product: pdm`) is
documented separately: see [Proxmox Datacenter
Manager](#proxmox-datacenter-manager-pmx-pdm) below.

### Examples

Shown as run via the `pve` binary/symlink; drop the leading `pve` and prefix
`pmx pve` instead if you're invoking the plain `pmx` binary (e.g.
`pmx pve --node pve1 qemu start 100`).

```bash
# VM lifecycle (blocks until the task finishes).
pve --node pve1 qemu start 100
pve --node pve1 qemu shutdown 100 --timeout 60
pve --node pve1 qemu start 100 --async         # return the UPID immediately

# Snapshots.
pve --node pve1 qemu snapshot create 100 pre-upgrade --vmstate
pve --node pve1 qemu snapshot rollback 100 pre-upgrade --yes

# Node access.
pve node ssh pve1 -- uptime
pve node rsync ./bundle/ pve1:/var/tmp/bundle/ --identity ~/.ssh/id_ed25519
pve node shell pve1

# Top-level ssh/rsync (same node resolver as above, no "node" prefix; shared:
# use the pmx binary, not pve/pbs, since these commands never take a "pve"/"pbs" prefix).
pmx ssh pve1
pmx ssh -c prod pve1 uptime
pmx ssh pve1 -L 8080:localhost:80 -N
pmx ssh pve1 -- ls -la
pmx rsync -c prod -avz --delete ./site/ pve1:/var/www/

# Access control.
pve access user list
pve access user token create root@pam ci --privsep 1

# Tasks.
pve --node pve1 task list
pve --node pve1 task wait UPID:pve1:...
```

### Escape hatches and small additions

`qemu create`, `qemu config set`, `lxc create`, and `lxc config set` all
accept a repeatable `--set KEY=VALUE` flag, an escape hatch that sends an
arbitrary config option straight to the API, verbatim, for options with no
dedicated flag yet; a `--set` key that collides with a dedicated flag passed
in the same invocation is rejected rather than silently overwritten.

`pmx pve qemu firewall alias get <vmid> <name>` and `pmx pve qemu firewall
ipset get-member <vmid> <name> <cidr>` (with `pmx pve lxc` equivalents) read a
single firewall alias or IP set member by name, alongside the existing `list`
verbs. `pmx pve qemu migrate capabilities` reports the node's QEMU
live-migration feature support: the same data as `pmx pve node capabilities
qemu migration`.

### Cloud-init snippets over SSH

The PVE upload API cannot upload snippets: the endpoint's content enum is
`iso|vztmpl|import`, so custom cloud-init files referenced by `--cicustom`
normally have to be copied onto snippet storage by hand. This is a
long-standing upstream gap
([Proxmox Bugzilla #2208](https://bugzilla.proxmox.com/show_bug.cgi?id=2208)).

As a workaround, `pmx pve storage upload --content snippets` streams the file
over SSH into the storage's `snippets/` directory instead of calling the
upload API. It requires:

- a path-backed storage (`dir`, `nfs`, `cifs`, ...) with the `snippets`
  content type enabled (`pmx pve storage set local --content iso,vztmpl,snippets`)

- SSH access to the node (root by default; `-l`/`-i`/`-p` and the context's
  `ssh:` block apply, same as `pmx ssh`)

```bash
# Push a custom cloud-init user-data snippet, then wire it to a VM.
pmx pve --node pve1 storage upload local --file ./user-data.yaml --content snippets
pmx pve --node pve1 qemu config set 100 --cicustom "user=local:snippets/user-data.yaml"
pmx pve --node pve1 qemu cloudinit update 100
```

`--checksum` is not supported in this mode, and no PVE task is created; the
transfer is a plain SSH stream. Once the upstream API grows a snippets content
type, the SSH path can be retired in favor of the normal upload endpoint.

### Auditing BOSH persistent disks

`pmx cpi disk-audit` classifies every persistent disk the BOSH Proxmox
VE CPI manages as attached, parked, or free-floating. It counts a volume as
the CPI's when the VMID in its name falls in the disk band, when a guest's
drive line carries its `bpd-` serial, when a sentinel in a guest's
description names it, or when it sits on a parker VM's bus slot. The audit
only issues GET requests, so it is safe to run against a production cluster.
The `cpi` group runs under the `pmx` persona against a PVE context.

A free-floating disk is a potential orphan, and the audit exits 9 when it
finds one. The report marks a disk that a guest still names on an `unusedN`
entry as DO NOT DELETE. It also notes a disk found only by a sentinel note,
because that note can be stale, and tells the operator to verify the disk with
`bosh disks --orphaned` before deleting it. Warnings on stderr cover empty parkers,
parkers holding `unusedN` references, workload VMs in a parker pool, a
`bpd-` serial cloned onto a second volume, and volumes that more than one
guest names. The bands and the detached-disk strategy default to the CPI's
own defaults, so pass the flags when the CPI's job properties change them.

Two more warnings are text only, so the `-o json` and `-o yaml` documents and the exit code do not change. The first lists VMs that carry the `bosh-parker` tag but have a VMID outside `--parker-band`, which the audit does not count as parkers, and it suggests widening the band when they are real parkers. The second names each CPI lock pool (`bosh-lock-vm-<vmid>`) whose expiry has passed, with its owner and a `pmx pve pool delete` command that removes it. Before we run that command, we make sure no CPI operation is still running for that VMID. A lock pool whose expiry cannot be read gets its own warning and is never treated as expired.

```bash
# Audit every node and keep the JSON; exit 9 means free-floating disks.
pmx cpi disk-audit -o json > audit.json || [ $? -eq 9 ]

# Match a CPI configured with custom bands, and scan one node's storages.
pmx --node pve1 cpi disk-audit \
  --disk-band 10000-19999 --parker-band 95000-95999
```

## Proxmox Backup Server (`pmx pbs`)

`pmx pbs` manages a Proxmox Backup Server through its own API. It requires the
active context (or `--context`) to have `product: pbs`; PVE commands reject PBS
contexts and vice versa, so a mixed fleet is a matter of switching contexts.
Everything else works exactly like the PVE side: the same output formats,
`--async` and `--wait-timeout` on task-producing verbs, JSONL logging, and exit
codes.

For a worked backup maintenance workflow, see [Inspecting And Maintaining
Proxmox Backup Server Backups With pmx](https://fivetwenty.io/insights/managing-pbs-backups-with-pmx/),
which covers inventory, verification, retention, garbage collection, and sync.

| Group | Purpose | Sub-commands |
|-------|---------|--------------|
| `datastore` | Datastore configuration and usage | `ls`, `show`, `create`, `update`, `delete`, `status`, `usage`, `rrd`, `s3-refresh` |
| `snapshot` | Backup snapshots in a datastore | `ls`, `show`, `files`, `delete`, `protect`, `unprotect`, `notes` |
| `group` | Backup groups | `ls`, `delete`, `notes` |
| `prune` | Prune jobs and one-shot prune runs | `run`, `simulate`, `job` (CRUD + `run`) |
| `gc` | Garbage collection | `run`, `status`, `ls` |
| `verify` | Verification jobs and one-shot runs | `run`, `job` (CRUD + `run`) |
| `sync` | Sync jobs and one-shot pull/push | `ls`, `job` (CRUD + `run`), `pull`, `push` |
| `remote` | Remote PBS instances for sync | `ls`, `show`, `add`, `update`, `delete`, `scan` |
| `s3` | S3 endpoint configurations for S3-backed datastores | `ls`, `show`, `add`, `update`, `delete`, `buckets`, `check`, `reset-counters` |
| `traffic` | Traffic-control rules | `ls`, `show`, `add`, `update`, `delete`, `current` |
| `node` | Node administration | `ls`, `status`, `reboot`, `shutdown`, `rrd`, `report`, `syslog`, `journal`, `dns`, `time`, `config`, `subscription`, `identity`, `tasks`, `services`, `apt`, `disks`, `network`, `certificates` |
| `user` | Users and API tokens | `ls`, `show`, `add`, `update`, `delete`, `unlock-tfa`, `passwd`, `token` |
| `acl` | Access control list | `ls`, `update` |
| `role` | Roles (fixed set) | `ls` |
| `permission` | Effective permissions | `ls` |
| `realm` | Authentication realms | `ls`, `sync`, `ad`, `ldap`, `openid`, `pam`, `pbs` |
| `metrics` | Metric servers and metric data | `influxdb-http`, `influxdb-udp`, `data` |
| `notification` | Notification endpoints, matchers, targets | `endpoint`, `matcher`, `target` |
| `acme` | ACME accounts and plugins | `account`, `plugin`, `challenge-schema`, `directories`, `tos` |
| `tape` | Tape backup | `drive`, `changer`, `media`, `pool`, `key`, `job`, `backup`, `restore` |
| `encryption-key` | Datastore encryption keys | `ls`, `add`, `delete`, `toggle-archive` |
| `status` | Server-wide status | `datastore-usage` |

The PBS version, a reachability check, and a raw API passthrough are shared
root commands (present under every persona, see [Personas](#personas)),
not part of this subtree: `pmx version` (or `pbs version`), `pmx version
ping` (or `pbs version ping`), and `pmx api get\|post\|put\|delete` (or
`pbs api ...`), each against a `product: pbs` context.

```bash
# Datastores and their contents.
pmx -c backup pbs datastore ls
pmx -c backup pbs snapshot ls --store tank
pmx -c backup pbs snapshot delete --store tank vm/100/2026-07-01T02:00:00Z

# Jobs: one-shot runs and configured schedules.
pmx -c backup pbs gc run --store tank
pmx -c backup pbs prune simulate vm/100 --store tank --keep-last 3
pmx -c backup pbs prune run --store tank --keep-last 3 --dry-run
pmx -c backup pbs prune run --store tank --keep-last 3 --yes   # prunes for real; --yes is required off a terminal
pmx -c backup pbs sync pull --store tank --remote offsite --remote-store tank
pmx -c backup pbs verify job add nightly --store tank --schedule daily

# Tape.
pmx -c backup pbs tape drive ls
pmx -c backup pbs tape backup --store tank --pool weekly --drive lto9

# Anything without a dedicated verb (shared "api" command, not nested under "pbs").
pmx -c backup api get /admin/datastore/tank/status
```

## Proxmox Datacenter Manager (`pmx pdm`)

`pmx pdm` manages a Proxmox Datacenter Manager (PDM) instance through its own
API. It requires the active context (or `--context`) to have `product: pdm`;
PVE and PBS commands reject PDM contexts and vice versa, so a mixed fleet is a
matter of switching contexts. Everything else works exactly like the PVE and
PBS sides: the same output formats, `--async` and `--wait-timeout` on
task-producing verbs, JSONL logging, and exit codes.

See [Working With Proxmox Datacenter Manager Through pmx](https://fivetwenty.io/insights/working-with-pdm-through-pmx/)
for remote registration, fleet inspection, and proxied operations. For a BOSH
use case, [Watching A BOSH Estate Through PDM](https://fivetwenty.io/insights/watching-a-bosh-estate-through-pdm/)
shows how to inspect the clusters and guests a Director manages.

A Proxmox Datacenter Manager instance itself manages a fleet of PVE and PBS
remotes. The `pdm pve` and `pdm pbs` groups proxy operations against those
managed remotes; they are distinct from, and nested under, the top-level
`pmx pve`/`pmx pbs` command trees, which talk directly to a PVE/PBS context
instead of through a PDM instance.

| Group | Purpose | Sub-commands |
|-------|---------|--------------|
| `remote` | Manage remotes registered with this Proxmox Datacenter Manager | `ls`, `show`, `add`, `update`, `delete`, `version`, `probe-certificate`, `rrddata`, `task`, `updates`, `metric-collection`, `status`, `package-versions` |
| `resource` | List and inspect aggregated resources across managed remotes | `ls`, `location-info`, `status`, `subscription`, `top-entities` |
| `sdn` | Inspect and manage aggregated SDN configuration | `controller`, `vnet`, `zone` |
| `ceph` | Inspect and manage Ceph clusters registered with managed remotes | `ls`, `status`, `summary`, `flags`, `flags-update`, `fs`, `mds`, `mgr`, `mon`, `osd` (`in`, `out`), `osd-tree`, `pools` |
| `subscription` | Manage the subscription key pool and remote subscription status | `key` (`ls`, `show`, `add`, `delete`, `assign`, `unassign`), `node-status`, `check`, `adopt-key`, `adopt-all`, `auto-assign`, `bulk-assign`, `apply-pending`, `clear-pending`, `queue-clear`, `revert-pending-clear` |
| `user` | Manage Proxmox Datacenter Manager users | `ls`, `show`, `add`, `update`, `delete`, `passwd` |
| `token` | Manage a user's API tokens | `ls`, `show`, `add`, `update`, `delete` |
| `acl` | Manage the Proxmox Datacenter Manager access control list | `ls`, `update` |
| `role` | List Proxmox Datacenter Manager roles | `ls` |
| `permission` | Show effective permissions | `ls`, `projection` |
| `tfa` | Manage user two-factor authentication entries | `ls`, `show`, `update`, `delete` |
| `realm` | Manage authentication realms | `ls`, `sync`, `ad`, `ldap`, `openid`, `pam`, `pdm` |
| `config` | Manage this instance's own host configuration | `acme`, `certificate`, `folder`, `notes`, `view`, `webauthn` |
| `node` | Administer this instance's own node(s) | `ls`, `status`, `reboot`, `shutdown`, `config`, `dns`, `time`, `journal`, `syslog`, `report`, `rrddata`, `network`, `apt`, `certificate`, `task`, `access-log`, `subscription` |
| `auto-install` | Manage automated installations, prepared answers, and tokens | `installation`, `prepared`, `token` |
| `pbs` | Proxy operations against managed PBS remotes | `remote`, `scan`, `probe-tls`, `realms`, `status`, `resources`, `rrddata`, `datastore`, `node`, `task`, `reboot`, `shutdown` |
| `pve` | Proxy operations against managed PVE remotes | `remote`, `scan`, `probe-tls`, `realms`, `options`, `updates`, `cluster`, `firewall`, `node`, `storage`, `task`, `qemu`, `lxc`, `bulk` |

The PDM version, a reachability check, and a raw API passthrough are shared
root commands (present under every persona, see [Personas](#personas)), not
part of this subtree: `pmx version` (or `pdm version`) and `pmx api
get\|post\|put\|delete` (or `pdm api ...`), each against a `product: pdm`
context.

```bash
# Managed remotes and aggregated resources.
pmx -c dcmgr pdm remote ls
pmx -c dcmgr pdm resource ls --resource-type qemu
pmx -c dcmgr pdm resource top-entities --timeframe hour

# Subscription pool management.
pmx -c dcmgr pdm subscription key ls
pmx -c dcmgr pdm subscription auto-assign

# Proxied PVE remote operations (through the PDM instance, not a direct PVE context).
pmx -c dcmgr pdm pve remote ls
pmx -c dcmgr pdm pve qemu ls pve-remote-1
pmx -c dcmgr pdm pve node status pve-remote-1 node1

# Proxied PBS remote operations.
pmx -c dcmgr pdm pbs datastore ls pbs-remote-1

# This instance's own node/config administration.
pmx -c dcmgr pdm node ls
pmx -c dcmgr pdm config acme account ls

# Anything without a dedicated verb (shared "api" command, not nested under "pdm").
pmx -c dcmgr api get /remotes
```

## VM security (`pmx pve qemu security`)

`pmx pve qemu security` inspects and hardens the layered security posture of a
QEMU VM: the protection flag, Secure Boot / EFI and TPM state, confidential
computing (AMD SEV / Intel TDX), security-relevant CPU flags, the guest
agent configuration, and per-NIC firewall coverage. Every command uses only
the PVE config and firewall APIs, not ssh.

```bash
pmx pve qemu security show 100              # full posture: protection, boot chain, TPM, confidential, agent, NIC firewall
pmx pve qemu security list                  # cluster-wide audit table (risky VMs flagged '!' first)
pmx pve qemu security agent show 100        # agent= sub-options at their effective value
pmx pve qemu security secureboot show 100   # bios/efidisk0 and the derived Secure Boot posture
pmx pve qemu security tpm show 100          # tpmstate0 presence, volume, and version
pmx pve qemu security confidential show 100 # amd-sev / intel-tdx configuration, if any
pmx pve qemu security cpu-flags show 100    # the 13-flag PVE security-relevant catalog, per-VM state
pmx pve qemu security cpu-flags describe    # the same catalog offline, with mitigation notes
pmx pve qemu security nic show 100          # per-NIC model, bridge, VLAN, firewall, link-down
```

Every mutating `security` sub-command, except `protection enable`/`disable`
(which apply immediately, with no digest race to close), reads the VM's
current configuration first and sends that digest back with its update; an
explicit `--digest` overrides this. Those same sub-commands also accept
`--restart`, which reboots a running VM after a successful change; without
it, the change is pending until the VM's next stop/start or reboot.

### Hardening examples

```bash
# Guest agent: enable communication, keep freeze-fs (snapshot consistency) on.
pmx pve qemu security agent set 100 --enabled --type virtio --restart

# Secure Boot: allocate a pre-enrolled EFI vars disk (OVMF + Secure Boot keys).
pmx pve qemu security secureboot enable 100 --storage local-lvm --restart

# TPM: add a 2.0 state device (Windows 11 requires it); remove destroys sealed keys.
pmx pve qemu security tpm add 100 --storage local-lvm
pmx pve qemu security tpm remove 100 --force

# Confidential computing: AMD SEV-SNP without hypervisor debug access.
pmx pve qemu security confidential set 100 --sev snp --sev-no-debug
pmx pve qemu security confidential clear 100

# CPU flags: enable the Spectre/MDS mitigations; disabling one needs --force.
pmx pve qemu security cpu-flags set 100 --enable spec-ctrl,ssbd,md-clear
pmx pve qemu security cpu-flags set 100 --disable spec-ctrl --force

# Per-NIC firewall: turn coverage on for every configured NIC.
pmx pve qemu security nic firewall 100 --on --all

# Protection flag: block destroy/disk removal, then allow it again.
pmx pve qemu security protection enable 100
pmx pve qemu security protection disable 100
```

There is deliberately no `secureboot disable`: the real Secure Boot on/off
switch lives in the EFI variables themselves, flipped from the guest's own
firmware setup menu. `secureboot enable` refuses to touch an existing
`efidisk0` unless you pass `--recreate`, since replacing it discards every
enrolled key and boot entry; pass `--recreate` (optionally with a different
`--storage`) to allocate a fresh vars disk, moving the old one to
`unused[n]`.

## Container security (`pmx pve lxc security`)

`pmx pve lxc security` inspects and hardens the layered security posture of an LXC
container: its privilege level, its `features=` flags, and the low-level Linux
capability whitelist. Containers created through `pmx pve lxc create` are
**unprivileged by default**: the container's `root` is mapped to an unprivileged
host UID, which is the safe baseline. The `security` commands help you keep that
baseline and grant only the capabilities a workload actually needs.

All the read verbs use only the API and need no SSH:

```bash
pmx pve lxc security show 105          # full posture: privilege, features, caps, raw lxc.* keys
pmx pve lxc security list              # cluster-wide audit table (privileged CTs flagged '!' first)
pmx pve lxc security caps show 105     # the configured lxc.cap.keep / lxc.cap.drop lists
pmx pve lxc security caps describe     # offline catalog of every capability and the presets
pmx pve lxc security features show 105 # nesting, keyctl, fuse, mknod, force_rw_sys, mount
```

### Tuning features

`pmx pve lxc security features set` edits the container's `features=` option with
structured per-feature flags. It is a read-merge-write over the config API, so
only the flags you pass change and the rest are left untouched:

```bash
pmx pve lxc security features set 105 --nesting --keyctl
pmx pve lxc security features set 105 --mount 'nfs;cifs'
pmx pve lxc security features set 105 --reset            # clear features= entirely
```

`keyctl` (unprivileged only) is needed by some Docker workloads but breaks
systemd-networkd, `mknod` is experimental, and mounting loop or NFS filesystems
widens the attack surface. Feature changes apply on the next container start.

> `pmx pve lxc security features` is **not** `pmx pve lxc feature`. The latter is an
> unrelated, read-only probe of whether a container supports a snapshot, clone,
> or copy operation.

### Capability whitelist workflow

PVE grants a broad default capability set. To lock a container down to only what
it needs, replace that set with an explicit keep-list and iterate:

```bash
# 1. Confirm the container is unprivileged. A keep-list on a privileged CT is far
#    weaker, because its mapped root already has host-level reach.
pmx pve lxc security show 105

# 2. Start from a preset (or an explicit --keep list). A keep-list writes
#    lxc.cap.keep and drops every capability not named.
pmx pve lxc security caps set 105 --preset minimal --restart
#    or: pmx pve lxc security caps set 105 --keep chown,setuid,setgid,kill --restart

# 3. Verify what the running container actually holds (decodes /proc/1/status).
pmx pve lxc security caps show 105 --effective

# 4. If the workload is missing a capability, grant one, restart, and retest.
#    Add narrowly rather than widening back toward the defaults.
pmx pve lxc security caps add 105 net_bind_service --restart
pmx pve lxc security caps show 105 --effective

# Revoke a single capability, or restore PVE's defaults entirely.
pmx pve lxc security caps remove 105 net_raw --restart
pmx pve lxc security caps reset 105 --restart
```

Without `--restart`, each mutation prints the manual restart command instead; the
changes only take effect on the next container start.

## Object permissions

Every object tree with its own ACL path (`qemu`, `lxc`, `storage`, `pool`,
`node`, `sdn zone`, and `sdn vnet`) carries a `permissions` sub-command
that derives that path automatically, so day-to-day ACL work never
requires typing PVE's path grammar (`/vms/100`, `/pool/lab`,
`/sdn/zones/dmz/vnet0`, and so on) by hand.

```bash
# Grant a role on a VM, addressed by vmid or name.
pmx pve qemu permissions grant 100 --roles PVEVMAdmin --users alice@pve

# List ACL entries on a storage, including entries inherited from its
# ancestor paths (/, /storage).
pmx pve storage permissions list local-lvm --inherited
```

Every tree exposes the same four verbs: `list` (`--inherited` also
includes entries from ancestor paths), `effective` (`--userid` checks
another user or token, which needs `Sys.Audit` on `/access`), and `grant`/
`revoke` (both need `Permissions.Modify` on the derived path, take
`--roles` plus at least one of `--users`, `--groups`, or `--tokens`
comma-separated, and accept `--no-propagate` to withhold the default
propagation to sub-paths). `pmx pve pool permissions` derives PVE's singular
`/pool/{poolid}` ACL path automatically, even though the `pool` object
tree and its own sub-commands are plural, a mismatch the command handles
so the operator never has to remember it.

These commands are thin, path-deriving wrappers: for any ACL path outside
a single object, `pmx pve access acl` and `pmx pve access permissions`
remain the general-purpose commands, and both still accept an arbitrary
`--path`.

The keep-mode presets are:

| Preset | Capabilities | For |
|--------|--------------|-----|
| `minimal` | `chown`, `dac_override`, `fowner`, `setuid`, `setgid`, `kill` | a bare init or single-service container |
| `systemd` | `minimal` plus `setpcap` | a systemd-based distribution |
| `network` | `systemd` plus `net_bind_service`, `net_raw` | privileged ports or raw sockets |

Granting a dangerous capability (`sys_admin`, `sys_module`, `sys_rawio`,
`sys_boot`, or `sys_time`) breaks the container isolation boundary and can
compromise the host, so `caps set` and `caps add` refuse these unless you pass
`--force`, which proceeds but still prints a warning.

PVE exposes no API for `lxc.cap.keep` / `lxc.cap.drop`, so the capability
**mutations** (`caps set`, `add`, `remove`, and `reset`) and the `caps show
--effective` probe reach the node over SSH and require a **root SSH login**
(`/etc/pve` is only writable by root). They honor the context's `ssh.*` defaults
and the standard `-l`/`-i`/`-p`/`-A`/`--no-strict` flags. Each edit is serialized
against `pct`'s own config lock, guarded by an optimistic checksum, and validated
with `pct config`, rolling back automatically if the result would not parse. The
read verbs above need only the API.

## Lab environments (`pmx lab`)

`pmx lab` manages per-member nested lab environments running inside a
Proxmox VE cluster. Each lab is a self-contained slice of the cluster: its
own SDN vnet and subnet (carved out of a shared SDN zone), a VM, storage
derived from that VM's disks, a resource pool, a pve-realm user's access
grant on that pool, and a ZFS `refquota` on the lab's dataset. `pmx lab`
is only available when the binary runs as `pmx`
(or an unrecognized `argv[0]`); it is not hoisted onto the `pve`, `pbs`,
or `pdm` persona roots the way `pve`'s own groups are (see
[Personas](#personas)).

### Spinning up labs

To build a lab with `pmx lab`, start with [Building Repeatable, Isolated
Proxmox VE Labs With pmx](https://fivetwenty.io/insights/spinning-up-pve-labs-with-pmx/).
It walks through prerequisites, configuration, previewing the creation plan,
network activation, access grants, and teardown.

The [Proxmox Labs articles](https://fivetwenty.io/insights/proxmox/labs/)
collect the guides for different lab scenarios. Choose the setup you want to
practice:

| Scenario | Guide |
|----------|-------|
| Test recovery after a node fails | [Three-node HA lab](https://fivetwenty.io/insights/three-node-pve-ha-cluster-with-pmx/) |
| Add Ceph RBD and CephFS storage | [Ceph-backed three-node lab](https://fivetwenty.io/insights/ceph-backed-pve-lab-with-pmx/) |
| Add and verify shared NFS storage | [NFS shared-storage lab](https://fivetwenty.io/insights/nfs-shared-storage-pve-lab-with-pmx/) |
| Work across two independent clusters | [Two clusters on one lab host](https://fivetwenty.io/insights/two-cluster-pve-lab-with-pmx/) |

### Lab configuration

Labs are config-driven, resolved from three keys in `~/.config/pmx/config.yml`:
an inline `labs:` map, an `include:` list of glob patterns, and a `labs_dir:`
directory of one-lab-per-file YAML (sugar for one more `include:` glob).
Every mutating verb accepts flags that override individual resolved fields
for that single invocation, without touching the underlying config.

The zone each lab's vnet lives in is part of that config, not fixed
architecture. `network.zone_name` names the zone and defaults to `labs`;
`network.zone_type` selects the PVE zone plugin and defaults to `simple`,
with `vxlan` the other type the lab verbs model; `network.zone_peers` is
the VXLAN underlay peer list, meaningful only for a `vxlan` zone and
ignored for a `simple` one. It is required only when pmx will create the
zone (PVE 9.2 refuses a VXLAN zone without peers or a fabric, and the lab
config has no fabric key), so a lab that points at an existing zone needs
none. A zone of any other type must already exist in PVE. `pmx lab create` and `pmx lab net apply` reconcile that zone
idempotently: creating it when absent, otherwise updating only the fields
that have drifted (MTU, peers on a `vxlan` zone, node membership). A
`simple` zone has no vnet-level tag concept and PVE rejects one, so
`network.vxlan_tag` is omitted from the vnet call for that zone type and
applies only to a tag-capable zone such as `vxlan`.

Labs are dual-stack by default. Alongside the IPv4 plan, each lab gets an
IPv6 block: `network.cidr6` when set (`/48` or wider), else a stable
RFC 4193 ULA `/48` derived from `network.cidr`, so two labs with different
IPv4 CIDRs can never collide even with zero IPv6 config. Per-role `/64`s
are carved from that block at fixed subnet IDs, and host offsets mirror
the IPv4 plan (gateway `::1`, node *i* at `::a`+*i*, QDevice `::f`).
`pmx lab create` and `pmx lab net apply` ensure the vnets' IPv6 subnets,
`pmx lab hostnet apply` puts each nested node's management IPv6 on
`vmbr0`, `pmx lab qdevice add` addresses the QDevice VM, and
`pmx lab sdn vlan apply` carves a `/64` per inner client VLAN.

The verbs that bring a node into a lab carry the same addressing rather
than leaving it for a follow-up run: `pmx lab scale` and `pmx lab cluster
join` reconcile each member node's nested host networking (bonds,
bridges, and that node's management IPv6) against the lab's own
nested-cluster context, and `pmx lab scale` also ensures the QDevice's
IPv6 when the topology already had one. That phase never fails a
transition: anything it cannot reach is reported as a deferred row naming
`pmx lab hostnet apply`, which remains the sole owner of the ssh
NIC-naming pass (it can leave a node reboot-pending), and until that pass
has run on a node, the transition gives it IPv6 but no bonds, rather than
staging a bond against interfaces that do not exist yet. `pmx lab status`
shows each target's IPv6 beside its IPv4, live from the guest agent when
the VM is running.

The lab's IPv4 subnet gets SNAT by default when the zone is `simple`, so
the lab has IPv4 egress from the start, and `pmx lab net apply` turns it
on for an existing subnet that lacks it. Set `network.snat: false` to opt
out. pmx only ever sets the flag and never clears it, and an explicit
`network.snat: true` on any other zone type fails validation.

Set `network.ipv6: false` to keep a lab IPv4-only; turning it off later
stops further IPv6 provisioning but never deletes what already exists.
Set `network.snat6: true` for egress: `pmx lab create`/`pmx lab net
apply` then mark every IPv6 subnet for masquerade, which PVE only renders
on a `simple` zone (validation refuses it elsewhere). Rendering also needs
the PVE host itself to have an IPv6 route: PVE picks the egress interface
by routing to `2001:4860:4860::8888`, and on a host with no IPv6 route it
logs `interface for SNAT could not be resolved` and writes no ip6tables
rule at all, so `net apply` warns when the node declares no IPv6 gateway.
Cluster formation, NFS, and pmx's own ssh transport stay on IPv4 either
way.

```yaml
labs_dir: labs.d/
default_user_password: changeme-example   # bootstrap password for new grantees; setting it requires config.yml to be mode 0600

labs:
  wayne:
    network:
      vnet_id: wayne
      zone_name: labs        # default; the shared outer zone this vnet joins
      zone_type: simple      # default; "vxlan" also supported (adds zone_peers)
      vxlan_tag: 5001        # vnet tag, used by tag-capable zones, ignored on "simple"
      cidr: 10.108.0.0/16
      mgmt:
        gateway: 10.108.0.1
    compute:
      vcpu: 16
      memory:
        min_gb: 32
        max_gb: 96
    storage:
      data_disk_gb: 400
      refquota_gb: 480
    access:
      pool: lab-wayne
      role: PVEVMUser
```

`drgao`'s lab would instead live as its own file under `labs_dir` (e.g.
`labs.d/drgao.yaml`), written with:

```bash
pmx lab config init                                          # scaffold labs_dir/ with a commented example.yaml
pmx lab config add drgao --vxlan-tag 5002 --cidr 10.109.0.0/16
pmx lab config show drgao                                    # resolved lab + provenance (which file it came from)
```

`pmx lab config add` never rewrites `config.yml`; it only ever writes a new
file under `labs_dir`, so hand-written comments in `config.yml` are never
lost to a struct-marshal round trip. See `man 5 pmx-config` for the full
lab schema.

A misconfigured lab usually breaks only itself. `pmx lab list` shows every healthy lab, then prints each broken lab's error on stderr with the file it came from and every issue on its own line, and it still exits 0. A verb that targets a broken lab prints that lab's error and exits non-zero, while verbs on other labs keep working. That holds for an inline lab in `config.yml` too, where a value that does not fit the lab schema becomes that lab's error, with its line and column, and the rest of the file still loads.

There are a few exceptions. Two definitions of the same lab name put every definition in error, not just one of them. Two labs that share a vnet ID are both in error too, but when that is a lab's only problem, the verbs that leave the network alone still work on it. `pmx lab list`, `pmx lab status`, `pmx lab config show`, `pmx lab start`, `pmx lab stop`, and `pmx lab destroy` act as usual and then print a warning on stderr that names both labs, the shared ID, and the fix, which is to change `network.vnet_id` on one of them, or to set an explicit one when the lab uses the ID derived from its name. Every verb that creates or changes the lab's network, such as `pmx lab create`, `pmx lab net apply`, `pmx lab scale`, and `pmx lab nfs attach`, refuses until the IDs differ. So does every verb that reaches the lab's guests, including `pmx lab nfs status`, `pmx lab cluster status`, and `pmx lab ceph status`, because those addresses may belong to the other lab's guests. And while any lab entry cannot be parsed at all, pmx cannot see which vnets and NFS exports that lab uses, so some verbs on healthy labs refuse rather than risk changing what it owns. `pmx lab create`, `pmx lab net apply`, and `pmx lab scale` refuse to touch a live vnet that does not match the lab's own zone, tag, alias, and subnet. The NFS verbs never remove an entry from an export's rw ACL, `pmx lab nfs attach` refuses to rewrite an ACL it cannot read, and an export owner's `pmx lab nfs detach` warns you not to destroy the export until each entry is fixed. See `man 5 pmx-config` for the details.

A lab can also be a multi-node nested PVE cluster: `topology.nodes` (1-5),
`topology.qdevice` (`auto`/`never`), and per-node `topology.node_overrides`
size individual nodes differently from the rest.
`pmx lab config add --nodes N --qdevice auto|never` scaffolds the topology
block; `--osd-disks N --osd-disk-gb G` (also accepted by `pmx lab create`)
attaches N extra raw disks per node for nested Ceph OSDs, which requires
`storage.controller: virtio-scsi-single`. Once a multi-node lab's nested
cluster is formed (`pmx lab cluster init`/`join`), `pmx lab ceph
install|init|mon|mgr|osd|pool|status <lab>` orchestrates Ceph across it:
`install` bootstraps packages over guest SSH, since PVE has no REST
endpoint for that step, and the rest talk to the nested cluster's own API.

When a nested cluster loses quorum and only one node survives, `pmx lab
cluster expected <lab> <votes>` runs `pvecm expected` on that node over
guest SSH so `/etc/pve` accepts writes again. It only lowers the count,
corosync resets it once quorum returns, and without `--node` it uses the
first node that answers. `--dry-run` shows the node and the command
without changing anything.

### Command walkthrough

```bash
# Create the lab: SDN zone/vnet/subnet, storage, resource pool, and VM, in
# that order, skipping anything already in place. This stages the SDN
# changes but does not commit them; pending zone/vnet/subnet changes are
# only committed by `pmx lab net apply` (or `pmx pve sdn apply`).
pmx lab create wayne --node sm-0
pmx lab net apply wayne             # always previews the pending SDN changeset first, then commits it

# A multi-node lab with two extra 100 GB raw disks per node for nested
# Ceph OSDs (requires storage.controller: virtio-scsi-single). Persist the
# topology and OSD shape to the lab's config first: `pmx lab ceph` verbs
# read it from there, not from create-time flags.
pmx lab config add ceph --vxlan-tag 5015 --cidr 10.252.0.0/16 \
  --nodes 3 --qdevice never --osd-disks 2 --osd-disk-gb 100
pmx lab create ceph --node sm-0
# --nodes/--osd-disks/--osd-disk-gb also work directly on `pmx lab create`,
# but only override that one run; they are not written back to config.

# Inspect it.
pmx lab status wayne
pmx lab list

# Grant wayne@pve access to their own lab's pool (creates the pool, the
# user, and the role along the way if any of them is missing).
pmx lab access grant wayne wayne@pve

# There is no Proxmox VE API for ZFS dataset properties, so quota set runs
# `zfs set refquota=...` on the lab host over ssh instead.
pmx lab quota set wayne --refquota-gb 600

# Tear it down. --purge additionally removes the resource pool and storage
# definition; --purge-dataset further destroys the lab's ZFS dataset
# (<pool>/labs/<lab>), one of the things --purge alone leaves behind. The
# SDN vnet and subnet definitions survive every combination of these flags
# too: `pmx lab destroy` never touches them; SDN teardown stays with the
# host scripts. When another lab shares the vnet ID, or a lab entry cannot
# be parsed, destroy notes on stderr that the vnet must stay in place.
# Without either flag, only the VM is stopped and deleted.
pmx lab destroy wayne --yes
pmx lab destroy ceph --yes --purge --purge-dataset
```

Every mutating verb (`create`, `destroy`, `net apply`, `access grant`,
`quota set`, `start`, `stop`) supports `--dry-run` to preview its effect
without mutating anything, and every one of them refuses to act on a
lab whose resolved identifiers collide with a protected production
resource. `pmx lab list`/`status`/`start`/`stop` join each configured lab
against its live VM by resource-pool membership, since labs carry no
stored VMID in config.

`pmx lab create` and `pmx lab config add` also validate the lab's address
plan up front: `network.mgmt.subnet`, `network.mgmt.host_ip`,
`network.mgmt.gateway`, and `network.bosh_bloc` must all fall inside
`network.cidr`. Note that `network.mgmt.subnet` is an address-plan
reservation, not the lab host's interface prefix: the host's interface
must be addressed with the lab CIDR's own prefix length (`host_ip/16` for a
`/16` lab, even when the management subnet is a `/24`), because a narrower
interface prefix makes the host route replies to on-link guests via the
gateway, which drops them as out-of-state. `pmx lab status` decodes each
guest interface's prefix from the guest agent and adds a `NETWORK_WARNING`
row when an in-CIDR interface is narrower than the lab CIDR.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | Generic error |
| 2 | Bad arguments |
| 3 | Infrastructure / connection error |
| 4 | Authentication failure |
| 5 | Not found |
| 6 | Conflict (e.g. resource locked) |
| 7 | Two-factor authentication required |
| 8 | Task finished with warnings (only with `--warnings-as-errors`) |
| 9 | Audit findings (`pmx cpi disk-audit` found free-floating disks) |

Once `pmx ssh`/`pmx rsync` (or `pmx pve node ssh`/`pmx pve node rsync`) hands
off to the child process, `pmx` exits with that child's own exit code, verbatim,
instead of one of the codes above: `ssh` uses 255 for a connection/auth
failure, `rsync` uses 23/24 for a partial transfer, and so on. A child exit
code of 2 is indistinguishable from this table's `Bad arguments` (2), and a
child code of 8 or 9, such as one `ssh` or `rsync` passes through, is just as
indistinguishable from `Task finished with warnings` (8) or `Audit findings`
(9). The child's code always wins once it has actually run.

## Development

```bash
make check            # fmt + vet + lint + unit tests (full quality gate)
make ci               # every check CI runs, in CI order (run before pushing)
make hooks            # enable the versioned git hooks in .githooks/
make test             # unit tests
make test-race        # unit tests with the race detector
make coverage         # HTML + console coverage report
make build            # build ./dist/pmx
make release          # cross-compile all platforms + checksums
make help             # list all targets
```

Each Makefile category delegates to a script under `scripts/` (`build`, `test`,
`fmt`, `lint`, `release`, `package`, `e2e`).

### Before pushing

Run `make ci` before you push. It runs every check the CI workflow runs, in the same order and through the same Makefile targets, and it stops at the first failure, so a push that would fail CI fails on your machine first. It also runs `govulncheck` and `trivy` when they are installed and prints a one-line notice when they are not. Expect a couple of minutes with a warm Go cache, since the race-detector tests and the coverage-matrix check take the longest.

The local tools have to match the versions CI pins, or a green local run can disagree with CI. The Go toolchain comes from the `toolchain` line in `go.mod`, which CI reads too. `make lint-check` fails unless your golangci-lint matches the version pinned in `.github/workflows/ci.yml`, and its error message gives the `go install` command for the right one. `make trivy` makes the same check against CI's Trivy pin. Run `make trivy-install` once to put that exact version, checksum-verified, under `.tools/`, where `make trivy` picks it up ahead of any other trivy on your PATH.

Run `make hooks` once per clone to turn this into a habit. It points git at the versioned hooks in `.githooks/`. The pre-push hook runs `make ci` for you, and the commit-msg hook rejects any commit message that carries AI attribution, using the same pattern as the CI attribution job. In an emergency you can skip the pre-push hook with `git push --no-verify`, but CI will still run the same checks on the pull request.

`scripts/e2e` is a live, read-only happy-path sweep of every command tree
against a configured context (default: `lab`). It runs the trees in parallel and
reports pass/fail/skip per check; mutating or destructive operations are never
executed; they are listed as deferred. The `pbs` and `pdm` trees are opt-in:
`pbs` sweeps the `pmx pbs` group against a separate `product: pbs` context
named via `--pbs-context` (or `PBS_CONTEXT=`/`$PMX_E2E_PBS_CONTEXT`), and `pdm`
sweeps the `pmx pdm` group against a separate `product: pdm` context named via
`--pdm-context` (or `PDM_CONTEXT=`/`$PMX_E2E_PDM_CONTEXT`); each skips when its
opt-in is absent or its server is unreachable. Run it directly or via Make:

```bash
make test-e2e                   # all trees against the `lab` context
make test-e2e TREES=qemu        # a subset
make test-e2e CONTEXT=prod      # a different configured context
make test-e2e PBS_CONTEXT=pbs-lab  # opt into the pbs tree (needs a PBS server)
make test-e2e PDM_CONTEXT=pdm-lab  # opt into the pdm tree (needs a PDM server)
scripts/e2e --list              # list trees and the lab isolation contract
scripts/e2e qemu cluster -j 4   # named trees, four parallel workers
```

The sweep skips gracefully (exit 0) when the context is not configured; pass
`--strict` to fail instead. `make test-integration` runs the Go integration
tests (gated on the config file or `PMX_TEST_*`).

`scripts/stack` provisions the PBS and PDM servers those opt-in trees need,
as guests on the lab cluster itself: `scripts/stack init` writes a commented
`config/stack.toml`, `make stack-up` clones a Debian cloud-init template per
enabled product, installs the product from its Proxmox apt repository,
provisions an API token, and creates the matching `pbs-e2e`/`pdm-e2e`
contexts; `make test-e2e-stack` then runs the full sweep with those contexts
wired in, and `make stack-down` destroys the guests again. See
[`docs/e2e-stack.md`](docs/e2e-stack.md) for details.

`scripts/lifecycle` (`make test-lifecycle`) is the destructive counterpart, and
`scripts/e2e --mutate` runs the read-only sweep and then this mutate phase in
one invocation. It provisions an isolated `pmxcli` SDN (zone, vnet, and a
172.30.0.0/24 subnet off the host management network) and a `pmx-cli` resource
pool, then drives a throwaway QEMU VM and an LXC container through **every**
mutating sub-command: the full power-state matrix
(`start`/`stop`/`shutdown`/`reboot`/`reset`/`suspend`/`resume`) plus
`snapshot create`/`rollback`/`delete`, recording each verb individually, and
tears everything down. Every created resource is tagged `pmx-cli`, placed in the
`pmx-cli` pool, and attached to the isolated SDN, so other efforts on a shared
lab are never disturbed. Teardown always runs, and a crashed prior run is swept
clean before the next provisions. The storages it writes to are discovered from
the target cluster rather than pinned: the snapshot-capable volume storage for
guest disks, and file storages for templates, ISOs, and backups; and the run
header prints the three it chose. Discovery stays inside this project's own
storages: on a lab shared between members, whose datasets are named after their
owner off a common stem (`tank-lab-pmx`, `tank-lab-dbell`), the siblings that
are not ours are excluded before anything is ranked. The disk and volume `move`
verbs relocate to a scratch `dir` storage the run provisions on the test node
(`pmx-cli-move`, removed at teardown along with its directory), so they need no
second cluster storage and can never move a volume into somebody else's pool.
Set `PMX_E2E_ROOTDIR_STORAGE`,
`PMX_E2E_TMPL_STORAGE`, or `PMX_E2E_BACKUP_STORAGE` to pin any of them.

Verbs whose precondition the target lab cannot satisfy are recorded as SKIP
with the reason that blocked them, never as failures, so a skip always names
what to change rather than reading as a pass. What each one needs:

- qemu `reboot`

  a diskless VM has no guest OS to ACPI-reboot; the verb is proven on the
  Alpine container instead.

- lxc `suspend` / `resume`

  working CRIU support on the host.

- qemu `migrate`, lxc `migrate`, `bulk migrate`, `migrateall`, HA
  `migrate`/`relocate`, `wakeonlan`

  a second cluster node to accept the guest, or in `wakeonlan`'s case simply to
  address: the API refuses to wake the node serving the request. The bulk verbs
  are always pinned with `--vmids` to the run's own throwaway clone, so they
  never sweep up another workload. A single-node lab records all of them as
  skips; scale the lab to two nodes to unlock them.

- `replication` (cluster CRUD and the node-scoped `run`/`status`/`log`)

  two nodes plus a ZFS storage of the same name on both, which no lab is obliged
  to have. The run stages its own: a sparse file per node under `/var/lib`, a
  zpool on top, and a two-node `zfspool` storage that a single-purpose VM's disk
  lands on. All of it is destroyed at teardown. Staging needs passwordless root
  SSH to both nodes; without it the verbs skip.

- `node network apply`

  the isolated SDN vnet exists only in each node's config until that node
  reloads its host network, so the run reloads every node after `sdn apply` and
  again at teardown. A reload commits *all* staged interface changes on that
  node, so a node holding edits the run did not make is skipped and its bridge
  simply stays absent. Every node also needs `dnsmasq` installed (PVE's SDN DHCP
  plugin refuses to reload without it); the default instance should be disabled,
  as PVE's own SDN setup requires.

- `storage file-restore list` / `download`

  a Proxmox Backup Server: only PBS snapshots can be browsed, and a vzdump
  archive on a directory storage cannot. The run stages its own: a scratch
  datastore on the appliance, a token scoped to that datastore alone, a
  fingerprint-pinned `pbs` storage on the cluster, and a second backup of the
  throwaway container into it, and removes all of it at teardown. It backs up
  the container on purpose: that archive is a pxar of the rootfs, so the listing
  walks a real filesystem, where a VM archive holds raw block images the restore
  tooling can only open through a helper image. The run walks the archive down
  to a real file and downloads it, checking the bytes actually land. Point it at
  an appliance with `--pbs-context` or `$PMX_E2E_PBS_CONTEXT` (default
  `pbs-e2e`); without one the verbs record skips.

- `node disks` create/delete/init-gpt

  one spare disk on the test node that nothing else uses. The run refuses to
  touch a disk the API reports as in service, and a host-side wipefs/holders/
  zpool probe has to agree it is pristine before a byte is written. Set
  `PMX_E2E_SPARE_SERIAL` to pin one disk by serial on a host with several idle
  ones; unset, any unused disk is taken. Attach a small (16G is plenty)
  scratch disk to the node to cover these.

- qemu `agent` exec / exec-status / file-read / file-write / set-user-password

  a guest with `qemu-guest-agent` running. The run bakes its own agent image
  on the node with `virt-customize` from a Debian cloud image it downloads and
  caches once, so the only host prerequisite is `libguestfs-tools` and
  `qemu-utils`. Set `PMX_E2E_NO_IMAGE_FETCH` to forbid the download, in which
  case a pre-staged image under `/var/lib/vz/template/iso` is used if present
  and the verbs skip otherwise.

```bash
make test-e2e-mutate                       # read-only sweep + the destructive verb matrix
make test-lifecycle                        # the destructive verb matrix only, against `lab-pmx`
make test-lifecycle CONTEXT=prod
scripts/e2e --mutate --vm-only             # sweep + VM verb matrix (skip the container)
scripts/lifecycle --vm-only                # VM verb matrix only
scripts/lifecycle --ct-only                # container verb matrix only
```

`scripts/pbs-lifecycle` and `scripts/pdm-lifecycle` are the same idea for the
other two products, against the stack servers `make stack-up` provisions.

The PBS suite creates a scratch datastore of its own under `/var/lib` and drives
everything against that: the datastore verbs, gc/prune/verify both ad-hoc and as
scheduled jobs, a self-referential remote and both sync directions, users,
tokens, ACLs, realms, notification endpoints, metric servers, the ACME challenge
plugin, the whole tape *configuration* surface, and the host verbs that cannot
take the appliance off the network. Two things it stages for itself: a ~1KB host
backup pushed with `proxmox-backup-client` over root SSH (nothing else can
create a snapshot, and `snapshot delete`/`group delete` need one), and a
throwaway LDAP responder bound to the appliance's loopback: PBS *connects* to
the directory when an LDAP or AD realm is created, so those verbs cannot be
pointed at a dead address. Both are removed when the block ends.

The PDM suite drives the verbs that act on the manager itself: users, tokens,
ACLs, realms, dashboard views, WebAuthn and certificate configuration, the ACME
plugin, remotes, the subscription key pool and its pending-change queue,
automated-installation answers and tokens, and the same class of host verbs. It
deliberately writes nothing *through* a managed remote: no guest on a
registered cluster is started, snapshotted, or migrated, and no subscription key
is applied to a remote's node, so those verbs are recorded as skips naming what
they would have done. The same CLI paths are driven directly by the PVE suite
against guests it owns.

```bash
make test-pbs-lifecycle                    # against `pbs-e2e`
make test-pdm-lifecycle                    # against `pdm-e2e`
make test-pbs-lifecycle PBS_CONTEXT=lab-pbs
```

Both need passwordless root SSH to their appliance for the fixtures above;
without it the dependent verbs are recorded as skips saying so, and the rest of
the suite still runs.

See [`docs/test-coverage-matrix.md`](docs/test-coverage-matrix.md) for a
per-leaf-command map of e2e and mutate-phase coverage.

## Architecture

The binary entry point is `cmd/pmx`; all logic lives under `internal/`:

- `internal/cli`: the cobra root, persistent flags, dependency wiring, and one
  package per command group under `internal/cli/<group>/`.

- `internal/apiclient`: a thin wrapper assembling the `proxmox-apiclient-go`
  service handles (PVE and PBS), UPID extraction, and task-wait helpers.

- `internal/config`: config types, loader, atomic writer, and secret resolver.

- `internal/output`: the `table`/`plain`/`json`/`yaml` renderer.

- `internal/logx`: the JSONL slog logger.

- `internal/exec`, `internal/nodeaddr`: shell-out runner and node-address
  resolution for SSH/rsync.

See [`docs/DESIGN.md`](docs/DESIGN.md) for the full design.
