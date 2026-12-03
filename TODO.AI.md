# airports alignment backlog

These are verified implementation gaps found while rereading the current AI.md. Remove each item in the same change that resolves it.

## Verified AI.md alignment gaps

- [ ] Build a language-aware GraphQL schema and implement translated type/field descriptions as required by AI.md's “GraphQL Schema Translation” section. `schema.go` is currently one static SDL string and has no descriptions or translation lookup.
- [ ] Replace or complete the hand-written GraphQL executor so it validates fields and arguments, applies selection sets, supports standard aliases and variables, and serves the introspection GraphiQL needs. Current execution scans only root field names and returns complete REST objects regardless of the requested selection; GraphiQL's schema explorer cannot introspect this endpoint. Keep read-only operations, cache rules, field error extensions, and query complexity limits intact.
- [ ] Verify OpenAPI response schemas against handler output for all public reads, including health and dynamic maps. The route and GraphQL field names now drift-test, but GraphQL object field/type validation is not yet automated. Regenerate the committed snapshots with the project generator after any remaining schema or annotation changes.
