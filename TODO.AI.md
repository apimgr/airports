# Airports implementation tasks

- [ ] Define and implement the immutable airport primary key mapping required by AI.md PART 19, then enforce `server.geoip.content_restrictions` across canonical airport pages, API reads, exports, and GraphQL. The current data model exposes only ICAO/IATA codes, so do not use those mutable route identifiers as the policy ID without an authoritative mapping.
- [ ] Complete AI.md PART 11 debug `Server-Timing` instrumentation with measured `db`, `render`, and `total` durations on every debug response; production responses must never emit the header.
