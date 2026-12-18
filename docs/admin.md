# Admin & Operations Guide

## No Web Admin Panel

**Airports has no admin web panel, login accounts, or login flow.** Public airport data is read-only. Anonymous owner identities use owner tokens; metrics endpoints use service-specific bearer tokens, and the Tor process-control routes accept loopback callers only.

All operator tasks happen out-of-band via:

- The `airports` CLI (service install, backup, restore, update, security report maintenance, config display)
- `server.yml`, area drop-ins in `yaml.d/`, and the separate `secrets.yml` file
- The machine's service manager (`systemctl`, `launchctl`, etc.)

If you are looking for "how do I log into the admin panel?", there is no answer — the panel does not exist by design.

## Operator Surface

| Task | Tool |
|------|------|
| Start / stop / restart | `airports --service {start,stop,restart}` |
| View live status | `airports --status` |
| View health | `curl -q -LSsf http://YOUR_SERVER/server/healthz` |
| Tail logs | `journalctl -u airports` |
| Change config | Edit `server.yml` or a relevant file in `yaml.d/`; the server watches for changes |
| Run backup | `airports --backup` |
| Restore | `airports --maintenance restore <archive.tar.gz>` |
| Upgrade | `airports --update` or `docker pull` |
| Check config | Start the server with the intended configuration; invalid settings warn and use defaults, while malformed `server.token` fails closed for authentication and conflicting legacy DNS provider aliases report `config_conflict` in degraded health |
| Show config | `airports --config show` (secrets masked) |
| Test email | `airports --maintenance email test` |
| Manage Tor | `airports --maintenance tor status` |

## Where Things Live

| Path | Contents |
|------|----------|
| `{config_dir}/server.yml` | Main config |
| `{config_dir}/yaml.d/branding.yml` | Public branding, SEO, theme, and operator page content |
| `{config_dir}/secrets.yml` | Operator and service tokens, encryption key, SMTP/CAPTCHA secrets |
| `{config_dir}/ssl/` | TLS certs and keys |
| `{config_dir}/tor/` | Tor `torrc` (binary owns Tor entirely) |
| `{data_dir}/security/geoip/` | Downloaded MMDB files |
| `{data_dir}/tor/` | Tor hostname and hidden-service keys |
| `{data_dir}/db/sqlite/server.db` | App SQLite database (operational state only — airport data is embedded) |
| `{log_dir}/access.log` | Request access log |
| `{log_dir}/error.log` | Error log |
| `{data_dir}/backups/` | Backup archives |
| `{data_dir}/cli/` | Operator-provisioned CLI release binaries and version/checksum manifests |

See [installation.md](./installation.md) for OS-specific default paths.

## Backups

Backups include:

- `server.yml` and `secrets.yml`
- Configuration area drop-ins under `yaml.d/` (including `branding.yml`)
- Branding images in `assets/` and disclosure keys under `security/` when present
- The SQLite operational DB (`server.db`) when SQLite is configured; a remote
  libSQL database is backed up by its provider and its local mirror is excluded
- Every application secret row in `app_secrets.json`, including key-rotation
  grace-period values needed to restore encrypted data
- TLS certificates and keys
- Tor hidden-service keys

Backups **do not** include GeoIP, blocklist, or CVE data — these are re-downloadable.
The fetched branding-image cache is also excluded because it is derived from
the configured image URLs.

When restoring to a remote database, existing database rows and their live
secret material remain authoritative. A SQLite archive seeds an empty remote
database; a remote-database archive supplies application secrets only when the
remote database has no application data.

```bash
airports --backup                                    # writes to {data_dir}/backups/
airports --backup /mnt/external/backups/             # custom destination
airports --maintenance restore /mnt/external/backups/airports-2026-05-15T03-00-00Z.tar.gz
```

Automated backups can be enabled via the scheduler block in `server.yml`.

## Security Reports

Coordinated disclosure reports are stored in the application database with the
report body and researcher contact details encrypted separately. The operator
can list reports, inspect non-report metadata, and advance a report using the
maintenance CLI:

```bash
airports --maintenance security list
airports --maintenance security list --status triaged
airports --maintenance security show sec_0123456789abcdef
airports --maintenance security export sec_0123456789abcdef --output /secure/path/sec_0123456789abcdef.asc
airports --maintenance security update sec_0123456789abcdef --status confirmed --comment "Fix is in progress"
```

