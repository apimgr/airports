# Airports API Documentation

Complete API reference for the Airports API Server.

## Base URLs

- **Production**: `https://YOUR_SERVER`
- **Development**: `http://localhost:PORT`
- **API Base**: `/api/{api_version}` (the version segment is configurable via `server.api_version`; `v1` is the default)

Versioned routes are canonical. The operational aliases `/api/swagger`,
`/api/graphql`, `/api/healthz`, `/api/metrics[/{service}]`, `/api/mcp`, and
`/mcp` use the current API version's same handlers directly; they do not
redirect. `/api/autodiscover` is unversioned by design. Debug endpoints exist
only under `/debug/*` and are not part of the API surface.
Data-shaped resource routes remain versioned. The optional root `/healthz`
alias is disabled unless `server.healthz.root.enabled` is true.

## Interactive Documentation

- **Swagger UI**: `/server/docs/swagger`
- **GraphiQL**: `/server/docs/graphql`

## Homepage data

`GET /api/{api_version}/homepage` returns the localized homepage content in the
standard success envelope. The `data` object contains `title`, `description`,
`actions`, and ordered `sections`; `actions` is an array even when empty. The
optional `badge`, `lead_component`, and `stats` describe the lead block and real
deployment facts. At most two actions are allowed, and only the first may be
primary.

Each section contains exactly one of `items`, `commands`, or `component`. Item
and command sections require a title; component sections may omit it. A
component name must appear in `IDEA.md` under `### UI components`. Item and
section IDs are stable lowercase slugs; item URLs are optional, and supplied
links are same-origin absolute paths or HTTPS URLs. The homepage renders the
airport search form in its lead, followed by the Explore links and the public
API endpoint component.

## Browser reporting

Browsers submit CSP, network error, and default reports to
`POST /api/{api_version}/server/reports/{name}` using the `csp`, `nel`, or
`default` name. The `csp` route accepts `application/csp-report`; `nel` and
`default` accept `application/reports+json`. The routes require no
authentication and return `204 No Content` without echoing report data. See
[Security](security.md) for the report privacy behavior and headers.

Both per-IP ceilings apply simultaneously to every report type: 60 attempts in
60 seconds and 10 attempts in 10 seconds by default. Accepted and rejected
attempts both count toward both windows and the global request ceiling. A
limited request returns `429 Too Many Requests` with `Retry-After`; an
unsupported media type returns `415 Unsupported Media Type`. Malformed report
bodies with a supported media type are silently discarded with `204`.

## Public web pages

- **Airport directory**: `GET /airports` renders a server-side paginated directory; use `?page=N` to move between pages.
- **Search**: `GET /airports/search?q=...&page=...&limit=...`; the server renders
  paginated results and preserves query parameters in page links.
- **Nearby airports**: `GET /airports/nearby?lat=...&lon=...`
- **Airport details**: `GET /airports/{ident}`
- **Statistics**: `GET /stats`
- **GeoIP lookup**: `GET /geoip`
- **Server pages**: `GET /server/about`, `/server/help`, `/server/help/mcp`, `/server/healthz`, `/server/privacy`, `/server/preferences`, `/server/preferences/sync`, `/server/preferences/tokens`, `/server/dpo`, `/server/terms`, `/server/contact`, `/server/security`, `/server/security/policy`, `/server/security/thanks`, `/server/security/report/{tracking_id}`, `/server/docs/swagger`, and `/server/docs/graphql`
- **Security report status**: `/server/security/report/{tracking_id}` is a one-time emailed link; it shows triage status only and has no API mirror.

These pages use the same airport data as the API and remain usable without JavaScript.

## Discovery and Syndication

The public frontend also serves `GET /sitemap.xml`, `GET /feed.xml` (Atom
1.0), and `GET /rss.xml` (RSS 2.0). Airports has no public user-created
content, so both feeds are valid and currently contain zero entries. URLs are
absolute for the current request hostname; feed responses support `ETag`,
`Last-Modified`, and conditional requests.

