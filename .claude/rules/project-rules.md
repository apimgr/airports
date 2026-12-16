# License & Attribution, Project Structure, OS-Specific Paths Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

> Quick reference only: read the assigned AI.md PARTs completely before acting. AI.md is authoritative when this summary is incomplete or differs.

## CRITICAL - NEVER DO

- Add or use a copyleft dependency without reviewing its exact license, integration, and distribution obligations or documenting an approved exception
- Ship without `LICENSE.md` in the repo root, or with dependency licenses missing from it
- Hardcode `project_name`/`project_org` — infer from git remote or directory path
- Use a config file name other than `server.yml` (never `.yaml`)
- Use `/data/**` or `/config/**` paths outside a Docker container — those are container-only
- Add a dependency that requires CGO or fails with `CGO_ENABLED=0`; SQLite must use `modernc.org/sqlite`, never `mattn/go-sqlite3`

## CRITICAL - ALWAYS DO

- Keep `LICENSE.md` = MIT text + a "Third-Party Licenses" table for every MIT/Apache/BSD/ISC/MPL dep; the copyright holder may be `{project_org}` or an individual/organization name
- Keep the README license badge as `img.shields.io/github/license/{project_org}/{project_name}` (GitHub-detectable, not a static badge)
- Follow OS-specific path conventions exactly per platform (see table below)
- Keep `internal_name` frozen at its first-time value even if `project_name` is later renamed

- Embed third-party datasets only with publisher, retrieval/version, checksum, license, and transformation provenance.
- Keep the fixed directory exceptions `src/paths/` and `src/server/metrics/` when implementing the mandated project layout.
- Keep Windows user-mode runtime paths under the user's profile; system-mode private paths under ProgramData receive only the service, SYSTEM, and Administrators ACL.
- Review the exact license and integration obligations before adding dependencies; attribution alone does not satisfy GPL-family distribution obligations.
- Resolve `{project_name}` and `{project_org}` in this order: `IDEA.md` project variables, Git remote, then directory path. Never infer a rename from the repository slug once IDEA.md defines the value.
- Keep `{internal_name}` stable after first setup; change it only for an explicitly directed repository/org rename or a fork's first setup.
- Keep OS-specific data, cache, logs, backups, PID, SSL and security paths consistent with PART 4; user mode must use the user's profile and never write privileged paths.
- Preserve required license notices and attribution in `LICENSE.md`; for BSD-3-Clause include the non-endorsement clause, and include an Apache NOTICE when the dependency supplies one.

## Key Rules Summary

| Area | Rule |
|------|------|
| License | MIT only; `Copyright (c) {year} {project_org}` |
| Variables | `{project_name}` mutable; `{internal_name}` frozen forever after first setup |
| Linux paths | root: `/etc\|/var/lib\|/var/cache\|/var/log/{internal_org}/{internal_name}/`; user: `~/.config\|~/.local/share\|~/.cache\|~/.local/log/...` |
| macOS paths | root: `/Library/Application Support\|Caches\|Logs/{internal_org}/{internal_name}/`; user: `~/Library/...` |
| BSD paths | root: `/usr/local/etc\|/var/db\|/var/cache\|/var/log/{internal_org}/{internal_name}/` |
| Windows paths | root: `%ProgramData%\{internal_org}\{internal_name}\`; user: `%AppData%`/`%LocalAppData%` |
| Docker paths | `/config/{project_name}/`, `/data/{project_name}/` — container-only, never native OS |
| Required dirs | `src/`, `docker/`, `docs/`, `tests/`, `scripts/`, `.github/workflows/` (or provider equivalent) |
| Fixed directory exceptions | `src/paths/` and `src/server/metrics/` are retained as explicitly specified directory locations |
| Required root files | `AI.md`, `IDEA.md`, `README.md`, `LICENSE.md`, `CLAUDE.md`, `.gitignore`, `release.txt` |
| Team AI configuration | `.claude/rules/`, `.claude/memory/`, `.claude/CLAUDE.md`, `.cursor/rules/`, and `.windsurf/rules/` are committed; personal overrides, credentials, cache, and lock files are gitignored |
| Variable resolution | IDEA.md project variables > Git remote > directory path; `{internal_name}` remains stable after first setup |
| Dependency licensing | Review license plus integration/distribution terms; third-party notices belong in `LICENSE.md` |
| Windows private paths | User-mode data stays in the profile; ProgramData private state permits only service, SYSTEM, and Administrators |

For complete details, see AI.md PART 2, PART 3, PART 4.