These commands require root or the configured `server.token`. `show` never
prints the vulnerability report body. Moving a report to `disclosed` adds an
eligible researcher credit to the public hall of fame. `security export` writes
the encrypted MIME notification used for maintainer email; it never decrypts
report content. The default output is `TRACKING_ID.asc`, and `--output -`
writes the encrypted message to stdout.

## Sensitive maintenance

The maintenance commands below require root or the configured `server.token`.
Root-secret rotation and PGP private-key export/import/deletion also require
typed confirmation. The operator token is re-prompted for sensitive operations.

```bash
airports --maintenance pgp generate
airports --maintenance pgp rotate
airports --maintenance pgp publish
airports --maintenance pgp export public
airports --maintenance pgp export private /secure/path/pgp-private.asc
airports --maintenance pgp import /secure/path/pgp-private.asc
airports --maintenance pgp delete

airports --maintenance secret rotate installation_secret
airports --maintenance secret rotate encryption_key
airports --maintenance secret rotate metrics.prometheus
airports --maintenance secret rotate metrics.grafana
airports --maintenance secret rotate metrics.loki
airports --maintenance token
airports --maintenance token list
airports --maintenance token revoke PREFIX [--yes]
airports --maintenance data export --owner PREFIX --output airports-export.json
airports --maintenance data delete --owner PREFIX
airports --maintenance compliance report
airports --maintenance scheduler history backup_daily
```

The compliance report lists enabled standards and current configuration facts:
consent storage, configured data retention and DPO contact availability, CCPA
opt-out applicability, backup retention and encryption, TLS, audit-log status,
enabled audit categories, security-report retention, aggregate owner/resource
counts, recent compliance events, and the last backup time. It also lists
matrix-derived requirements such as minimum audit retention and the shortest
specified breach deadline. These are required settings, not proof that the
corresponding controls are implemented or operating. Configure GDPR residency
regions with `server.compliance.gdpr_allowed_regions` and the FedRAMP impact
level with `server.compliance.fedramp_impact_level` (`Low`, `Moderate`, or
`High`). FedRAMP's US-only residency requirement is reported as a requirement;
the application cannot verify the hosting provider's physical data location.
This report is not a certification or an assessment that an external standard
is met.

`audit.log` uses JSON Lines. Each entry includes a unique ID, UTC timestamp to
milliseconds, event, category, severity, actor, result, and a `prev` SHA-256
link to the preceding line. The first entry uses 64 zeroes; the first entry
after rotation continues the chain. The server verifies the active file at
startup and the file being closed at rotation, records a broken chain once as
`security.audit_chain_broken`, and continues appending. `keep: none` removes
rotated files; a local chain anchor preserves continuity for the active file.
The compliance report prints `intact (N entries)` or
`broken at <file>:<line>`.

Token revocation asks for the linked-token prefix or primary owner's ID. A
primary-token revocation deletes the owner, all tokens, and its resources in
one database transaction. `--yes` skips the typed confirmation for scripts.

Data exports contain owner and token metadata plus owned resources, never token
values or hashes. Airports currently has no owner-owned resource records.
Deletion removes the owner's tokens and record transactionally and retains only
an anonymized compliance event. PGP rotation re-encrypts retained report bodies;
deleting the PGP key makes PGP-encrypted reports unreadable, so the command
requires explicit confirmation.

## Monitoring

Metrics are internal operational endpoints. Restrict them to the monitoring network
with a firewall or reverse-proxy rule; do not expose `/metrics` or `/server/metrics`
publicly. Prometheus, Grafana, and Loki pull use independent bearer tokens,
generated into `secrets.yml` at startup when missing. Loki push credentials are
issued by the remote service and must be set by the operator. Rotate a generated
token with
`airports --maintenance secret rotate metrics.{prometheus|grafana|loki}`; the
replacement is written to `secrets.yml` and is not printed. Send the token in
`Authorization: Bearer <token>`; query-string tokens are not accepted.

| Endpoint | Service token | Response |
|----------|---------------|----------|
| `GET /metrics` or `/server/metrics` | `prometheus` | Prometheus text exposition, including all exported metrics |
| `GET /server/metrics/grafana` | `grafana` | Importable Grafana dashboard JSON with a Prometheus datasource variable |
| `GET /server/metrics/loki` | `loki` | Secret-free delivery status for the configured outbound Loki sink |