## Authentication

Public airport-data and informational reads require no authentication. Owner-token management, MCP, and metrics use the credential requirements described below. There are no login accounts or admin panel. See [security.md](./security.md) for the full security model.

## `.txt` / Plain-Text Support

JSON API routes support a plain-text representation through content negotiation when the route has a text serializer. Request it with `Accept: text/plain`. The routes with an explicit `.txt` alias are:

`/api/{api_version}/airports/{ident}.txt`, `/api/{api_version}/airports/search.txt`, `/api/{api_version}/airports/nearby.txt`, `/api/{api_version}/countries.txt`, `/api/{api_version}/stats.txt`, `/api/{api_version}/geoip.txt`, `/api/{api_version}/geoip/{ip}.txt`, and `/api/{api_version}/server/healthz.txt`. Other routes do not have a `.txt` path alias; whether they can return text depends on their route serializer.

---

## Response Envelope

All JSON API responses use the canonical envelope:

**Single item:**
```json
{
  "ok": true,
  "data": { }
}
```

**Paginated list:**
```json
{
  "ok": true,
  "data": [ ],
  "pagination": {
    "page": 1,
    "limit": 50,
    "total": 48069,
    "pages": 962
  }
}
```

**Error:**
```json
{
  "ok": false,
  "error": "CODE",
  "message": "Human readable message"
}
```

---

## Airport Endpoints

Airport records include an immutable UUIDv7 `id`, derived stably from the pinned OurAirports source record. The embedded source join key and provenance `source` field are not part of API responses. Records include the OurAirports facility `type` (`small_airport`, `medium_airport`, or `large_airport`). The `tz` field is optional and omitted when the timezone mapping has no matching identifier.

### Get All Airports

```http
GET /api/{api_version}/airports
```

**Query Parameters:**
- `limit` (int, optional) - Results per page (default: 250, max: 1000)
- `page` (int, optional) - Page number, 1-indexed (default: 1)

**Response:**
```json
{
  "ok": true,
  "data": [
    {
      "id": "01a21a4d-4000-76ad-8874-ae2b0b8d0b9d",
      "icao": "KJFK",
      "iata": "JFK",
      "name": "John F Kennedy International Airport",
      "city": "New York",
      "state": "New York",
      "country": "US",
      "type": "large_airport",
      "elevation": 13,
      "lat": 40.63980103,
      "lon": -73.77890015,
      "tz": "America/New_York"
    }
  ],
  "pagination": {
    "page": 1,
    "limit": 250,
    "total": 48069,
    "pages": 193
  }
}
```

The CSV export columns are `id,icao,iata,name,city,state,country,elevation,lat,lon,tz,type`; `tz` is blank when unavailable. GeoJSON uses the airport UUID as each feature's `id`, uses `properties.type`, and includes `properties.timezone` only when a timezone is available.

### Get Airport by Code

```http
GET /api/{api_version}/airports/{ident}
GET /api/{api_version}/airports/{ident}.txt
```

**Parameters:**
- `ident` - ICAO or IATA code (e.g., "KJFK" or "JFK")

**Response:**
```json
{
  "ok": true,
  "data": {
    "id": "01a21a4d-4000-76ad-8874-ae2b0b8d0b9d",
    "icao": "KJFK",
    "iata": "JFK",
    "name": "John F Kennedy International Airport",
    "city": "New York",
    "state": "New York",
    "country": "US",
    "type": "large_airport",
    "elevation": 13,
    "lat": 40.63980103,
    "lon": -73.77890015,
    "tz": "America/New_York"
  }
}
```

### Search Airports

```http
GET /api/{api_version}/airports/search
```

**Query Parameters:**
- `q` (string) - Search query (name, city, code)
- `limit` (int, optional) - Max results (default: 50, max: 1000)
- `page` (int, optional) - Page number, 1-indexed (default: 1)

