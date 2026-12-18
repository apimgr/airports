## Project description

Airports is a full-stack Go web application providing comprehensive global airport information. It serves data on 48,069 small, medium, and large airports worldwide — ICAO/IATA codes, names, city, country, coordinates, elevation, and type — through a versioned REST API, GraphQL endpoint, and a server-side rendered web UI. GeoIP integration detects the caller's location to surface nearby airports on the home page. The web UI renders airport locations on OpenStreetMap tiles (no API key required). All airport data is embedded in the binary at build time; GeoIP databases are downloaded on first run and auto-updated weekly. Deployed as a single self-contained static binary.

### Tagline

Global airport reference data.

## Project variables

project_name: airports
project_org: apimgr
internal_name: airports
internal_org: apimgr
app_name: Airports API
repo: https://github.com/apimgr/airports
license: MIT
binary: airports
client_binary: airports-cli
owner_token: airports_owner_token_qwhzkfta
owner_token_legacy: airports_owner_token_6kP9qV2x
resource_label: airport
resource_label_plural: airports

## Business logic

### Product scope & non-goals

**In scope:**
- Serving 48,069 small, medium, and large airport records via REST API and web UI
- Providing an optional timezone identifier when the airport has a matching source record
- GeoIP-based caller location detection to surface nearby airports
- Search by ICAO/IATA code, name, city, country, or coordinates
- Geographic queries: airports within radius, bounding box, nearest N airports
- Multiple export formats: JSON, CSV, GeoJSON
- Full web frontend (server-side Go templates, dark/light/auto theme, PWA, mobile-first)
- Public server pages for About, Help, Health, Privacy, Preferences, Terms, Contact, DPO, Security, security reporting, and MCP setup; machine-readable mirrors follow AI.md
- Public sitemap and Atom/RSS discovery feeds (empty when the read-only product has no public items)
- CLI client (`airports-cli`) for querying from the terminal
- OpenAPI/Swagger docs at `/api/{api_version}/server/swagger`
- GraphQL POST and read-only GET at `/api/{api_version}/server/graphql`, with current-version POST and GET aliases at `/api/graphql`
- Map view of airport locations on OpenStreetMap tiles (no API key) for single airport, search results, and radius/bounding-box query results — server-rendered no-JS baseline (coordinates table + static OSM link), progressively enhanced to an interactive pan/zoom map when JavaScript is available

**Non-goals:**
- No user accounts, registration, or login of any kind
- No admin web panel (server configured via `server.yml` only)
- No write/mutation API (airport data is read-only, embedded at build time)
- No live flight tracking or real-time data
- No aviation ATIS, METAR, NOTAMs, or operational data
- No paid tiers or user-facing API-key product; the operator, owner, linked-owner, and per-service metrics tokens required by AI.md are platform authentication controls, not access tiers

### Roles & permissions

There are no login accounts or user roles. Public page reads and airport-data reads are anonymous. The global operator token is also the primary credential for the reserved `system` owner; it can be restored in the owner-token page, which manages the system owner's linked tokens and supplies operator authority to ordinary resource pages. Restoring an operator token replaces a saved owner cookie without merging that owner's resources or tokens. Restoring a different owner's primary token while another owner's cookie is saved links the browser's resources and tokens into the restored owner, preserving the previous primary as a linked token. MCP requires a linked owner token, metrics require their per-service bearer tokens, and local Tor control endpoints accept loopback callers only. Public preference, contact, consent, and reporting forms accept only their documented submissions.

| Actor | Access |
|-------|--------|
| **Anonymous visitor (browser)** | Read access to public web pages and airport-data endpoints; can explicitly create or restore an owner token, while token management remains credential-gated |
| **Anonymous API client (curl/CLI)** | Read access to public airport data and server information; can submit documented public forms; MCP and metrics require their respective bearer tokens |
| **Owner-token holder** | Manages the anonymous owner's token set and uses linked tokens for MCP; this is a credential-based owner identity, not a login account |
| **Server operator** | Configures the server through local files and CLI; may use the system-owner browser token for resource moderation and linked-token management; no separate admin interface |

The Airports project has no owner-managed airport records: its airport dataset is embedded and read-only. The reserved system owner has no project resource rows by default. Private security reports remain managed through their dedicated tracking and operator workflow, not owner-token ownership.

