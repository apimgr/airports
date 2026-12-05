# External Integrations

The Airports server is designed to run with **no required external dependencies** beyond a TCP socket. External data and services may be unavailable without preventing the core server from starting.

## GeoIP — ip-location-db

| Item | Value |
|------|-------|
| Provider | [ip-location-db](https://github.com/sapics/ip-location-db) (GitHub Release assets) |
| Files | `origin-asn.mmdb`, `user-country.mmdb`, `dbip-city-ipv4.mmdb`, `dbip-city-ipv6.mmdb` |
| License | PDDL (ASN and country); CC BY 4.0 (city) |
| Format | MaxMind MMDB binary |
| Update cadence | Weekly, Sunday at 03:00 local time |
| Storage | `{data_dir}/security/geoip/` |
| Required? | GeoIP is always active as a risk signal; missing databases fail open and do not block startup or requests |

All four databases download from GitHub Releases. The server validates each
MMDB's source-specific metadata and a known public address lookup, then installs
each valid file atomically. It does not use upstream `.sha256` sidecars because
their published values are known to be incorrect. Each database has its own
`{data_dir}/security/geoip/{database}.last_updated` marker; a database older
than 21 days remains in use and reports degraded health. Updates run Sunday at
03:00 local time.

GeoIP provides request country policy, geographic content restrictions,
risk signals, health reporting, and caller-location features. Country and ASN
signals may inform policy and risk controls but never replace authentication.
The city data source requires the visible DB-IP attribution on `/server/about`:
[IP Geolocation by DB-IP](https://db-ip.com/).

GeoIP failure never blocks a request; private and internal addresses are not
looked up. There is no `server.geoip.enabled` setting. The scheduler task only
controls database refreshes, not lookup or policy behavior.

## Blocklists and vulnerability data

Blocklists fail open and never prevent startup. The built-in FireHOL level 1
IP list is active when `server.security.blocklists.enabled` is true; operators
can add HTTPS IP or domain lists through `extra_sources`. Sources download on
startup when no usable copy exists, even when scheduled refresh is disabled;
then they refresh daily by default. Each source has its own freshness marker
and health check; after 72
hours without a successful refresh it reports degraded health. A stale or
failed source leaves its last good copy active; entries overlapping private,
loopback, link-local, or trusted ranges are ignored. Downloads are capped at
64 MiB transferred and 256 MiB expanded.

The daily `cve_update` task fetches NVD CVE records into
`{data_dir}/security/cve/nvd.json`, using a full initial download and
incremental updates thereafter. Failures preserve the prior data and degrade
the `cve_nvd` health check without stopping the server. The Trivy OCI database
is optional (`data.trivy.enabled`, off by default); when enabled, it is pulled
from `data.trivy.source` and stored under
`{data_dir}/security/cve/trivy/`. It has its own `trivy_db` health check.

## Airport Dataset — embedded

The 48,069 small, medium, and large airport records are baked into the binary at compile time from the [OurAirports](https://ourairports.com/data/) public dataset. The snapshot is commit `a9426f7711df70678dfb745ceaa3d8891bf98328`, retrieved 2026-11-27. Timezone identifiers are joined by airport ident from [mwgg/Airports](https://github.com/mwgg/Airports), commit `a89e4e0dda9d9878337e2da190ebe1ef1d6af705`, retrieved 2026-11-27; unmatched records omit timezone. There is **no runtime fetch** of airport data. Updating the dataset requires rebuilding the binary and shipping a new release. See the [project license](https://github.com/apimgr/airports/blob/main/LICENSE.md) for source terms and changes.

## TLS Certificates — Let's Encrypt (optional)

| Item | Value |
|------|-------|
| Provider | Let's Encrypt via ACME v2 |
| Challenge types | HTTP-01 (default), TLS-ALPN-01, DNS-01 |
| Endpoint | `https://acme-v02.api.letsencrypt.org/directory` |
| Storage | `{config_dir}/ssl/letsencrypt/{fqdn}/` |
| Renewal | Automatic daily check; renew when 30 days or fewer remain |
| Required? | No — operator may supply their own cert/key, or use HTTP-only |

Enable in `server.yml`:

```yaml
server:
  ssl:
    enabled: true
    letsencrypt:
      enabled: true
      email: ops@example.com
      domains: [airports.example.com]
      challenge: http-01
```

## Tor — Hidden Service (required, auto-detected)

The binary owns Tor entirely — it generates `torrc`, manages hidden-service keys, and starts/stops the Tor process. The onion service points to a dedicated `127.0.0.1` backend listener, separate from clearnet HTTP. Tor sends each request's circuit token in a required HAProxy PROXY-protocol header; the server uses this trusted metadata to identify Tor traffic and count `tor_requests_total`. A `.onion` Host header alone never establishes Tor identity.

| Item | Value |
|------|-------|
| Binary | `tor` (Alpine package; bundled in Docker image) |
| Config | `{config_dir}/tor/torrc` (generated by server binary) |
| Keys | `{data_dir}/tor/site/hs_ed25519_*` (perms 0600) |
| Hostname | `{data_dir}/tor/site/hostname` (the `.onion` address) |
| Backend | Dedicated loopback listener with required PROXY v1 circuit-ID metadata |
| Enablement | Starts whenever the `tor` binary is found; there is no enable/disable setting |

If Tor fails to start the server continues without it; the warning is logged.

## I2P — Eepsite (optional)

I2P is opt-in on bare metal and in a VM, and enabled by default in an
application container. The server manages the eepsite lifecycle through its
configured provider and exposes its status through `/server/healthz`. The I2P address is
available on the help page while the eepsite is enabled and running. I2P
requests use HTTP over the overlay and do not receive TLS redirects or HSTS.

Configuration is available through `server.i2p` in
`{config_dir}/yaml.d/i2p.yml`
drop-in and the `--i2p` option. `I2P_ENABLED` seeds `server.i2p.enabled` only
when the configuration is first created; `--i2p` applies at every start. The
server uses `{config_dir}/i2p/` for generated provider configuration and
`{data_dir}/i2p/` for runtime data and destination keys.

## Model Context Protocol (MCP)

The server exposes remote Streamable HTTP MCP at
`/api/{api_version}/server/mcp`, with aliases `/api/mcp` and `/mcp`. MCP
requests reuse API Bearer authentication and require a linked owner token
created for that client. Never use the primary owner token or the operator
token (`server.token`). Cookies are ignored and MCP has no separate token type
or scope. The REST data API remains public. The live tool list and client setup
instructions are available at `/server/help/mcp`.

## Public discovery and reporting

The server publishes `/.well-known/llms.txt` (also `/llms.txt`),
`/.well-known/security.txt`, and `/.well-known/pgp-key.asc` while an OpenPGP
keypair exists. Both the public key route and security.txt Encryption line
follow keypair presence automatically; no publication setting is required.
Security reports can be submitted through the
security page; the emailed one-shot status link opens
`/server/security/report/{tracking_id}`. Swagger and GraphQL explorers are
available from the server help page.

`GET /api/autodiscover` returns the standard `{"ok":true,"data":{...}}`
envelope. Its `data` includes the project name and version, the current API
version, CLI binary versions and checksums, and public origins for
`airports-cli` and other programmatic clients. The CLI uses it to verify each
candidate server URL and accepts only a document whose `data.name` is
`airports`. Tor and I2P addresses appear only when that overlay is enabled and
its `server.tor.expose` or `server.i2p.expose` setting is true.

## SMTP — Outbound Email (optional)

Used for operator notifications (e.g., backup failure alerts) and delivery of public contact-form submissions. Auto-detected when SMTP config is present.

```yaml
server:
  notifications:
    email:
      smtp:
        host: smtp.example.com
        port: 587
        username: user@example.com
        tls: auto
      from:
        email: airports@example.com
```

Store `server.notifications.email.smtp.password` in `secrets.yml`. SMTP
settings may also use the documented `SMTP_*` environment variables.

This project has no login accounts, so transactional email (signup, password reset) does not exist. Anonymous owner identities are managed with owner tokens and do not use email login.

## Outbound Webhooks

Webhook destinations are configured per notification role under
`server.contact.{admin,security,abuse,general}.webhooks`; an empty role-specific
transport follows the same fallback order as its email recipient. Supported
adapters are `telegram`, `discord`, `slack`, `mattermost`, `pushover`, `gotify`,
and `generic`. The `generic` adapter sends JSON containing the role, event,
subject, body, severity, timestamp, project name/version, app URL, and an
optional tracking ID. Destination URLs and signing secrets are private config
and are redacted from debug output. See [configuration.md](./configuration.md)
for destination examples.

Every delivery includes `X-Webhook-Signature` (`sha256=<hex HMAC-SHA256>` over
the exact request body), `X-Webhook-Timestamp` (Unix seconds),
`X-Webhook-ID` (UUID v7 idempotency key), `X-Webhook-Event`, and a project
`User-Agent`. The per-destination signing secret is generated when needed and
stored in `secrets.yml` with mode `0600`; it is never returned by an API or
printed. Receivers should compare signatures in constant time and reject
timestamps more than five minutes from their current time.

Non-2xx responses are retried with increasing delays of 1 minute, 5 minutes,
15 minutes, 1 hour, 6 hours, and 24 hours. Retries preserve the webhook ID so
receivers can deduplicate them. After the final failure, the server logs
`notify.webhook_failed` with rate limiting.

## Self-Update — GitHub Releases

Manual `airports --update check|yes` checks GitHub Releases for the configured
channel; `yes` downloads the matching `{os}/{arch}` binary, verifies its
SHA-256 checksum, and replaces the executable. The built-in daily `update_check`
task also checks releases. With `auto_install: true`, a server started as root
stages an eligible update and exits with code 75 so its supervisor can restart
it and install the verified binary. Other installations notify the admins and
wait for an explicit restart. Channels are `stable`, `beta`, and `devel`;
`daily`, `rolling`, `dev`, and `development` are aliases for `devel`. The
`devel` channel compares release publication time with the running binary's
embedded build epoch and ignores `defer_days`.

```yaml
server:
  update:
    branch: stable
    auto_install: false
    defer_days: 0
```

Disabled inside Docker — the user is instructed to `docker pull` instead.

## Reverse Proxy — Auto-detected

The server auto-detects when it is behind a reverse proxy via `X-Forwarded-Proto`, `X-Forwarded-Host`, and `X-Forwarded-For` headers and adapts:

- `DOMAIN` (no manual `server.yml` entry needed)
- Scheme (`http` vs `https`)
- Remote IP (uses the leftmost public address from `X-Forwarded-For`)

Works out of the box with nginx, Caddy, Traefik, HAProxy, and Cloudflare.

## Container Runtime — Docker / Podman

The image runs unprivileged. Two volumes mount the entire runtime state:

```yaml
volumes:
  - ./volumes/config:/config:z
  - ./volumes/data:/data:z
```

Compatible with Docker, Podman, containerd, and any OCI-compliant runtime.

## What the Server Does NOT Integrate With

- **No OAuth / OIDC / SAML** — no login accounts exist.
- **No external database server required** — embedded SQLite for operational state.
- **External cache is optional** — in-process memory is the default; Redis or Valkey can be configured for shared cache and rate-limit state.
- **No external scheduler** — built-in cron (do not deploy cron jobs or systemd timers outside the application).
- **No mandatory telemetry or phone-home** — optional consent-gated analytics
  may load in visitors' browsers. Server outbound requests include GeoIP
  refresh, configured blocklist downloads, NVD updates, optional Trivy database
  pulls, ACME (if enabled), and self-update requests when invoked.
