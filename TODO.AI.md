# Airports implementation tasks

## Remote data sources

- [ ] Implement configured blocklist sources, per-source parsing, independent update markers, and `blocklist_{id}` health checks from AI.md PART 18.
- [ ] Align NVD updates with AI.md PART 18: full first fetch, five-minute page timeouts, atomic `nvd.json` storage, freshness health, and no partial commits.
- [ ] Implement the optional Trivy OCI database source, configuration, atomic updates, and `trivy_db` health check from AI.md PART 18.
- [ ] Apply permanent-gone status and once-daily warnings to every remote data source, then verify the HEAD/ranged-GET smoke test covers every built-in source URL.
