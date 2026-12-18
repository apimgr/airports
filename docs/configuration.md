# Configuration

The server merges settings from these layers, from lowest to highest priority:

1. Built-in defaults
2. `server.yml`
3. YAML drop-ins in `server.d/`, sorted by filename
4. `secrets.yml` for credentials
5. Every-start environment variables and command-line flags

Maps merge recursively. A higher-layer scalar or list replaces the lower-layer
value. `server.yml` is the base file; operators may use drop-ins to override
selected settings. The server reads drop-ins in byte-wise filename order and
writes a changed setting back to the file that supplied it. It never creates
drop-in files. Credentials are stored in `secrets.yml`.

## Config File Location

| Platform | Default path |
|----------|--------------|
| Linux (system) | `/etc/apimgr/airports/server.yml` |
| Linux (user) | `~/.config/apimgr/airports/server.yml` |
| macOS | `~/Library/Application Support/airports/server.yml` |
| Windows | `%APPDATA%\airports\server.yml` |
| Container | `/config/airports/server.yml` |

Override the config directory with `--config /path/to/dir` or `CONFIG_DIR=/path/to/dir`
(the server always reads `server.yml` from within that directory).

The server creates `server.yml` and `secrets.yml` on first run. Operator-owned
overrides may be placed in `{config_dir}/server.d/`; public branding and page
content can be configured there or in `server.yml`. The operator token uses the
`adm_` prefix and is stored in `secrets.yml`. The config directory and private
files use owner-only permissions.

Earlier installations may have `{config_dir}/yaml.d/`. When `server.d/` is
absent, startup renames `yaml.d/` to `server.d/`; when both exist, `server.d/`
wins and the legacy directory is ignored with a warning. A read-only config
directory continues to load `yaml.d/` without renaming it. Legacy
configuration keys are migrated in place with a byte-for-byte `.bak` copy.
Invalid individual values, explicit `null` values, and duplicate keys fall
back to the lower-priority value with a warning. An unparseable file is
skipped; during reload, the last successfully loaded configuration stays
active.

## Merge, Migration, and Persistence

Configuration priority, lowest to highest, is built-in defaults, `server.yml`,
each `server.d/*.yml` or `*.yaml` file in byte-wise filename order,
`secrets.yml`, every-start environment variables, and command-line flags. Maps
merge recursively; a higher-layer scalar or list replaces the lower value.
Missing, `null`, empty, and invalid values do not override a lower layer unless
the setting explicitly defines an empty value. Invalid values produce one
warning naming the source and key. An unparseable source is skipped at startup;
on reload its last good configuration remains active.

The server writes a changed setting to the file that currently supplies its
effective value. If no file supplies it, the server writes it to `server.yml`.
Only that setting is changed; other keys, their order, and comments are
preserved. Writes use a temporary file, `fsync`, and atomic rename with mode
`0600`. If the supplying file cannot be written, the change fails with an error
that names the file. The server does not write the value to another layer or
create a drop-in.

At startup, supported legacy keys are renamed or removed in the file where
they occur. Before rewriting, the server saves the exact original bytes to a
neighboring `.bak` file with mode `0600`; backups are not loaded as config.
When an old and canonical key conflict, the canonical key wins and the old key
is dropped, except for the documented DNS provider conflict rules. If a
read-only source cannot be migrated, the server keeps it and reads the legacy
value for that run, with one warning. Unknown keys inside defined sections are
warned about and retained.

Credentials belong in `secrets.yml`, which is merged after all drop-ins. If a
credential is found in `server.yml` or a drop-in, startup first writes it to
`secrets.yml` atomically with mode `0600`, then makes a byte-for-byte `.bak`
of each source and removes the credential from that source. If a source backup
or removal fails, already changed sources are restored and the previous
`secrets.yml` is restored (or the newly created file is removed); startup
returns an error. On first run, a failure to create `server.yml` after saving
secrets also restores the previous `secrets.yml`. Rollback failures are
included in the error. Credential values are never printed in logs or
configuration output. Backups include `secrets.yml` when it exists.