The service endpoints also have versioned and unversioned API aliases. Root
aliases (`/metrics[/{service}]`) can be disabled with
`metrics.root.enabled: false`. Configure metrics under `metrics` in `server.yml`
or a `server.d/` drop-in:

```yaml
metrics:
  enabled: true
  allow_unauthenticated: false
  root:
    enabled: true
  prometheus:
    token: ""
  grafana:
    token: ""
  include_system: true
  include_runtime: true
  loki:
    enabled: false
    token:
      pull: ""
    max_entries: 1000
    max_age: 1h
```

The service tokens are credentials and are stored in `secrets.yml`.

The metrics include HTTP, database, cache, scheduler, system, Go runtime,
authentication, rate-limit, Tor, and airport request measurements. Cache metrics
include hits, misses, evictions, current item count, and current bytes. Memory
cache size and bytes are exact for the live in-process entries. Valkey/Redis
scans only this cache's configured key prefix and sums live key count and Redis
logical key and value bytes. Repeated SCAN results count once. If Redis scanning
or key inspection fails, size and eviction samples are omitted and the previous
complete snapshot is retained. Evictions are inferred from previously observed
keys that disappear before their TTL, so external deletions can also count and
an eviction between scrapes may be missed. Raw cache keys are never metric
labels. The Grafana dashboard is served by the `grafana` service token and uses
the same per-service authentication rule.

- **Health endpoint**: `GET /server/healthz` (HTML for browsers, human-readable text for CLI clients) or `GET /api/{api_version}/server/healthz` (JSON by default, machine-readable dot-notation text for `.txt`, `Accept: text/plain`, or non-interactive API clients).
- **About endpoint**: `GET /server/about` shows the project description, features, links, and version.
- **Docker healthcheck**: built in (`airports --status`).

## Scheduler

The binary includes its own scheduler — **never depend on cron or systemd timers managed outside the application**. Default jobs:

| Job | Default cron | Purpose |
|-----|--------------|---------|
| TLS renewal | `0 3 * * *` | Renew certificates within the configured window |
| GeoIP refresh | `0 3 * * 0` | Weekly ip-location-db update |
| Public IP refresh | `@every 12h` | Discover one public address per family for URL fallback; also runs at startup and is configurable with `server.scheduler.tasks.public_ip_refresh.schedule` |
| Blocklist refresh | `0 4 * * *` | Fetch configured blocklists |
| CVE refresh | `0 5 * * *` | Update vulnerability data |
| Update check | `0 6 * * *` | Check release metadata |
| Disk check | `*/5 * * * *` | Warn operators when a data, log, or backup volume is low |
| Token cleanup | `*/15 * * * *` | Remove expired/revoked token state |
| Log rotation | `0 0 * * *` | Rotate application logs |
| Backup | `0 2 * * *` | Create a scheduled backup (one retained by default; optional weekly, monthly, and yearly archives are disabled) |
| Health check | `*/5 * * * *` | Refresh server health state |
| Tor health | `*/10 * * * *` | Check the configured Tor service |

Schedules and enablement are configurable under `server.scheduler.tasks`.
Inspect recent runs with `airports --maintenance scheduler history <task>`;
this command requires root or the configured `server.token`.

## Reverse Proxy

The recommended deployment is behind a reverse proxy (nginx, Caddy, Traefik) terminating TLS. The container binds `172.17.0.1:64580:80` by default so only the proxy can reach it.

The binary auto-detects when it is behind a reverse proxy via `X-Forwarded-*` headers and adapts `DOMAIN`, scheme, and remote IP accordingly.

## Telemetry

There is no mandatory telemetry or phone-home. Optional analytics can be configured and is loaded in visitors' browsers only when consent permits it. Server outbound requests use HTTPS except for the public-IP lookup, which uses plain HTTP as specified by the provider contract. The binary makes outbound requests for:

- GeoIP database and checksum updates (`github.com` release assets)
- ACME certificate issuance (`acme-v02.api.letsencrypt.org`) when TLS-ACME is enabled
- Update checks (`api.github.com`) when `airports --update` is invoked
- Public IPv4 and IPv6 discovery (each family independently tries `ifcfg.us`, `ifconfig.co`, `ifconfig.me`, `api.ipify.org`, `icanhazip.com`, then `checkip.amazonaws.com`)

All outbound endpoints are documented in [integrations.md](./integrations.md).
