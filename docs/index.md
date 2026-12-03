# Airports API

Welcome to the documentation for the **Airports API** — a single static Go binary serving 48,069 airports via REST, GraphQL, and a server-side rendered web UI.

## Quick links

- [Installation](installation.md) — Docker, binary, systemd
- [Configuration](configuration.md) — every setting
- [API reference](api.md) — REST + GraphQL endpoints
- [CLI reference](cli.md) — `airports` and `airports-cli`
- [Admin & operations](admin.md) — service lifecycle, backups, monitoring
- [Security model](security.md) — what's authenticated, what isn't, and why
- [External integrations](integrations.md) — GeoIP, Tor, I2P, MCP, ACME, SMTP
- [Airport maps](maps.md) — server-rendered coordinates and interactive map behavior
- [Progressive web app](pwa.md) — installation, updates, and offline behavior
- [Development](development.md) — contributing, build, test
- [Translating](translating.md) — add or update a language

## What you get

- 48,069 small, medium, and large airport records embedded in the binary at build time
- ICAO/IATA lookup, free-text search, nearby-by-radius, bounding-box, nearest-N
- GeoIP-based caller-location detection on the home page
- JSON / CSV / GeoJSON output
- REST under `/api/{api_version}/...`, GraphQL POST and read-only GET at `/api/{api_version}/server/graphql` (aliases at `/api/graphql`), OpenAPI at `/api/{api_version}/server/swagger`
- Server-side rendered web UI with dark / light / auto theme
- Public airport directory with paginated browsing, search, nearby results, and airport detail pages
- Tor hidden-service support (binary owns Tor entirely)
- Optional I2P eepsite support and remote MCP integration
- Accessible airport maps with static links when JavaScript or map tiles are unavailable
- Single static binary with embedded assets and dataset; Tor and I2P integrations use their local daemons when available

## Quick start

```bash
docker run --rm -d \
  --name airports \
  -p 172.17.0.1:64580:80 \
  -v ./volumes/config:/config:z \
  -v ./volumes/data:/data:z \
  ghcr.io/apimgr/airports:latest

curl -q -LSsf http://172.17.0.1:64580/api/v1/airports/KJFK
```

See [installation.md](installation.md) for binary installs and systemd integration.

## Repository

- Source: <https://github.com/apimgr/airports>
- Issues: <https://github.com/apimgr/airports/issues>
- License: MIT ([LICENSE.md](https://github.com/apimgr/airports/blob/main/LICENSE.md))
