# TODO.AI.md

## Remaining work from AI.md PARTS 0–6

- [ ] Implement configuration source tracking and write each changed setting back to its supplying file, preserving comments and order with an atomic private write. Refuse changes when the supplying file is not writable.
- [ ] Implement the complete AI.md PART 5 legacy-key migration table in place, including byte-for-byte `.bak` files, conflict handling, read-only fallback, and migration health warnings.
- [ ] Implement the PART 5 secret hand-off: persist credentials to `secrets.yml` first, then back up and remove them from the source file without exposing plaintext.
- [ ] Refresh the `.claude/rules/*.md` files required by AI.md PART 0 and verify each rule file against its mapped spec section.
- [ ] Complete `docs/configuration.md` so it covers every operator rule in AI.md PART 5, including precedence, migration, secret handling, write-back, permissions, and reload behavior.
