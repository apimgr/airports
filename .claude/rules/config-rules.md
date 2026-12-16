# Configuration, Application Modes, Server Configuration Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

> Quick reference only: read the assigned AI.md PARTs completely before acting. AI.md is authoritative when this summary is incomplete or differs.

## CRITICAL - NEVER DO

- Put inline YAML comments — always on the line ABOVE the setting (SHA-pin annotations are the only exception)
- Use `strconv.ParseBool()` directly — always `config.ParseBool()` / `config.IsTruthy()` for every boolean source (env, config, CLI, API, form, query string)
- Fail startup on an invalid config value — warn once and use the next lower-priority value instead
- Let `--debug`/`DEBUG=true` bypass auth, TLS, CSRF, or any security check — debug affects verbosity/diagnostics ONLY, in every mode including production
- Expose `/debug/*`, pprof, or expvar endpoints unless `--debug`/`DEBUG=true` is explicitly set — otherwise 404
- Trust `X-Forwarded-*` headers from a peer not in `trusted_proxies` (private ranges + `additional` allow-list) — drop them and fall back to `r.Host`/`r.RemoteAddr`
- Rewrite `r.RemoteAddr` before the trust check runs — preserve the original TCP peer in context first; trust gates must evaluate it, not the rewritten client IP
- Re-select a random port after first run — once chosen (random or configured) it is persisted in `server.yml` and reused
- Bind privileged ports (<1024) without escalation, or run permanently as root without a documented IDEA.md exception
- Leak clearnet FQDN, clearnet email, or `Preferred-Languages` into any response served over a detected Tor (`.onion`) request

## CRITICAL - ALWAYS DO

- Validate every effective config value on load; on invalid input, log one warning and use the next lower-priority value — server must still start
- Accept the full truthy/falsy word set (yes/no, on/off, enable/disable, y/n, t/f, etc.), case-insensitive, via `config.ParseBool`/`config.IsTruthy`
- Resolve mode as `--mode` CLI > `MODE` env > `server.mode` in `server.yml` > default `production`; resolve debug as `--debug` CLI > `DEBUG` env (truthy) > `--mode debug`/`MODE=debug` default-on behavior > default `false`
- Treat a set-but-empty `DEBUG` as unset; a nonempty `DEBUG=false` or `--debug=false` overrides the debug-mode default, so `MODE=debug DEBUG=false` selects Debug mode with debug endpoints off.
- Treat `MODE=debug`/`--mode debug` as the distinct `debug` mode with diagnostics on by default; an explicitly set `DEBUG` env or `--debug` flag overrides the debug flag without changing the selected mode
- Keep the selected mode as one of `production`, `development`, or `debug`; debug mode behaves as development for application defaults, while the separate debug flag controls diagnostics and security checks stay enforced.
- Keep debug endpoints (`/debug/pprof/*`, `/debug/vars`, `/debug/config`, `/debug/routes`, `/debug/cache`, `/debug/db`, `/debug/scheduler`, `/debug/memory`, `/debug/goroutines`) gated strictly behind the debug flag, never behind `development` mode alone
- Sanitize any config dumped via `/debug/config` (redact secrets)
- Resolve FQDN/proto/port/baseurl in reverse-proxy-preferred order, honoring proxy headers only from trusted peers; Tor requests are priority-0 and bypass the trust gate entirely
- Keep operator configuration in `server.yml`, byte-sorted `server.d/` drop-ins, and `secrets.yml`; `server.yml` may hold any setting, the server never splits settings or creates drop-ins, and the database holds resource state rather than operator-editable configuration
- Merge defaults < `server.yml` < ordered `server.d/*.yml`/`*.yaml` < `secrets.yml` < every-start environment < CLI flags; maps merge recursively and lists replace as a whole
- Keep only process identity and address under `server`; use canonical top-level sections such as `db`, `cache`, `log`, `limit`, `notify`, `page`, `token`, and `proxy`
- Migrate legacy `yaml.d/` by renaming it to `server.d/` when possible; if both exist, use `server.d/` and warn once, and on a read-only mount continue reading `yaml.d/`
- Migrate legacy keys in place in the source file after making a byte-for-byte `.bak`; never move a non-secret setting between files
- Write each server-changed setting to the file that supplies its effective value, preserving other keys, order, and comments; replace atomically with mode `0600` and refuse writes when that source is read-only
- Move operator-set credentials to `secrets.yml` first, then back up and remove them from the source file; never leave plaintext credentials in `server.yml` or a drop-in
- Enter maintenance mode (read-only, 503 writes) only for the two truly critical errors (DB connection failure, cannot write files); self-heal continuously and auto-recover
- Resolve `contact.*` role emails/webhooks through their documented fallback chains (security→admin, abuse→general→admin, general→admin)
- Sign every outbound webhook POST with `X-Webhook-Signature`/`X-Webhook-Timestamp`/`X-Webhook-ID`/`X-Webhook-Event`
- Treat configured trusted-proxy listen addresses as trusted only when they are in the same IPv4 `/24` or IPv6 `/64`; do not broaden trust to the entire private range by inference.
- Use SafePath validation with lowercase `[a-z0-9_-]` for configured path/base identifiers; use SafeResourcePath for filenames that preserve case and dots, with traversal and containment checks.
- Never put secrets, contact details, ciphertext, or full security report bodies in webhook payloads; security webhooks receive summaries only.
- Give every scheduler task exactly `enabled`, `schedule`, `retry_on_fail`, `retry_delay`, and `timeout`; `timeout` defaults to `1h`, limits the run, and determines a lease of twice the timeout with a 10-minute minimum (PART 18).
- Persist scheduler locks atomically; a live lock prevents a second server or CLI run, while a stale run is marked `interrupted` and retried without incrementing failures.