**Response:**
```json
{
  "ok": true,
  "data": [ ],
  "pagination": {
    "page": 1,
    "limit": 50,
    "total": 156,
    "pages": 4
  }
}
```

### Find Nearby Airports

```http
GET /api/{api_version}/airports/nearby
```

**Query Parameters:**
- `lat` (float, required) - Latitude
- `lon` (float, required) - Longitude
- `radius` (float, optional) - Search radius (default: 50, max: 500)
- `limit` (int, optional) - Max results (default: 20)
- `units` (string, optional) - `imperial` (default) or `metric`

The default radius is 50 miles. Use `units=metric` to interpret the radius in kilometers.

**Response:**
```json
{
  "ok": true,
  "data": {
    "data": [
      {
        "icao": "KJFK",
        "iata": "JFK",
        "name": "John F Kennedy International Airport",
        "distance": 15.2
      }
    ],
    "center": { "lat": 40.6398, "lon": -73.7789 },
    "radius": 50,
    "radius_unit": "mi",
    "units": "imperial",
    "count": 12
  }
}
```

### Bounding Box Search

```http
GET /api/{api_version}/airports/within
```

**Query Parameters:**
- `minLat` (float, required) - Minimum latitude
- `maxLat` (float, required) - Maximum latitude
- `minLon` (float, required) - Minimum longitude
- `maxLon` (float, required) - Maximum longitude

**Response:**
```json
{
  "ok": true,
  "data": {
    "data": [ ],
    "count": 45
  }
}
```

### Autocomplete

```http
GET /api/{api_version}/airports/autocomplete
```

**Query Parameters:**
- `q` (string, required) - Search query (min 2 chars)
- `limit` (int, optional) - Max suggestions (default: 10, max: 50)

**Response:**
```json
{
  "ok": true,
  "data": {
    "suggestions": [ ],
    "query": "JFK"
  }
}
```

---

## Countries and States

### List Countries

```http
GET /api/{api_version}/countries
GET /api/{api_version}/countries.txt
```

**Response:**
```json
{
  "ok": true,
  "data": {
    "US": 5234,
    "CA": 890
  }
}
```

### List States in a Country

```http
GET /api/{api_version}/states/{country}
```

**Parameters:**
- `country` - Country code (e.g., "US")

**Response:**
```json
{
  "ok": true,
  "data": {
    "New York": 234,
    "California": 745
  }
}
```

---

## Statistics

```http
GET /api/{api_version}/stats
GET /api/{api_version}/stats.txt
```

**Response:**
```json
{
  "ok": true,
  "data": {
    "total_airports": 48069,
    "countries": 239,
    "with_iata": 8800,
    "with_icao": 48069
  }
}
```

---

## Export Endpoints

These export the full database and are JSON/CSV/GeoJSON only — there is no `.csv`/`.geojson` variant of `search` or any other query endpoint.

### Export as JSON

```http
GET /api/{api_version}/airports.json
```

### Export as CSV

```http
GET /api/{api_version}/airports.csv
```

### Export as GeoJSON

```http
GET /api/{api_version}/airports.geojson
```

---

## GeoIP Endpoints

### Lookup Current IP

```http
GET /api/{api_version}/geoip
GET /api/{api_version}/geoip.txt
```

**Response:**
```json
{
  "ok": true,
  "data": {
    "country": "US",
    "city": "Mountain View",
    "latitude": 37.386,
    "longitude": -122.0838
  }
}
```

### Lookup Specific IP

```http
GET /api/{api_version}/geoip/{ip}
GET /api/{api_version}/geoip/{ip}.txt
```

**Parameters:**
- `ip` - IPv4 or IPv6 address

### Find Nearby Airports (IP-based)

```http
GET /api/{api_version}/geoip/airports/nearby
```

---

## Health Endpoints