The server operator uses local configuration files and the CLI (`airports --service`, `airports --maintenance`, `airports --config`) to manage the process. Resource moderation and linked-token management use the existing browser pages with the operator token restored as the system owner; there is no separate web admin console.

### Data model & sensitivity

**Airport record** (embedded at build time, no PII):

| Field | Type | Sensitivity |
|-------|------|-------------|
| `id` | string — immutable UUIDv7 public identifier, stably mapped from the pinned OurAirports source record | Public |
| `ident` | string — ICAO code | Public |
| `iata_code` | string | Public |
| `name` | string | Public |
| `type` | string — airport type | Public |
| `latitude_deg` | float | Public |
| `longitude_deg` | float | Public |
| `elevation_ft` | int | Public |
| `continent` | string | Public |
| `iso_country` | string — ISO 3166-1 alpha-2 | Public |
| `iso_region` | string | Public |
| `municipality` | string | Public |
| `scheduled_service` | bool | Public |
| `gps_code` | string | Public |
| `local_code` | string | Public |
| `home_link` | string — URL | Public |
| `wikipedia_link` | string — URL | Public |
| `tz` | optional string — IANA timezone identifier when a source match exists | Public |

Airport records contain no PII. The source-record join key is embedded for dataset refreshes and is not exposed by the public model. A caller's IP-derived GeoIP result is sensitive location data: it is returned only to that caller to find nearby airports and is never logged or stored.

### Trust boundaries & external services

| Boundary | Trust level | Notes |
|----------|-------------|-------|
| Airport dataset (embedded at build) | Fully trusted | Static, embedded at compile time |
| sapics/ip-location-db (MMDB GitHub Release assets, downloaded at first run) | Validated by MMDB metadata and known-public-address lookup before atomic replacement; upstream SHA-256 sidecars are not used | Used for caller location, request-country policy, risk signals, and geographic content restrictions |
| OpenStreetMap tile server (fetched client-side, browser to tile server) | External public service | Used only to render map view; the browser sends its IP and viewed map area directly to the provider; server never calls out to it |
| Incoming HTTP requests | **Untrusted** | All input validated; GeoIP lookup is best-effort, not security-critical |
| CI/CD build pipeline | Trusted | GitHub release, beta, and development workflows publish provenance attestations; Gitea, Forgejo, GitLab, and Jenkins release workflows publish checksums |

Failure mode for GeoIP: if databases are unavailable or lookup fails, the home page shows a generic view without nearby airports. All other functionality is unaffected.

Map rendering follows progressive enhancement, per the no-JS-required rule: the server always renders a no-JS baseline — a coordinates table plus a static link out to `openstreetmap.org/?mlat=..&mlon=..` — directly in the page HTML. When JavaScript is available, it upgrades that baseline in place to an interactive pan/zoom map (Leaflet/MapLibre GL) using OSM tiles. The interactive map is the only piece that requires JS; it is strictly additive and never gates access to airport data. Failure mode: if the tile server is unreachable, the JS layer falls back to the same no-JS baseline (table + static link) already present in the DOM — no page reload or feature loss. The server itself never calls out to the tile server; tiles load directly in the visitor's browser.

### Threat model & abuse cases

**Primary assets:** service availability; airport dataset integrity; caller location privacy; owner and operator credentials; security-report confidentiality.

**Attacker/abuser goals:**
- DoS via high-rate or expensive geographic queries
- Scraping the full dataset in bulk
- Search query injection (path traversal, SQL injection — not applicable since data is in-memory)
- Theft or misuse of owner, linked-owner, metrics, or operator tokens
- Exposure of caller location data or confidential security reports

**Defenses:**
- Rate limiting on all endpoints (DDoS / abuse protection)
- Request size limits on all inputs
- All user-supplied query parameters are type-validated and bounds-checked before use
- GeoIP lookup result is read-only; attacker cannot influence stored state
- No login accounts means credential stuffing and account takeover are not applicable; stolen or misused owner tokens and operator credentials remain in scope and follow the authentication controls in AI.md PART 11
- Owner-token and operator access follows AI.md PART 11; the operator token is the system owner's primary, MCP requires linked owner tokens, metrics use separate service tokens, and token-management requests are owner-scoped
- Caller GeoIP results are not logged or stored; security-report status links do not expose report bodies

**Non-threats (explicitly out of scope):**
- Separate admin-panel compromise — there is no separate admin console or admin account
- Account enumeration — no accounts exist
- Airport records are public and have no user-scoped ownership; owner-token management and private security reports remain protected resources