`server.yml`, `secrets.yml`, every drop-in, and the `server.d/` directory use
private permissions (`0600` for files and `0700` for the directory). An
unfixable file that is already private can be read with one warning. An
unfixable file readable by group or others is rejected at startup; at reload,
the unsafe edit is rejected and the last good configuration remains active.
The watcher monitors `server.yml`, `server.d/`, `secrets.yml`, and
`{data_dir}/assets/` and re-merges the layers after a change.

## Modes

| State | Mode | Debug | Use |
|-------|------|-------|-----|
| Production | `production` | off | Live deployment |
| Production + Debug | `production` | on | Temporary live debugging |
| Development | `development` | off | Local development |
| Development + Debug | `development` | on | Full development diagnostics |
| Debug | `debug` | off | Debug mode with `/debug/*` explicitly disabled (`MODE=debug DEBUG=false`) |
| Debug + Endpoints | `debug` | on | Full diagnostics; default when `MODE=debug` and `DEBUG` is unset |

`MODE=debug` is explicit opt-in and defaults debugging on. An explicit `--debug` flag or non-empty `DEBUG` value wins; a set-but-empty `DEBUG` is unset. Debug routes exist only under `/debug/*`, require the operator Bearer token, and pprof/expvar require their respective settings.

## Core Settings

The optional `server.baseurl` setting serves every route below a path prefix.
Use `/` for the site root or a normalized path such as `/myproject`; trusted
reverse proxy prefix headers take precedence when the request comes from a
configured trusted proxy. The `--baseurl` flag overrides the config value.

```yaml
server:
  mode: production
  baseurl: /
  address: "[::]"
  # With no port configured, the server selects and persists a 64xxx port.
i18n:
  default_language: en
  available_languages: [en, es, fr, ar, de, it, ja, zh]
```

Only `default_language` and `available_languages` are configurable. `default_language` selects the language for operator email; web requests fall back to English. Internationalization is always enabled, and the language preference cookie is fixed as `lang` with a one-year lifetime.

`url_detection` controls request-aware URL resolution and trusted proxy
domain learning. Forwarded hostname and protocol values are considered only when
the request peer is a configured trusted proxy; invalid hosts and untrusted
forwarded headers are ignored. Tor requests detected through the dedicated
loopback listener's validated PROXY-protocol circuit metadata keep their HTTP
URL; a client-controlled `.onion` Host header does not establish Tor identity.
Learning is bounded by `sample_window` and
`min_samples`; `live_reload` controls whether an observed trusted hostname is used
immediately, and `log_changes` controls domain/protocol change logs.

`web.reports` sets two simultaneous public browser-report limits per client IP:
60 reports in a 60-second weighted sliding window and 10 reports in a 10-second
weighted sliding window by default. Every attempt counts against both windows,
including requests rejected for exceeding either limit. All report types share
the counters.

```yaml
web:
  reports:
    rate_limit_per_minute: 60
    rate_limit_per_ip_burst: 10
```

Owner-token policy uses the `token.*` keys in `server.yml` or an operator-chosen
`server.d/*.yml` drop-in. The server never creates a fixed drop-in file.
Primary and linked tokens are encrypted at rest with `security.encryption_key`; the
owner-token cookie name is fixed per project. The default cookie lifetime is
one year and slides forward when a valid primary token is used.

Closed security reports are removed after `security.reports.retention_days`
(default `365`). Open reports are retained. This value controls the daily
`security_cleanup` task.

```yaml
security:
  reports:
    retention_days: 365
```

```yaml
token:
  max_linked: 25
  cookie_max_age: 1y
  idle_purge_days: 0
```

`session` sets attributes for cookies issued by browser-session
features. The default `max_age: 0s` creates a browser-session cookie. The
`secure: auto` setting follows HTTPS as resolved from TLS or trusted proxy
headers and remains secure for trusted Tor requests. These settings do not change the separate
CSRF, consent, or JavaScript-readable preference-cookie policies.

```yaml
url_detection:
  learning: true
  min_samples: 3
  sample_window: 5m
  log_changes: true
  live_reload: true
```