The JSON response reports Tor as an object with `enabled`, `running`, `status`, and `hostname`. I2P also includes `state` (the provider lifecycle) and `provider`. For example, an opted-out I2P network reports `enabled: false`, `status: "disabled"`, `state: "disabled"`, and `provider: "none"`; an enabled configuration with no installed provider reports `enabled: false`, `status: "disabled"`, `state: "no_provider"`, and `provider: "none"`. The `checks.i2p` key is omitted in both cases.

When the external rate-limit cache is unavailable, the health status remains
`ok` while `features.cache.fallback` is `true`; counters continue from the
latest database snapshot in memory and flush back to the database every 30
seconds and on shutdown. The field is `false` when the external cache is
available or not configured.

### Server Health (root/versioned alias)

```http
GET /healthz
GET /server/healthz
GET /api/healthz
GET /api/{api_version}/server/healthz
GET /api/{api_version}/server/healthz.txt
```

All listed paths serve the health handler. The `/healthz` root alias is optional and only exists when configured. Frontend routes return HTML to browsers and human-readable plain text to CLI clients or on `Accept: text/plain`. API routes return JSON by default; `.txt`, `Accept: text/plain`, or a non-interactive API client receives machine-readable dot-notation text with compact values.

When `status` is `degraded`, `degraded_reasons` lists safe reason codes. `config_conflict` means two legacy DNS provider aliases had different values and were preserved without choosing either; the conflicting key names appear in the server log.

---

## Settings

```http
GET /api/{api_version}/settings
```

Read-only, no auth required. Returns a safe subset of server configuration (theme, CORS origins, metrics enabled) — never credentials or internal topology.

---

## Server Info Endpoints

Mirrors of the public `/server/*` frontend pages, JSON/versioned under the API tree:

```http
GET /api/{api_version}/server/healthz
GET /api/{api_version}/server/about
GET /api/{api_version}/server/help
GET /api/{api_version}/server/privacy
GET /api/{api_version}/server/preferences
POST /api/{api_version}/server/preferences
GET /api/{api_version}/server/preferences/sync
GET /api/{api_version}/server/preferences/sync/import
GET /api/{api_version}/server/dpo
GET /api/{api_version}/server/terms
GET /api/{api_version}/server/contact
POST /api/{api_version}/server/contact
GET /api/{api_version}/server/preferences/tokens
POST /api/{api_version}/server/preferences/tokens/primary
POST /api/{api_version}/server/preferences/tokens/primary/reveal
POST /api/{api_version}/server/preferences/tokens/primary/rotate
DELETE /api/{api_version}/server/preferences/tokens/primary
POST /api/{api_version}/server/preferences/tokens
POST /api/{api_version}/server/preferences/tokens/{token_id}/reveal
POST /api/{api_version}/server/preferences/tokens/{token_id}/rotate
PATCH /api/{api_version}/server/preferences/tokens/{token_id}
DELETE /api/{api_version}/server/preferences/tokens/{token_id}
GET /api/{api_version}/server/help/mcp
GET /api/{api_version}/server/security
GET /api/{api_version}/server/security/policy
GET /api/{api_version}/server/security/thanks
GET /api/{api_version}/server/swagger
POST /api/{api_version}/server/graphql
GET /api/{api_version}/server/graphql?query=...
```

`/api/{api_version}/server/auth/check` requires an operator or owner Bearer token
and reports only its kind (`operator` or `owner`). It never returns the token.

The About, Help, Terms, and MCP help endpoints return JSON objects with their
documented `title`/`content`/`format` fields (Help also returns `pages`; MCP
help returns `enabled`, `url`, `aliases`, `auth`, `tools`, and `project`). The
security status page has no API mirror. Language and theme preferences are
available on `/server/preferences` and mirrored by the four preference
routes above. The sync response includes the effective theme, language and
app-specific preference map, a shareable import URL, and an unpadded base64url
code. Imports accept direct query values or a pasted URL/query/code and return
`applied` and `ignored` parameter arrays. Consent and credential cookies are
never exported or imported. Owner tokens have a separate page at
`/server/preferences/tokens` and the versioned API routes listed above. Token
management accepts a primary owner Bearer token only; token issuance needs no
token and returns the newly issued primary token once. Linked tokens cannot
manage tokens. Browser create, reveal, and rotate actions use POST/303 plus a
one-use card-selection cookie; the following page load reveals only that
token, disables caching, and clears the cookie. Reloads return to masked values.
Token IDs in JSON, page links, and token-management paths are UUID v7 values; an
older SQLite database with integer token keys preserves those keys internally
and maps requests to migrated `public_id` UUID values.
The API equivalents return the raw token in the JSON response body without a
redirect.