### Security and privacy requirements

- There are no login accounts. Public airport data remains anonymously accessible; platform operator, owner, linked-owner, and per-service metrics credentials are security controls, not product tiers.
- Caller GeoIP results are used only to find nearby airports, are returned only to that caller, and are never logged or stored. GeoIP failure leaves the rest of the product available and shows a generic location view.
- Public airport data is available to browser clients on other origins under the configured public-origin policy.
- Map tiles come from OpenStreetMap without an API key. The browser contacts the tile provider directly, and the product identifies the provider and its privacy implications to visitors.

### Data access capabilities

Airport data and GraphQL queries do not require authentication. The product provides:

- Browsing and pagination across airport records, plus lookup by ICAO/IATA identifier.
- Search and autocomplete across supported airport fields.
- Geographic queries for nearby airports, radius and bounding-box results, and caller-location-based nearby results when GeoIP is available.
- JSON, CSV, and GeoJSON exports, plus country/region counts and aggregate dataset statistics.
- A read-only GraphQL interface and OpenAPI documentation.
- A safe public settings view that excludes credentials and internal topology.

The platform's owner-token, metrics-token, MCP, server-information, and other baseline interfaces follow the contracts in the applicable AI.md PARTs. Their paths and transport details are defined by AI.md, not duplicated here.

### Homepage content

The homepage introduces the airport dataset and provides links to search,
coordinate-based nearby-airport lookup, caller GeoIP lookup, and dataset
statistics. Caller GeoIP lookup must work from the homepage with JavaScript
enabled and without JavaScript; a successful lookup shows nearby airports.
Its localized page title is `Airport discovery`.

| Section ID | Section title | Description | Item ID | Label | URL | Item description |
|------------|---------------|-------------|---------|-------|-----|------------------|
| `explore` | Explore airports | Browse airport data and location tools. | `search` | Search airports | `/airports/search` | Search by code, name, city, or country. |
| `explore` | Explore airports | Browse airport data and location tools. | `nearby` | Find nearby airports | `/airports/nearby` | Search by coordinates and radius. |
| `explore` | Explore airports | Browse airport data and location tools. | `geoip` | Airports near your location | `/geoip` | Use your approximate IP location to find nearby airports. |
| `explore` | Explore airports | Browse airport data and location tools. | `stats` | Airport statistics | `/stats` | Explore dataset coverage and counts. |

The homepage places airport search in its lead block using the `Airport search`
component declared under `### UI components`. The `explore` section follows it.
A separate `api` functional section uses the `Home discovery` component to list
the public airport API endpoints. Both functional blocks render directly on
the homepage without cards; the API section has a heading and description.

### API routes

All airport-data routes below are public and read-only. The server's baseline routes are defined by AI.md PARTS 13–14 and are not repeated here.

Each public read is listed with its operation-derived GraphQL field. The `.txt` suffix is a text representation of its base API route, so it is not inventoried as a separate route or GraphQL field. Binary exports have no GraphQL field because GraphQL responses cannot carry files.

| Method | Path | Description | GraphQL field |
|--------|------|-------------|---------------|
| GET | `/api/{api_version}/homepage` | Return localized homepage content. | `homepage` |
| GET | `/api/{api_version}/airports` | List airports with pagination and optional result limits. | `airports` |
| GET | `/api/{api_version}/airports/{ident}` | Retrieve one airport by ICAO/IATA identifier. | `airport` |
| GET | `/api/{api_version}/airports/search` | Search airports by supported text fields with pagination. | `searchAirports` |
| GET | `/api/{api_version}/airports/nearby` | Find airports near supplied coordinates. | `nearbyAirports` |
| GET | `/api/{api_version}/airports/within` | Find airports inside supplied geographic bounds. | `airportsWithin` |
| GET | `/api/{api_version}/airports/autocomplete` | Return airport suggestions for a query. | `autocompleteAirports` |
| GET | `/api/{api_version}/airports.json` | Export the airport dataset as JSON. | - (`Binary`) |
| GET | `/api/{api_version}/airports.csv` | Export the airport dataset as CSV. | - (`Binary`) |
| GET | `/api/{api_version}/airports.geojson` | Export the airport dataset as GeoJSON. | - (`Binary`) |
| GET | `/api/{api_version}/countries` | Return country airport counts. | `countries` |
| GET | `/api/{api_version}/states/{country}` | Return state/region counts for a country. | `statesCountry` |
| GET | `/api/{api_version}/stats` | Return aggregate airport dataset statistics. | `airportStats` |
| GET | `/api/{api_version}/geoip` | Look up the caller's approximate location. | `geoipCaller` |
| GET | `/api/{api_version}/geoip/{ip}` | Look up the requested IP's approximate location. | `geoipLookup` |
| GET | `/api/{api_version}/geoip/airports/nearby` | Return airports near the caller's GeoIP location when available. | `geoipAirportsNearby` |
| GET | `/api/{api_version}/settings` | Return safe public settings; credentials and internal topology are excluded. | `settings` |