```yaml
log:
  level: info
  compress: false
  access:
    file: access.log
    type: apache
  error:
    file: error.log
    type: iso8601
limit:
  read:
    requests: 120
    window: 60
  write:
    requests: 10
    window: 60
  health:
    requests: 120
    window: 60
  strict:
    requests: 10
    window: 900
  auth_failures:
    requests: 5
    window: 900
  global_burst: 240
```

`log.compress` controls gzip compression for rotated files across all log
kinds. Leave `log.audit.compress` unset to inherit that value, or set it to
`true` or `false` to override compression for the audit log only.

`contact` is the canonical recipient tree for server notifications,
security reports, abuse reports, and contact form submissions. The admin
address and webhook URLs are private; the security and abuse addresses may be
shown on public security/contact pages according to their fallback rules.

```yaml
contact:
  admin:
    email: "admin@{fqdn}"
    webhooks:
      telegram: ""
      discord: ""
      slack: ""
      mattermost: ""
      pushover: ""
      gotify: ""
      generic: ""
  security:
    email: "security@{fqdn}"
    webhooks: {}
  abuse:
    email: ""
    webhooks: {}
  dpo:
    name: ""
    email: ""
  general:
    email: ""
    webhooks: {}
```

An empty role email falls back to the admin email, except public abuse contact
display, which falls back to the general email and never exposes admin. Webhook
destinations use the same per-role fallback order. Keep webhook URLs private;
debug config output redacts them.

The public `/server/dpo` page and `/api/{api_version}/server/dpo` response use
the configured DPO name and email. If the DPO email is empty, they fall back to
the general contact email; they never expose the admin email. The HTML page
links to the privacy policy and `/server/security`; it never links directly to
the report form.

The contact page requires a CAPTCHA on every submission. The default
`simple` provider uses a self-hosted arithmetic challenge and also applies to
Tor and I2P requests. Clearnet requests may use reCAPTCHA v2 or hCaptcha;
those providers require both a public site key and a private secret key.
Simple challenges are stored as expiring hashes in the application database
and are single-use across server instances. Provider verification has a
five-second timeout. Contact submission uses a review step before any email is
sent. The secret key is redacted from debug configuration output and stored in
`secrets.yml`.

The AI discovery document is generated at `/.well-known/llms.txt` and `/llms.txt`
by default. Endpoint paths are collected from the registered API routes, and
the current request hostname is used when building absolute URLs.

Brand title, tagline, description, SEO tags, and the default theme use their
canonical `branding.*` and `seo.*` keys in `server.yml` or an operator-chosen
`server.d/*.yml` drop-in. The server never creates a fixed drop-in file. The
optional `web.ui.accent` value accepts `#RRGGBB`;
when valid, the server generates contrast-adjusted colors in
`/static/css/accent.css`. Logo, favicon, and Open Graph images can be HTTPS
URLs, validated image data URIs, or file names under `assets/`. Local image
files require `assets/` mode `0700` and file mode `0600`; remote images are
fetched over HTTPS with public-address, redirect, MIME, and size checks, are
limited to 256 KiB per source image, and are cached under the data directory.

Configured images are served through opaque same-origin URLs. Raster variants
are generated on demand and cached in the private branding cache. Logo variants
at 50px and 200px widths preserve the source aspect ratio. Favicon variants at
16, 32, 48, 180, 192, and 512px are square and fit the source on a transparent
background without stretching or cropping. The Open Graph variant is exactly
1200×630 pixels, scaled to cover and center-cropped. SVG and ICO files remain
in their original format.

The built-in `/server/terms` page includes acceptance, acceptable use, liability,
changes, and governing law. Its default governing-law text names the United
States without regard to conflict-of-law rules. Operators can replace
the page through `branding.content.terms`.

## Public help, contact, and MCP pages

```yaml
server:
page:
  help:
    # Project-specific Markdown appended to the built-in help page.
    content: ""
    # Project-specific Markdown appended to the base MCP help page.
    mcp: ""
  contact:
    enabled: true
    captcha: simple
    captcha_site_key: ""
    # Kept in secrets.yml; never returned by the config API.
    captcha_secret_key: ""
    success_message: "Thank you for your message. We'll respond soon."
llms:
  enabled: true
  include_endpoints: true
  include_schemas: false
  custom_sections: []
```