Primary tokens have `global` scope. Linked tokens accept `read` (GET, HEAD, and
OPTIONS) or `read-write` scope; the default is `read-write`. A linked token with
insufficient scope gets `403` and
`WWW-Authenticate: Bearer error="insufficient_scope"`. Scope is fixed when a
linked token is created. The linked-token API accepts
`{"name":"ci","scope":"read","expires":"never"}` or
`{"name":"ci","scope":"read-write","expires_on":"2027-01-31"}`.
`expires` accepts `never`, `7d`, `30d`, `90d`, or `1y`; it cannot be sent with
`expires_on`. A date is UTC and remains valid through that day, expiring at
midnight at the start of the following UTC day.

The token list returns a masked primary object, a `linked` array, and
`max_linked`. Linked-token create, reveal, and rotate responses include the
masked token metadata plus the raw value in `linked_token`; update returns
masked metadata only. Token objects include `id`, `name`, `kind`, `scope`,
`token_masked`, RFC 3339 UTC `created_at`, `last_used_at` and `expires_at`
(`null` when absent), and `status`. Revoke returns only the ID and revoked
status. List and update responses never contain a raw token.

The one-shot security report status page is available at
`GET /server/security/report/{tracking_id}` and has no API mirror. Contact
`GET` returns the field descriptors, a newly created CAPTCHA, and a
form token. The form offers abuse, DMCA, and privacy reports; security reports
are accepted only through a valid security ID from the security page or
`security.txt`. `POST` submissions use `step=submit` to validate and return a
review without delivery, then repeat every field with `step=confirm`, the
review token, and `confirmed=true` to deliver. Form tokens enforce minimum
completion time and single use; review tokens enforce a confirmation delay and
bind the review to the submitted fields. CAPTCHA challenges are one-use and
expire after ten minutes. Accepted reports are limited by client IP, sender
email, and a global window; content checks reject markup, blocked terms/domains,
and disallowed links. The response does not disclose which content rule failed.

The DPO endpoint returns `name`, `email`, and an absolute `privacy_url`. Its
email uses `server.contact.dpo.email`, then `server.contact.general.email`;
it never falls back to the private admin address. Security report status is
available only at the emailed `/server/security/report/{tracking_id}` link
and has no API mirror. The one-shot token is removed before access and
application request logging. The page shows the current triage state,
submission date, maintainer comment, and expected disclosure date; it never
shows the vulnerability report body.

---

## GraphQL API

The canonical, versioned GraphQL endpoint is:

```http
POST /api/{api_version}/server/graphql
```

Read-only queries may also use GET with a URL-encoded `query` and optional
`variables` and `operationName` parameters:

```http
GET /api/{api_version}/server/graphql?query=%7B%20airports%20%7B%20icao%20%7D%20%7D
```

POST requests accept the standard GraphQL JSON body with `query`, optional
`variables`, and optional `operationName`. The endpoint validates fields and
arguments, applies aliases and selection sets, and supports GraphiQL schema
introspection. Type and field descriptions use the request language when a
translation is available.

An unversioned alias is also mounted at the same handler:

```http
POST /api/graphql
```
`GET /api/graphql` is the equivalent read-only alias.

**Interactive Playground**: `/server/docs/graphql`

There is no `/api/{api_version}/graphql` or `/api/{api_version}/docs` path —
those were removed; use the paths above.