### Page routes

These project-defined routes render public, server-side HTML pages. Search and location forms submit with GET to their paired pages; the paired API route identifies the equivalent data request.

| Path | Method | Page or action | Auth | Purpose, form fields, and paired API route |
|------|--------|---------------|------|--------------------------------------------|
| `/` | GET | Page | Public | Airport discovery homepage; search form fields `q`; API `GET /api/{api_version}/homepage` and `GET /api/{api_version}/airports/search`. |
| `/airports` | GET | Page | Public | Paginated airport directory; API `GET /api/{api_version}/airports`. |
| `/airports/search` | GET | Page and form action | Public | Airport search; query fields `q`, `limit`; API `GET /api/{api_version}/airports/search`. |
| `/airports/nearby` | GET | Page and form action | Public | Nearby airport search; query fields `lat`, `lon`, `radius`, `units`, `limit`; API `GET /api/{api_version}/airports/nearby`. |
| `/airports/{ident}` | GET | Page | Public | Airport detail; API `GET /api/{api_version}/airports/{ident}`. |
| `/stats` | GET | Page | Public | Dataset statistics; API `GET /api/{api_version}/stats`. |
| `/geoip` | GET | Page and form action | Public | GeoIP lookup; query field `ip`; API `GET /api/{api_version}/geoip` or `GET /api/{api_version}/geoip/{ip}`. |

The optional `/healthz` alias and pages under `/debug/*` are enabled only by their documented configuration or debug flag and are not part of the default public page set.

### JavaScript features

| File | Page or component | User action | Why HTML and CSS cannot do it |
|------|-------------------|-------------|--------------------------------|
| `static/js/pages/home.js` | Homepage | Typing in the airport search field shows up to five matching airports. | Suggestions require an asynchronous search request; the GET search form remains usable without JavaScript. |
| `static/js/pages/geoip.js` | GeoIP page | Submitting an IP lookup updates the location and nearby-airport results in place. | The enhancement fetches the paired API response; the GET form remains usable without JavaScript. |
| `static/js/pages/nearby.js` | Nearby-airports page | Choosing “Use my location” fills the latitude and longitude fields. | Browser geolocation requires a user gesture and permission; the coordinate form remains usable without JavaScript. |
| `static/js/components/airport-map.js` | Airport map component on airport, search, and nearby pages | Pan and zoom the map and follow an airport marker. | Pointer, wheel, and map-tile interactions require JavaScript; the server-rendered coordinate table and map links remain available without it. |

### UI components

The public airport UI uses the following project feature components. Their CSS belongs in `components.css`; page templates compose them, while `public.css` only controls page-level placement.