- Before the first `server.yml` read or child-process start, enforce `0700` directories/`0600` files recursively on the private config/data trees, including `tor/site`; repair wrong permissions and reject symlinks.
- Read the `DATABASE_DIR` runtime override on every startup and use it for the SQLite database directory.

## Key Rules Summary

| Area | Rule |
|------|------|
| Config files/location | `server.yml`, ordered `server.d/` drop-ins, and `secrets.yml` (never `.yaml`); root `/etc/{internal_org}/{internal_name}/`, user `~/.config/{internal_org}/{internal_name}/`; auto-migrate legacy `server.yaml` → `server.yml` on startup |
| Env var classes | Every-start variables include `NO_COLOR`, `TERM`, `DOMAIN`, `PORT`, `LISTEN`, `MODE`, `DEBUG`, `PID_FILE`, `TZ`, output settings, and directory variables (`CONFIG_DIR`, `DATA_DIR`, `LOG_DIR`, `DATABASE_DIR`, `BACKUP_DIR`, `CACHE_DIR`); init-only variables include `APPLICATION_*`, database seeds (`DB_*`, `DATABASE_URL`, deprecated `DATABASE_DRIVER`), cache seeds (`CACHE_*`), `I2P_ENABLED`, and `SMTP_*`; `DATABASE_DIR` is every-start; backup passwords are command-scoped |
| Port default | Random unused port 64000-64999 on first run, then persisted; port 80/443 auto-enable Let's Encrypt/SSL; port 0 = OS-assigned |
| Six operational states | Production, Production+Debug, Development, Development+Debug, Debug with diagnostics off, Debug with diagnostics on — see AI.md PART 6 behavior tables |
| Config precedence | `--mode` > `MODE` > `server.mode` > default; `--debug` > `DEBUG` > debug-mode default > false; general configuration follows the file/environment/flag order above |
| Config validation | Missing, null, empty, and invalid layer values fall through to the next lower layer; warn once and continue startup |
| Setting writes | Persist only the changed key to its supplying file; preserve comments/order and replace atomically with mode `0600`; do not fall back to another file when unwritable |
| Legacy keys | Migrate or remove keys in place after a byte-for-byte `.bak`; retain unresolved conflicts and report degraded migration health |
| Secrets | Credentials live only in `secrets.yml`; hand off source-file credentials after writing them there and backing up the source |
| SafePath | Configured path/base identifiers: lowercase `[a-z0-9_-]`; resource filenames may include case and dots, with traversal/containment checks |
| Base URL | `baseurl` resolved: `X-Forwarded-Prefix` > `X-Forwarded-Path` > `X-Script-Name` > config/CLI `server.baseurl`/`--baseurl` > default `/` |
| Trusted proxies | Private ranges + loopback + link-local always trusted; `proxy.additional` adds public IP/CIDR/DNS; ungated direct deployments should leave `additional: []` |
| Trusted proxy subnet | Configured proxy listen address must be in the same IPv4 `/24` or IPv6 `/64` |
| Tor handling | `tor.onion_address` match = priority-0 Tor request; proto forced `http://`, port stripped, no clearnet leakage, no `Preferred-Languages` |
| Rate limiting | Weighted two-window counters in `server.db` by default or the configured external cache; per-IP or per-token identity, process-local empty counters when external cache is unavailable; defaults: read 120/min, write 10/min, health 120/min, global burst 240/min; `429` + `Retry-After` header |
| Contact roles | `contact.{admin,security,abuse,general}.email` + role webhooks; canonical keys only, no aliases |
| Security webhooks | Summary-only event payloads; ciphertext and contact details go only by email to the explicit security email |
| Cache config | `cache.type`: none/memory (default)/valkey/redis; `url` takes precedence over host/port/password fields |
| Privacy/consent | GDPR/CCPA cookie banner config under `privacy.*`; non-essential categories stay off until the visitor consents; essential cookies always on; policy version defaults to `1` and is recorded in consent audit events |
| Request limits | `limit.{max_body_size,read_timeout,write_timeout,idle_timeout}`; defaults 10MB/30s/30s/120s |
| Scheduler task keys | Exactly `enabled`, `schedule`, `retry_on_fail`, `retry_delay`, and `timeout`; default timeout `1h`, lock lease twice timeout with a 10-minute minimum |

For complete details, see AI.md PART 5, PART 6, PART 12.