`nearbyAirports` forwards the same `lat`, `lon`, `radius`, `limit`, and `units`
arguments to the REST handler and returns its data object, including `data`,
`center`, `radius`, `radiusUnit`, `units`, and `count`. Its default units and
radius therefore match the REST endpoint.

The public query fields are `get`, `health`, `homepage`, `settings`, `airports`,
`airport`, `searchAirports`, `nearbyAirports`, `airportsWithin`,
`autocompleteAirports`, `countries`, `statesCountry`, `airportStats`,
`geoipCaller`, `geoipLookup`, `geoipAirportsNearby`, `apiAutodiscover`,
`wellKnownLlmsTxt`,
`securityTxt`, `llmsTxt`, `serverAbout`, `serverDpo`,
`serverHelp`, `serverHelpMcp`, `serverPrivacy`, `serverSecurity`,
`serverSecurityPolicy`, `serverSecurityThanks`, and `serverTerms`. Names and
arguments follow the OpenAPI operation contract. The `.txt` API paths are
representations of their base REST routes and do not create separate GraphQL
fields.
Dynamic maps are represented as ordered `key`/`value` entry lists. Health
checks and statistics are named entry lists. Binary routes, OpenAPI documents,
cookie-dependent preference reads, stateful contact reads, authenticated reads,
internal endpoints, and the GraphQL transport itself are not query fields.
GraphQL errors include the REST error code and HTTP status in `extensions`,
and the failed field is `null`.

### Example Query

```graphql
query {
  airport(ident: "KJFK") {
    id
    icao
    iata
    name
    city
    country
    type
    lat
    lon
    tz
  }

}
```

Nearby-airport queries use the operation-derived `nearbyAirports` field:

```graphql
query {
  nearbyAirports(lat: 40.6398, lon: -73.7789, radius: 50) {
    data {
      icao
      name
      type
      distanceUnit
      distance
    }
    center { lat lon }
    radius
    radiusUnit
    units
    count
  }
}
```

### Schema

The query-only schema is available through GraphQL introspection and the
GraphiQL schema explorer. Public query responses use `Cache-Control: public,
max-age=60`; the schema exposes no authenticated reads or mutations.

---

## Autodiscover

```http
GET /api/autodiscover
```

Unversioned. Returns the standard `{"ok":true,"data":...}` envelope. `data` contains only `name`, `version`, `api.current_version`, `cli_versions` (platform entries with `version` and `sha256`), `cli_min_version`, and `urls` (public origins, with the current request origin first). It may contain `onion` or `i2p` only when the corresponding overlay is enabled and its `server.tor.expose` or `server.i2p.expose` setting is true. It does not publish server settings or an endpoint map.

## Metrics

When metrics are enabled in configuration, Prometheus metrics are available at
`/metrics` and the Prometheus service route `/metrics/prometheus`. The
Prometheus, Grafana, and Loki services are also available under
`/server/metrics/{service}`, `/api/metrics/{service}`, and
`/api/{api_version}/server/metrics/{service}`. Each service has a separate
bearer token: `metrics.prometheus.token`, `metrics.grafana.token`, or
`metrics.loki.token.pull`. A matching token is mandatory; firewalling the
endpoint is additional defense in depth. Root metrics aliases can be disabled
with `metrics.root.enabled: false`.
The Loki service returns only delivery status (`enabled`, `state`, `queue_depth`,
`last_success_at`, and `last_failure_code`); it never returns log lines or
remote endpoint details.

## Debug endpoints

When debug mode is enabled, diagnostics are mounted only under `/debug/*`.
Every debug route requires the operator token from `server.token`. The route
set includes the custom diagnostics, pprof routes when `server.debug.pprof` is
enabled, and `/vars` when `server.debug.runtime_endpoints` is enabled.

## Model Context Protocol

