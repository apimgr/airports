# CLI Reference

The Airports project ships two binaries:

- `airports` — the HTTP server (also includes operational subcommands).
- `airports-cli` — a terminal client that queries any running Airports server.

## `airports` — Server Binary

### Synopsis

```
airports [flags]
airports --service <subcommand>
airports --update check|yes|branch <name>
airports --maintenance email test [--to ADDRESS] [--dry-run]
airports --maintenance tor <operation>
airports --maintenance security export TRACKING_ID [--output FILE]
airports --maintenance secret rotate <name>
airports --maintenance token [list|revoke <prefix> [--yes]]
airports --maintenance scheduler history <task>
airports --version
```

Running `airports` with no flags starts the server in the foreground, creating defaults on first run.

### Flags

| Flag | Env | Description |
|------|-----|-------------|
| `--config DIR` | `CONFIG_DIR` | Configuration directory (default: OS-standard config dir) |
| `--data DIR` | `DATA_DIR` | Data directory (default: OS-standard data dir) |
| `--cache DIR` | — | Cache directory (default: OS-standard cache dir) |
| `--log DIR` | `LOG_DIR` | Log directory (default: OS-standard log dir) |
| `--backup DIR` | — | Backup directory (default: OS-standard backup dir) |
| `--pid FILE` | `PID_FILE` | PID file path (default: OS-standard PID path) |
| `--port PORT` | `PORT` | Override listen port (default: random 64000-64999, persisted after first run) |
| `--address ADDR` | `LISTEN` | Listen address (default: `0.0.0.0`) |
| `--baseurl PATH` | — | URL path prefix the router mounts under (default: `/`) |
| `--mode MODE` | `MODE` | `debug`, `development`, or `production`; debug mode enables the debug facilities described below |
| `--daemon` | — | Detach from the terminal and run as a background daemon |
| `--debug` | `DEBUG` | Enable pprof, expvar, verbose request logs |
| `--color {auto\|on\|off}` | — | Color output (default: `auto`; accepts truthy/falsey values) |
| `--lang CODE` | `LANG`/`LC_ALL` | Startup output language; priority: flag, `server.lang`, `LC_ALL`/`LANG`, English |
| `--status` | — | Health check; exits 0 if healthy (used by Docker HEALTHCHECK) |
| `--version`, `-v` | — | Print version, commit, build date; exit |
| `--help`, `-h` | — | Show help; exit |
| `--maintenance` | — | Start in maintenance mode (read-only, serves maintenance page) |
| `--maintenance backup [path] [--include-ssl] [--include-data]` | — | Create a backup now; without a path, use the configured backup directory. Include all config SSL files or data files only when requested; referenced connection TLS files are always included |
| `--maintenance backup test [path]` | — | Verify a backup and its incremental base; prompts for an encrypted backup password |
| `--maintenance restore <path>` | — | Restore from a backup archive |
| `--maintenance pgp <action>` | `server.token` or root | Manage the security-report keypair (`generate`, `rotate`, `publish`, `export`, `import`, `delete`) |
| `--maintenance security export TRACKING_ID [--output FILE]` | `server.token` or root | Export the encrypted security-report notification; defaults to `TRACKING_ID.asc`, and `--output -` writes to stdout |
| `--maintenance secret rotate <name>` | `server.token` or root | Rotate `installation_secret`, `encryption_key`, or one metrics token: `metrics.prometheus`, `metrics.grafana`, or `metrics.loki` |
| `--maintenance token` | — | Show the masked `server.token` (`adm_` plus its last four characters) |
| `--maintenance token list` | `server.token` or root | List owner-token metadata and the masked operator token |
| `--maintenance token revoke <prefix> [--yes]` | `server.token` or root | Revoke a linked token or delete the primary token's owner and its data; typed confirmation unless `--yes` |
| `--maintenance data export --owner <prefix>` | `server.token` or root | Export owner and resource data as JSON |
| `--maintenance data delete --owner <prefix> [--yes]` | `server.token` or root | Delete an owner and its data |
| `--maintenance compliance report` | `server.token` or root | Print aggregate compliance settings, event counts, and audit-chain integrity |
| `--maintenance email test [--to ADDRESS] [--dry-run]` | `server.token` or root | Send a test email or preview templates without sending |
| `--maintenance tor <operation>` | `server.token` or root | Manage the running Tor service through its internal control endpoint |
| `--maintenance scheduler history <task>` | `server.token` or root | Show the task's recent execution history |

