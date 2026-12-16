# TODO.AI.md

## Remaining work from AI.md PARTS 0–6

- [ ] Complete byte-preserving configuration source edits. Source tracking, atomic private writes, comments, key order, and read-only refusal are implemented; untouched YAML spacing and quoting can still change during re-encoding.
- [ ] Implement the complete AI.md PART 5 legacy-key migration table in place, including byte-for-byte `.bak` files, conflict handling, read-only fallback, and migration health warnings.
- [ ] Complete the PART 5 secret hand-off with byte-preserving source edits. Credentials are persisted to `secrets.yml` before source backup/removal, but the source is currently re-encoded.
- [ ] Refresh the `.claude/rules/*.md` files required by AI.md PART 0 and verify each rule file against its mapped spec section.
- [ ] Finish the `docs/configuration.md` PART 5 audit. The merge precedence, write-back, migration, secret hand-off, permission, and reload rules are documented; reconcile the remaining key-specific operator details and environment-variable entries against the full spec.