| Component | Block and elements | Variants | States |
|-----------|-------------------|----------|--------|
| Public site shell | `.site-header`, `.site-brand`, `.nav-links`, `.nav-link`, `.nav-checkbox`, `.nav-toggle`, `.nav-panel`, `.nav-close`, `.nav-overlay`, `.site-header-actions`, `.site-header-link`, `.theme-toggle-form`, `.theme-button`, `.site-footer`, `.footer-onion`, `.footer-i2p` | collapsed navigation | current page, focus-visible, expanded drawer |
| Airport card | `.airport-card`, `.airport-header`, `.airport-header-title`, `.airport-name`, `.airport-location`, `.airport-type`, `.airport-details` | none | hover, focus-visible |
| Airport result | `.airport-result-card`, `.airport-result-header`, `.airport-result-details` | none | hover, focus-visible |
| Airport detail | `.airport-detail-header`, `.airport-detail-title`, `.airport-detail-subtitle`, `.detail-card`, `.detail-card-title`, `.detail-grid`, `.detail-item`, `.detail-label`, `.detail-value`, `.action-buttons`, `.json-section`, `.json-content` | none | none |
| Airport map | `.airport-map`, `.map-toolbar`, `.map-heading`, `.map-zoom-controls`, `.map-control`, `.map-canvas`, `.map-canvas-content`, `.map-marker-layer`, `.map-marker`, `.map-attribution`, `.map-error` | none | hidden, active, error |
| Airport search | `.search-form`, `.search-form-row`, `.filter-bar`, `.filter-bar-field`, `.input`, `.btn`, `.quick-results`, `.quick-result-item`, `.result-location`, `.result-list`, `.result-item`, `.result-title`, `.result-meta`, `.result-desc`, `.result-actions`, `.pagination`, `.pagination-link`, `.empty-state` | lead, grid, small/large input | empty, results, invalid query, first/middle/last page, no results |
| GeoIP lookup | `.search-form`, `.search-form-row`, `.input`, `.btn`, `.result-list`, `.result-item`, `.result-title`, `.result-meta`, `.empty-state`, `.alert-error` | none | hidden, error, results, empty |
| Dataset statistics | `.stats-grid`, `.stat`, `.stat-label`, `.stat-value`, `.countries-section`, `.countries-section-title`, `.tag-list`, `.tag`, `.tag-link`, `.tag--removable`, `.tag-remove` | none | empty, populated, wrapping, hover, focus-visible, removable |
| Home discovery | `.quick-results`, `.quick-result-item`, `.result-location`, `.node-list`, `.node-item`, `.badge`, `.code-block`, `.code-content`, `.copy-btn` | endpoint list | empty, results, hover, focus-visible |
| Airport pagination | `.pagination`, `.pagination-link`, `.pagination-ellipsis`, `.pagination-info` | previous, next, numbered | first, middle, last page, gap |
| Server page shell | `.page-header`, `.page-title`, `.page-lead`, `.section-card`, `.breadcrumb`, `.breadcrumb-link`, `.hub-list`, `.hub-item`, `.hub-link`, `.hub-title`, `.hub-desc` | `container-sm`, `container-md`, `container-lg` | current link, focus-visible, empty |
| Server information and help | `.info-list`, `.info-label`, `.info-value`, `.feature-list`, `.feature-list-item`, `.feature-enabled`, `.feature-disabled`, `.code-block`, `.code-content`, `.copy-btn` | none | loading, success, error, empty |
| PWA install help | `.install-card`, `.install-steps` | install action | browser instructions, installed app |
| Preferences and token pages | `.form-group`, `.form-group-label`, `.form-group-help`, `.form-action-reset`, `.input`, `.check`, `.check-box`, `.check-label`, `.btn`, `.alert`, `.copy-value`, `.owner-token-page`, `.owner-token-layout`, `.owner-token-card`, `.owner-token-linked`, `.owner-linked-token-list`, `.owner-linked-token`, `.owner-token-actions`, `.owner-token-custom-expiry`, `.owner-token-reveal` | button variants, primary and linked token panels | focus-visible, invalid, success, error, hidden, revealed, confirmation |
| Privacy, contact, and security pages | `.form-group`, `.input`, `.check`, `.btn`, `.alert`, `.empty-state`, `.empty-state-title`, `.empty-state-message`, `.data-table`, `.table-wrapper` | button variants | invalid, success, error, empty |
| Interactive API documentation | `.section-card`, `.page-header`, `.page-title`, `.page-lead`, `.alert`, `.code-block`, `.code-content`, `.form-group`, `.input`, `.btn` | Swagger UI and GraphiQL are isolated page tools | loading, ready, error, no-JavaScript fallback |
| Debug component gallery | `.toast-gallery`, `.toast`, `.input`, `select.input`, `textarea.input`, and the shared components listed above | complete state gallery | light and dark themes, LTR and RTL; default, hover, focus, invalid, and disabled states for input, select, and textarea; read-only input and textarea; every other supported component state |
| CAPTCHA provider slots | `.g-recaptcha`, `.h-captcha` | provider-specific | unloaded, loaded, error |
| Health statistics | `.health-stats-grid`, `.health-footer`, `.auto-refresh` | none | none |
| Shared data lists and tables | `.data-table`, `.data-table-heading`, `.data-table-cell`, `.table-wrapper` | none | empty, one row, many rows, sorted column |
| Offline page | `.offline-page`, `.offline-card`, `.offline-icon`, `.offline-title`, `.offline-message` | none | offline |