### Shell Integration

```
airports --shell completions [SHELL]  # print shell completions
airports --shell init [SHELL]         # print shell init command
airports --shell help                 # show shell help
```

`SHELL` is auto-detected from `$SHELL` when omitted.

### Update Commands

```
airports --update check        # check for updates
airports --update yes          # install available updates
airports --update branch NAME  # set update branch (stable, beta, devel; daily/rolling/dev/development alias devel)
```

### CLI Binary Downloads

The server reads release files from `{data_dir}/cli/` (or
`cli.binary_download.dir` in `yaml.d/maintenance.yml`). Provision the matching
CLI binaries plus `version.txt` and `sha256.txt` there from a release. The
server recomputes checksums before advertising or serving a binary;
`/api/autodiscover` lists each verified platform's version and SHA-256.
Downloads from `/cli/binaries/airports-cli-{os}-{arch}` are public by default;
set `cli.binary_download.require_auth: true` to require the server operator
token.

### Service Subcommands

```
airports --service --install   # install, enable, and start a system or user service
airports --service --uninstall # remove service and all server data (confirms first)
airports --service start
airports --service stop
airports --service restart
airports --service reload      # reload configuration
airports --service --disable   # stop and disable the service
airports --service --help
```

The binary auto-detects the local service manager: systemd, OpenRC, SysVinit, runit, launchd, FreeBSD rc, or Windows Service.
If system-service escalation is declined or unavailable, Linux systemd installs a per-user unit, macOS installs a LaunchAgent, and Windows creates a Task Scheduler logon task. Linux with another init system and BSD print that no user service is available and return successfully. Run later commands as the same user to control an installed user service.

### Scheduler Subcommands

```
airports scheduler list                # list all scheduled tasks
airports scheduler show <id>           # show a task's detailed status
airports scheduler run <id>            # run a task immediately
airports scheduler enable <id>         # enable a task
airports scheduler disable <id>        # disable a task
airports scheduler history <id>        # show a task's execution history
```

### Examples

```bash
airports                                # start with defaults
airports --port 9000 --debug            # dev run on alt port with debug
airports --config /etc/apimgr/airports  # use alternate config directory
sudo airports --service --install
sudo airports --service start
airports --backup /var/backups/airports/backup.tar.gz
airports --update check
```

## `airports-cli` — Client Binary

A standalone terminal client. It does not bundle any airport data of its own — the server is the source of truth.

### Synopsis

```
airports-cli [flags] <command> [args...]
```

### Commands

| Command | Description |
|---------|-------------|
| `search <query>` | Free-text search by name, city, or code |
| `<query>` | Bare arguments are treated as a free-text search (for example, `airports-cli JFK`) |
| `get <code>` | Fetch a single airport by ICAO or IATA code |
| `nearby <lat> <lon> [n]` | N closest airports to a coordinate (optional result count) |
| `health` | Show server health status |

### Interactive mode

Starting `airports-cli` without a command selects the interface from the current environment. A terminal opens the TUI, which includes search, airport lookup, nearby airports, health, version, connection setup, and a general API explorer. A supported local desktop session opens the native GUI when the client was built with `-tags gui`; otherwise it falls back to the TUI when a terminal is available. Headless sessions show command help and require a command. When `src/client/gui` exists, `make build` and release workflows produce separate optional `airports-cli-gui-{os}-{arch}` artifacts for Linux, macOS, and Windows. These depend on the platform system loader and remain separate from static CLI updates.

