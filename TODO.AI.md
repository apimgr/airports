# airports alignment backlog

These are verified implementation gaps found while rereading the current AI.md. Remove each item in the same change that resolves it.

## Verified AI.md alignment gaps

- [ ] Extend the GraphQL schema and resolver to cover every public, non-binary read operation in the REST route contract, keeping authenticated, service-authenticated, and internal routes REST-only. AI.md PART 14, `Swagger & GraphQL Sync` (around line 20870), permits omitting binary, service-authenticated, and internal routes; current `src/graphql/schema.go` and `src/graphql/resolvers.go` expose airport data queries only, while `src/server/routes.go` also mounts public reads for health, server information, privacy, preferences, DPO, terms, contact, security, and settings. Define the safe response shapes and keep `src/swagger/openapi.json` and `src/graphql/schema.graphql` generation non-destructive as required by AI.md.