Airports exposes its API operations as tools over Streamable HTTP. Every
request requires an `Authorization: Bearer` linked owner token created for
that client; never use the primary owner token or operator token
(`server.token`). Cookies are ignored. Token management and token issuance are
never MCP tools. The canonical endpoint is
`/api/{api_version}/server/mcp`; `/api/mcp` and `/mcp` are direct aliases.
Requests use `POST`, protocol version `2026-07-28`, and an allowed `Origin`
when an Origin header is sent. The `MCP-Protocol-Version` header must match
the request `_meta` protocol version, `Mcp-Method` must match the JSON-RPC
method, and name-bearing calls must provide the matching `Mcp-Name`. Origin,
authentication, protocol-version, header, and method checks run in that order.
Invalid credentials return `401` with `WWW-Authenticate: Bearer`; unsupported
versions return `400`; mismatched headers return `400` with `-32020`
(`HeaderMismatch`); unknown methods return `404` with `-32601`.

The live tool names and schemas, endpoint, aliases, connection examples,
protocol versions, and troubleshooting guidance are available at
`/server/help/mcp`. Its JSON mirror is
`/api/{api_version}/server/help/mcp`. MCP does not create a session, and tool
calls use the same API handlers, authorization, audit, and rate limits.

---

## Error Responses

All errors follow this format:

```json
{
  "ok": false,
  "error": "NOT_FOUND",
  "message": "Airport not found: XXXX",
  "details": {}
}
```

**Common Error Codes:**
- `BAD_REQUEST` - Invalid parameters
- `NOT_FOUND` - Resource not found
- `SERVER_ERROR` - Server error

**HTTP Status Codes:**
- `200` - Success
- `400` - Bad Request
- `404` - Not Found
- `429` - Too Many Requests
- `500` - Internal Server Error
- `503` - Service Unavailable

---

## Rate Limiting

Default limits (configurable in `server.yml`):

| Category | Default |
|----------|---------|
| Read | 120 requests/minute |
| Write | 10 requests/minute |
| Health checks | 120 requests/minute |
| Browser reports | 60/IP per 60 seconds and 10/IP per 10 seconds (both apply) |
| Global burst | 240 requests/minute |

On `429 Too Many Requests`, the retry delay is communicated via the `Retry-After`
header. Browser-report `429` responses have an empty body; other API rate-limit
responses use the canonical JSON error envelope.

---

## SDK Examples

### JavaScript/Node.js

```javascript
// Using fetch
const response = await fetch('https://YOUR_SERVER/api/{api_version}/airports/KJFK');
const data = await response.json();
console.log(data.data);

// Search nearby
const nearby = await fetch(
  'https://YOUR_SERVER/api/{api_version}/airports/nearby?lat=40.6398&lon=-73.7789&radius=50'
);
const airports = await nearby.json();
```

### Python

```python
import requests

# Get airport
response = requests.get('https://YOUR_SERVER/api/{api_version}/airports/KJFK')
airport = response.json()['data']

# Search
params = {'q': 'New York', 'limit': 10}
response = requests.get('https://YOUR_SERVER/api/{api_version}/airports/search', params=params)
results = response.json()['data']
```

### cURL

```bash
# Get airport
curl -q -LSsf https://YOUR_SERVER/api/{api_version}/airports/KJFK

# Search nearby
curl -q -LSsf "https://YOUR_SERVER/api/{api_version}/airports/nearby?lat=40.6398&lon=-73.7789&radius=50"

# Public airport read endpoints need no token. Protected server and metrics endpoints
# document their authentication requirements in the sections above.
curl -q -LSsf "https://YOUR_SERVER/api/{api_version}/airports/search?q=Tokyo"

# Plain-text response instead of JSON
curl -q -LSsf https://YOUR_SERVER/api/{api_version}/airports/KJFK.txt
```

---

## Support

- **Documentation home**: [index.md](./index.md)
- **Security & operations**: [security.md](./security.md), [admin.md](./admin.md)
- **Issues**: https://github.com/apimgr/airports/issues