The CLI resolves and verifies a server in this order: `--server`,
`AIRPORTS_SERVER_PRIMARY`, `DOMAIN` with optional `PORT`, `server.primary` in
`cli.yml`, then the embedded `OfficialSite`. Each URL must answer
`GET {url}/api/autodiscover` with the Airports discovery document. Invalid
configured/default URLs are skipped; an invalid explicit flag or environment
URL is an error. If no candidate works, an interactive CLI opens setup, while
noninteractive commands report the URLs tried and require a working source.
Only a checked URL is saved, and an explicit `--server` replaces
`server.primary` only when the saved value is empty or invalid.
When `--help` is shown, the `--server` flag lists the embedded `OfficialSite`
as its default when that metadata is set; the value is still checked before use.

### Flags

| Flag | Env | Description |
|------|-----|-------------|
| `--server URL` | `AIRPORTS_SERVER_PRIMARY` | Explicit server URL; otherwise use verified server discovery sources |
| `--token TOKEN` | `AIRPORTS_TOKEN` | API token for authenticated operations |
| `--config NAME` | — | Config profile name (default: `cli.yml`) |
| `--api-version VERSION` | — | API version path segment (default: `v1`) |
| `--format FORMAT` | `AIRPORTS_OUTPUT_FORMAT` | Output format: `table`\|`json`\|`yaml`\|`plain`\|`csv` |
| `--output FORMAT` | — | Alias for `--format` |
| `--limit N` | — | Maximum search results, from 1 to 1000 (default: 20; configurable with `defaults.limit` in `cli.yml`) |
| `--json` | — | Output as JSON (default) |
| `--yaml` | — | Output as YAML |
| `--color {auto\|on\|off}` | `AIRPORTS_OUTPUT_COLOR` | Color output (default: `auto`; accepts truthy/falsey values and respects `NO_COLOR`) |
| `--lang CODE` | `LANG`/`LC_ALL` | Language for output (priority: flag, saved config, `LC_ALL`/`LANG`, English) |
| `--debug` | `AIRPORTS_DEBUG` | Enable debug output |
| `--update {check\|yes\|no}` | — | Check for a client update, install it, or skip applying it |
| `--help`, `-h` | — | Show this help |
| `--version`, `-v` | — | Show client version |

The complete client environment list is `AIRPORTS_SERVER_PRIMARY`, `DOMAIN`,
`PORT`, `AIRPORTS_SERVER_TIMEOUT`, `AIRPORTS_TOKEN`, `AIRPORTS_OUTPUT_FORMAT`,
`AIRPORTS_OUTPUT_COLOR`, `AIRPORTS_OUTPUT_EMOJI`, and `AIRPORTS_DEBUG`. The
client does not map other `AIRPORTS_*` names to configuration.

### Shell Integration

```
airports-cli --shell completions [SHELL]  # print shell completions
airports-cli --shell init [SHELL]         # print shell init command
airports-cli --shell help                 # show shell help
```

### Configuration

Server URL, token, color, language, and the default search limit are saved to `~/.config/apimgr/airports/cli.yml` (or the profile named by `--config`), with the server URL stored under `server.primary` and the limit under `defaults.limit`. Command-line flags take precedence over environment and saved values. Supported client environment variables are `AIRPORTS_SERVER_PRIMARY`, `DOMAIN`, `PORT`, `AIRPORTS_SERVER_TIMEOUT`, `AIRPORTS_TOKEN`, `AIRPORTS_OUTPUT_FORMAT`, `AIRPORTS_OUTPUT_COLOR`, `AIRPORTS_OUTPUT_EMOJI`, and `AIRPORTS_DEBUG`; there is no environment override for the default search limit or API version. There is no localhost fallback: interactive setup verifies `/api/autodiscover` before saving a URL, and non-interactive use requires a candidate that passes server discovery.

### Examples

```bash
airports-cli search "kennedy"
airports-cli JFK
airports-cli --limit 10 "New York"
airports-cli get KJFK
airports-cli nearby 40.7128 -74.0060 5
airports-cli --server https://airports.example.com health
airports-cli --format yaml get JFK
airports-cli --shell completions bash > /etc/bash_completion.d/airports-cli
```