The help page and its JSON mirror use `page.help.content`. The MCP
setup page and its JSON mirror use `page.help.mcp`; the built-in
sections, endpoint URL, aliases, and tool list remain generated from the
running server. See [`api.md`](./api.md#model-context-protocol) for client
connection details.

```yaml
web:
  llms:
    enabled: true
    include_endpoints: true
    include_schemas: false
    custom_sections: []
  api_contact: ""
```

`api_contact` is shown in the discovery document and falls back to the general
contact email when empty. Custom sections are appended as Markdown.

```yaml
page:
  contact:
    enabled: true
    captcha: simple
    captcha_site_key: ""
    captcha_secret_key: ""
    antispam:
      honeypot: true
      min_fill_seconds: 3
      max_age_seconds: 43200
      per_ip: 5
      per_email: 3
      global: 60
      window: 1h
      max_links: 10
      reject_markup: true
      blocked_words: []
      blocked_email_domains: []
      strikes: 3
      ban_hours: 24
      review_min_seconds: 2
      review_max_seconds: 900
      duplicate_window_hours: 24
    success_message: "Thank you for your message. We'll respond soon."
```

The report form offers abuse, DMCA, and privacy requests; security reports use
the separate security-report flow. Each submission passes a server-rendered
review and confirmation step before delivery. Abuse and DMCA reports resolve
to the abuse recipient, privacy requests to the DPO recipient, and configured
webhooks follow the same per-role fallback order. SMTP must be enabled for
email delivery. CAPTCHA verification fails closed; Tor and I2P always use the
built-in simple challenge, and clearnet reCAPTCHA/hCaptcha forms keep the
simple challenge as a no-JavaScript fallback.

The antispam values control minimum form-fill time, token lifetime, accepted
submission limits, allowed same-site links, markup rejection, blocked words
and email domains, strike bans, review timing, and duplicate suppression.
Setting an individual numeric limit to `0` disables that rule. IP and strike
limits are skipped for Tor and I2P requests; per-email and global limits still
apply. Rejections are logged as `contact.spam_blocked` with only a reason and
client IP, never submitted content.

The CLI binary endpoint serves only locally provisioned release files from
`{data_dir}/cli/`. Configure the directory and optional authentication with
the canonical `cli.binary_download.*` keys in `server.yml` or an
operator-chosen `server.d/*.yml` drop-in; the server never creates a fixed
drop-in file. It validates each binary against
`sha256.txt` and publishes the version from `version.txt`:

```yaml
cli:
  binary_download:
    dir: "{data_dir}/cli"
    require_auth: true
```

Analytics is disabled by default. Configure one provider under
`server.tracking`; the server validates its ID and URL and disables tracking
with a warning if the configuration is invalid. Analytics loads only when the
effective consent state allows it, and is always disabled for Tor requests.

```yaml
tracking:
  # Provider: google, matomo, piwik, owa, fathom, plausible, umami, simple, or cloudflare.
  type: ""
  id: ""
  url: ""
privacy:
  consent:
    show_until_acknowledged: true
    policy:
      version: "1"
    show_preferences: true
    preferences_text: "Manage Preferences"
```

`url` is required for Matomo, Piwik, Open Web Analytics, and Umami; it is
optional for Fathom and Plausible. Google Analytics, Simple Analytics, and
Cloudflare Web Analytics use their hosted endpoints. The consent banner stores
the visitor's analytics choice in the `cookie_consent` cookie. Tor requests do
not load third-party analytics scripts.

```yaml
geoip:
  allow_countries: []
  deny_countries: []
  unknown_behavior: allow
  tor_behavior: allow
  presets: {}
  content_restrictions: {}
ssl:
  enabled: false
  cert: ""
  key: ""
  letsencrypt:
    enabled: false
    email: ""
    challenge: http-01
    dns_provider: cloudflare
    dns_credentials:
      CF_DNS_API_TOKEN: "your-token"
scheduler:
  timezone: America/New_York
  geoip_update:
    enabled: true
    schedule: "0 3 * * 0"
  backup_daily:
    enabled: true
    schedule: "0 2 * * *"
tor:
  binary: ""
```

For DNS-01, set `ssl.letsencrypt.dns_provider` to a lego provider name and
provide its environment-variable credentials as one flat map. The credentials
above show the YAML input form: at startup the server encrypts each value and
moves the map to `secrets.yml`; generated `server.yml` files never contain
credential values. See the provider's lego documentation for its required
field names.

GeoIP lookup is always active; there is no enable toggle. Country lists are
empty by default. Unknown-location and Tor requests are allowed unless their
respective behavior is set to `deny`. Presets and per-country content
restrictions are operator-authored and empty by default.

Content restriction entries use immutable public record IDs, such as
`airport:01a21a4d-4000-76ad-8874-ae2b0b8d0b9d`. Airport IDs are UUIDv7 values
derived from the stable OurAirports source ID; the embedded source join key is
never returned by the API. A matching country, `UNKNOWN`, or `TOR` selector
omits the designated airport from pages, API reads, GraphQL reads, and data
exports. Lookup failures and private addresses do not apply content
restrictions.

`web.headers.honor_dnt` defaults to `false`. When enabled, `DNT: 1` is honored
as a privacy opt-out for the request. `Sec-GPC: 1` is always honored.
`web.headers.server_timing_in_debug_only` defaults to `true`. It emits the
`Server-Timing` response header only while debug mode is active; production
never emits it, and setting this option to `false` disables it in every mode.

The built-in `disk_check` task runs every five minutes by default and checks
the filesystems containing the data, log, and backup directories. Low-disk
notifications are deduplicated per volume, repeat at most every 24 hours while
usage remains high, and reset after usage falls five percentage points below
the configured threshold.

```yaml
notify:
  disk_low:
    enabled: true
    threshold_percent: 85
    repeat: 24h
  database_error:
    enabled: true
    failures: 3
    repeat: 24h
scheduler:
  disk_check:
    enabled: true
    schedule: "@every 5m"
  database_check:
    enabled: true
    schedule: "@every 1m"
```

The scheduler is always active; there is no global `scheduler.enabled` switch.
Each task accepts only `enabled`, `schedule`, `retry_on_fail`, `retry_delay`,
and `timeout`. The default task timeout is `1h`. A timeout bounds a run, and
the persisted lock lease is twice that value with a 10-minute minimum. The
server and `--maintenance scheduler run` share the same lock, so a CLI run
cannot overlap a live task. A stale or interrupted run is retried without
being counted as a task failure. Built-in tasks marked non-skippable in the
task reference cannot be disabled.

## Database and Cache

The database stores runtime state such as owners, tokens, scheduler history,
and audit events. Operator configuration stays in `server.yml`, `server.d/`,
and `secrets.yml`; it is never stored in the database. SQLite is the default
and writes `{data_dir}/db/server.db`. Supported remote drivers are PostgreSQL,
MySQL/MariaDB, MSSQL, and libSQL/Turso; credentials belong in `secrets.yml`.

```yaml
db:
  driver: sqlite
  url: ""
  cache:
    path: "{data_dir}/db/cache.db"
    sync_interval: 30s
    max_age: 1h
  pool:
    max_open: 25
    max_idle: 5
    max_lifetime: 5m
    max_idle_time: 1m
cache:
  type: memory
  url: ""
  host: localhost
  port: 6379
  username: ""
  password: ""
  db: 0
  tls: false
  tls_skip_verify: true
  tls_ca: ""
  tls_cert: ""
  tls_key: ""
  pool_size: 10
  min_idle: 2
  timeout: 5s
  prefix: "airports:"
  ttl: 1h
```

The default cache is in-process memory and is cleared when the process stops.
Use Valkey or Redis when rate-limit and cache state needs to be shared across
instances. For TLS, configure the CA and client certificate/key file names
under `{config_dir}/ssl/` as required.

`db.cache` is separate from `server.cache`: it is the always-on
SQLite mirror for a remote libSQL/Turso primary and is absent for a local
SQLite primary. There is no `enabled` or `offline_mode` switch. The mirror
defaults to `{data_dir}/db/cache.db`; its directory and file are restricted to
`0700` and `0600`. It mirrors the standard schema except in-memory rate-limit
counters; `app_secrets` stays encrypted in the mirror. A mirror with no
successful initial sync is never served.

While the remote is reachable, reads use a recent mirror and writes go to the
remote before the mirror is refreshed; the remote remains authoritative. When
the remote fails, a complete mirror serves reads and writes. Each local write
and its replay journal entry commit in the same transaction. On reconnect, the
journal is replayed in sequence only when the remote row has not changed since
the local write; remote changes win conflicts. Once the journal is empty, the
mirror receives a full sync before the server resumes remote writes. Without a
usable mirror, the server remains in maintenance until the remote is available.

`DATABASE_URL`, `DATABASE_DRIVER`, `DB_*`, `CACHE_URL`, and `CACHE_*` seed
saved connections on first run only. `DATABASE_URL` wins over every `DB_*`
variable; `CACHE_URL` wins over every `CACHE_*` variable. When a URL conflicts
with separate values, the ignored variable names are reported once. A URL's
scheme selects its driver or cache type. `DB_TYPE` accepts SQLite, PostgreSQL,
MySQL/MariaDB, MSSQL, and libSQL/Turso names and aliases case-insensitively;
`DATABASE_DRIVER` is its deprecated alias. A SQLite file path or `file:` URL
can be inferred without `DB_TYPE`; a remote hostname or Unix socket requires
it. PostgreSQL and MySQL/MariaDB accept their documented Unix socket forms.
Without a URL or database settings, SQLite uses `{data_dir}/db/server.db`.
`DB_TOKEN` supplies the libSQL token and is saved in `secrets.yml`.

Without `CACHE_URL`, `CACHE_HOST` selects Valkey by default, and `CACHE_TYPE`
can select Valkey, Redis, memory, or none. `CACHE_PORT` defaults to `6379`,
and `CACHE_DB` defaults to `0`; `CACHE_PORT` is unused with a Unix socket such
as `CACHE_HOST=unix:///run/valkey/valkey.sock`. `CACHE_USER` and
`CACHE_PASSWORD` set ACL credentials, with the password saved in `secrets.yml`.
Later changes must be made in the configuration files; a different
environment value is ignored with a warning. `${NAME}` and `${NAME:-default}`
references written inside configuration strings are expanded on each load
and are not written back to disk.

## Backup and Restore

Backups are written under `{backup_dir}`. Retention settings live under
`backup.retention`; zero weekly/monthly/yearly values disable those
periodic copies. `max_total_size` accepts a percentage or an absolute size.
`backup.dir` resolves in this order: `--backup`, `BACKUP_DIR`, the configured
key, then the platform default. The backup password is a secret and belongs
in `secrets.yml`; `backup.encryption.enabled` is derived and read-only, true
when that password is set. Compliance mode is active when any standard is
enabled, and backups then require encryption.

```yaml
backup:
  retention:
    max_backups: 1
    keep_weekly: 0
    keep_monthly: 0
    keep_yearly: 0
    max_total_size: "10%"
restore:
  max_archive_size: 1G
  max_expanded_size: 4G
  max_files: 10000
  max_file_size: 512M
  max_ratio: 100
```

Old backups are removed only after the new backup passes its verification
checks. Restore limits bound compressed size, expanded size, file count,
individual file size, and expansion ratio. See [admin.md](./admin.md) for
backup, restore, retention, and recovery operations.

## Metrics

Metrics are internal operational endpoints. `metrics.prometheus.token`,
`metrics.grafana.token`, and `metrics.loki.token.pull` are generated into
`secrets.yml` when missing; the Loki pull token protects its delivery-status
endpoint. `metrics.loki.token.push`, `metrics.loki.username`, and
`metrics.loki.password` are credentials issued by the remote Loki service and
must be set by the operator. Keep authentication enabled on public networks;
`metrics.allow_unauthenticated` is intended only behind a firewall.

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
    url: ""
    debug: false
    tenant: ""
    username: ""
    password: ""
    environment: ""
    token:
      push: ""
      pull: ""
```

The Loki service endpoint returns delivery status only; it never returns log
lines or exposes the configured target and credentials. Outbound forwarding
uses a bounded asynchronous queue and batches up to 1,000 lines at one-second
intervals. It is disabled until `metrics.loki.enabled` and a valid push URL are
configured.

The service-specific endpoints are `/server/metrics/prometheus`,
`/server/metrics/grafana`, and `/server/metrics/loki`; root aliases such as
`/metrics` are controlled by `metrics.root.enabled`. See
[admin.md](./admin.md) for scraper setup and dashboard operations.

## Remote log delivery

Remote delivery is disabled by default. Local files remain the canonical log
record. Each enabled sink has its own bounded queue; queue pressure drops the
newest event and increments `airports_remote_log_dropped_events_total`.
Configured secrets are redacted before forwarding. Loki uses
`metrics.loki.url`, tenant and credentials. Remote syslog uses
`logs.syslog.address` and supports `udp`, `tcp`, and `tls`; TLS files are
filenames under `config_dir/ssl/`, and the client key must have mode `0600`.
The syslog facility accepts standard names such as `user` and `local0`.
`logs.syslog.forward_debug` and `metrics.loki.debug` independently control
debug forwarding to each sink.

```yaml
logs:
  syslog:
    enabled: false
    forward_debug: false
    address: ""
    transport: udp
    app_name: airports
    facility: user
    tls_verify_peer: true
    tls_ca_file: ""
    tls_client_cert_file: ""
    tls_client_key_file: ""
```

## Compliance Settings

All standards are disabled by default and are configured independently in
`compliance`. Enabling any standard activates encrypted-backup
enforcement and the applicable configured retention policy. The compliance
report summarizes settings and controls; it is not a certification or legal
determination.

```yaml
compliance:
  gdpr: false
  ccpa: false
  hipaa: false
  soc2: false
  pci_dss: false
  iso27001: false
  fedramp: false
  lgpd: false
  pipeda: false
  appi: false
  pdpa: false
```

The standards have different requirements and should only be enabled when the
operator has configured the corresponding controls. See [security.md](./security.md)
for the security model and `airports --maintenance compliance report` for the
effective configured requirements.

## Environment Variables

Environment variables use a closed list; a config key does not automatically
create an environment override. Every-start values override file values and
are never saved. Init-only values seed the files on the first run and are
ignored after that. A `${NAME}` reference inside a config value is the
documented exception and is resolved whenever configuration is loaded.

### Every-Start Variables

| Variable | Behavior |
|----------|----------|
| `NO_COLOR` | Disables ANSI color when set and non-empty |
| `TERM` | `dumb` disables color and terminal controls and forces CLI mode |
| `DOMAIN` | Highest-priority FQDN override |
| `HOSTNAME` | OS/container hostname fallback after `os.Hostname()`; not an operator override |
| `PORT` | Listener port; `--port` takes precedence, then `PORT`, then `server.port`, then the context default. Accepts one port or `{http},{https}` |
| `LISTEN` | Listener address; `--address` takes precedence, then `LISTEN`, then `server.address` |
| `MODE` | Selects `production` (`prod`), `development` (`dev`, `devel`), or explicit `debug` mode |
| `DEBUG` | Per-run debug flag; `--debug` wins, and `MODE=debug` defaults it on |
| `PID_FILE` | PID file path; precedence is `--pid`, `PID_FILE`, then platform default; not stored as a config key |
| `TZ` | Process timezone; defaults to `America/New_York` |
| `AIRPORTS_OUTPUT_COLOR` | `output.color` for each airports binary (`auto` or a truthy/falsy value); `--color=on` enables color only on a terminal |
| `AIRPORTS_OUTPUT_EMOJI` | `output.emoji` terminal setting for each airports binary |

`DEBUG` set to an empty string counts as unset. `MODE=debug DEBUG=false` selects
debug mode with debug endpoints disabled. Debug endpoints also require the
operator Bearer token; the debug flag never bypasses authentication or other
security checks.

### Directory Variables (Every Startup)

| Variable | Flag | Behavior |
|----------|------|----------|
| `CONFIG_DIR` | `--config` | Locates `server.yml`; there is no `config.dir` override |
| `DATA_DIR` | `--data` | Data directory |
| `LOG_DIR` | `--log` | Log directory |
| `DATABASE_DIR` | None | SQLite database directory; there is no config key |
| `BACKUP_DIR` | `--backup` | Backup directory |
| `CACHE_DIR` | `--cache` | Cache directory |

For directory settings with a config key, precedence is flag, environment,
config key, then platform default. `DATABASE_DIR` overrides the SQLite
directory (`{data_dir}/db` by default); a configured `db.url` takes precedence
over the default SQLite file path.

### Command-Scoped Variables

| Variable | Read by | Behavior |
|----------|---------|----------|
| `AIRPORTS_BACKUP_PASSWORD` | `--maintenance restore`, `--maintenance backup test` | Archive password; never logged |
| `AIRPORTS_BACKUP_PASSWORD_NEW` | `--maintenance restore` | New scheduled-backup password required by an encrypted restore; never logged |
| `AIRPORTS_UPDATE_ATTEMPT` | Re-executed update candidate only | Internal updater marker, not an operator setting |

### Init-Only Variables (First Run)

| Variable | Seeds |
|----------|-------|
| `APPLICATION_NAME`, `APPLICATION_TAGLINE` | `branding.title`, `branding.tagline` |
| `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_TOKEN` | Separate database settings when `DATABASE_URL` is unset; credentials go to `secrets.yml` |
| `DATABASE_DRIVER` | Deprecated alias for `DB_TYPE` |
| `DATABASE_URL` | Database connection; credential-bearing URLs are saved to `secrets.yml` |
| `CACHE_URL` | Cache connection; credential-bearing URLs are saved to `secrets.yml` |
| `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | Separate cache settings when `CACHE_URL` is unset; password goes to `secrets.yml` |
| `I2P_ENABLED` | `i2p.enabled` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_TLS` | SMTP connection settings under `notify.email.smtp_*` |
| `SMTP_PASSWORD` | `notify.email.smtp_password` in `secrets.yml` |
| `SMTP_FROM_NAME`, `SMTP_FROM_EMAIL` | `notify.email.from_name`, `.from_email` |

Init-only values have no effect after the first run; change the saved config
files instead. SMTP autodetection remains enabled when `SMTP_HOST` is unset.

## No `.env` Files

Configuration is `server.yml` + env vars + flags. `.env` files are **never** read, never created, and never required by any container or systemd unit. Docker Compose ships with hardcoded sane defaults — edit the compose file directly to change them.

## Boolean Parsing

Boolean values use `config.ParseBool` or `config.IsTruthy`, case-insensitively. Truthy values are `1`, `y`, `t`, `yes`, `true`, `on`, `ok`, `enable`, `enabled`, `yep`, `yup`, `yeah`, `aye`, `si`, `oui`, `da`, `hai`, `affirmative`, `accept`, `allow`, `grant`, `sure`, and `totally`. Falsy values are `0`, `n`, `f`, `no`, `false`, `off`, `disable`, `disabled`, `nope`, `nah`, `nay`, `nein`, `non`, `niet`, `iie`, `lie`, `negative`, `reject`, `block`, `revoke`, `deny`, `never`, and `noway`. Empty or unset values use the default. An invalid configuration value warns once and falls through to the next lower-priority layer; an invalid request value receives a validation error.

## Validation

The server validates the merged configuration on startup:

- Unknown keys in defined sections are ignored with one warning.
- Invalid settings are logged as warnings and fall back to the lower-priority value. A malformed non-empty `server.token` is preserved and does not stop startup; operator authentication fails closed and health reports `server_token_invalid`. To repair it, remove only that key from `secrets.yml` and restart to generate a replacement.
- Missing files referenced by paths cause an error with a clear message.

There is no separate configuration test command. Start the server with the intended configuration to validate it.
