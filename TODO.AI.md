# airports alignment backlog

These are verified implementation gaps found while rereading the current AI.md. Remove each item in the same change that resolves it.

## Verified AI.md alignment gaps

- [ ] Finish GraphQL schema conformance to the current AI.md PART 14 contract: derive fields and argument types from public OpenAPI reads, represent map values as ordered key/value entries (no JSON scalar), and keep preference reads out because they depend on visitor cookies. Add the required route/schema/IDEA drift check and regenerate the committed snapshot through the project generator. Recheck the operation mapping and generated artifacts after any AI.md change.
