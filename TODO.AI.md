# TODO.AI.md

## Remaining work from AI.md PARTS 0–6

- [ ] Finish byte-preserving configuration edits for every supported YAML shape. Scalar and map updates, migration renames/removals, and secret removals now preserve untouched bytes; a whole-document encoder fallback remains for unsupported or unlocatable source paths.
- [ ] Complete the AI.md PART 5 legacy-key migration table against the runtime config model. Metrics aliases and flat DNS credential aliases cannot be enabled safely until the model supports the spec's canonical metrics-token and DNS-credential shapes; DNS provider conflicts, encrypted DNS credential migration, legacy database-secret imports, malformed/unknown migration cases, and migration health reporting also remain incomplete.
- [ ] Finish the PART 5 secret hand-off fallback behavior. Credentials are written to `secrets.yml` before source backups/removal, exact source backups are tested, and ordinary removals preserve unrelated bytes; unsupported or unlocatable source paths can still reach whole-document re-encoding.
- [ ] Refresh and verify the PART 0 mapped `.claude/rules/*.md` files for PARTS 0–6. `config-rules.md` now covers the explicit `MODE=debug`/`DEBUG=false` behavior; audit the AI, project, and configuration summaries against their complete mapped sections.
- [ ] Finish the `docs/configuration.md` PART 5 audit. Merge precedence, write-back, migration, secret hand-off, permission, reload, and environment-variable classes are documented; reconcile the remaining key-specific operator details against the full spec.
