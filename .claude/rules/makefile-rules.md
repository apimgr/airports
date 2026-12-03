# Makefile Rules (PART 25)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

AI.md is authoritative. Read PART 25 before changing the Makefile.

## CRITICAL - NEVER DO

- Add Makefile targets beyond `build`, `test`, `release`, `docker`, `clean`, and `help`.
- Run Go commands outside the `casjaysdev/go:latest` container.
- Copy or symlink built binaries into system paths, or publish from `make release`.
- Invoke Makefile targets from CI workflows.

## CRITICAL - ALWAYS DO

- Run Go commands in the container with `CGO_ENABLED=0` and `GOFLAGS=-buildvcs=false`.
- Keep build and test caches in the project's canonical cache locations.
- Compare generated OpenAPI and GraphQL candidates against committed snapshots without overwriting them.
- Read and follow AI.md PART 25 before changing the Makefile.

## Required Targets

The Makefile has exactly six targets: `build`, `test`, `release`, `docker`, `clean`, and `help`. `help` is the default. Do not add targets or tag/publish helpers.

- `build` removes old artifacts and builds debug binaries for the local platform and all eight supported platforms in one `casjaysdev/go:latest` container. Keep symbols and DWARF, disable optimization/inlining with `-gcflags "all=-N -l"`, and do not use `-trimpath` or `-s -w`.
- `test` runs Docker quality gates, vulnerability scanning, tests with the coverage floor, then `tests/run_tests.sh`.
- `release` builds stripped production binaries into `$PROJECT_TMP_DIR/go/release/`, creates the source archive and checksums, and never tags, pushes, or publishes.
- `docker` builds and loads the local-platform image, then checks it with `tests/image.sh`; it never pushes.
- `clean` removes only `$PROJECT_TMP_DIR/go/bin/` and `$PROJECT_TMP_DIR/go/release/`.
- `help` lists these targets without building anything.

## Build Rules

- Run every Go command in `casjaysdev/go:latest` with `CGO_ENABLED=0` and `GOFLAGS=-buildvcs=false`.
- Embed `Version`, `CommitID`, `BuildEpoch`, and optional `OfficialSite`; derive `BuildDate` at runtime.
- Use the canonical project-scoped caches: `${TMPDIR:-$HOME/.local/tmp}/{project_org}/{internal_name}/go/mod` and `/go/build`; local containers and CI jobs use the same paths, with provider persistence optional.
- Resolve version from explicit `VERSION`, non-empty `release.txt`, then the short Git commit ID; use `devel` outside Git.
- Read `OFFICIAL_SITE` from `site.txt`, then the environment, otherwise leave it empty. Never infer a hosted site.
- Never copy or symlink build artifacts into system paths. `make release` builds production artifacts fresh instead of copying from `binaries/`.
- CI spells out build and test commands; it never invokes Makefile targets.

## Key Rules Summary

- The Makefile is for local development only; CI uses explicit commands.
- Release builds are fresh, stripped, and never tag, push, or publish.
- Keep generated candidates and runtime outputs outside the checkout.

For complete details, see AI.md PART 25.
