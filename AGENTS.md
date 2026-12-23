# Repository Guidelines

## Purpose and Ownership

`context-audit` is a standalone offline Go CLI for auditing startup context,
tool outputs, token usage, and replay exposure across local agent sessions.

- `cmd/context-audit/`: CLI entry point, flag parsing, exit codes, and JSON
  output dispatch.
- `internal/ctxaudit/`: transcript parsing, `o200k_base` tokenization, startup
  overlap analysis, runtime replay exposure metrics, and report comparison.
  Tests live beside source as `*_test.go`.
- `skills/context-audit/`: shipped, self-contained agent skill (`SKILL.md`,
  `agents/openai.yaml`, and `references/*.md`) for `context-audit`.
- `flake.nix`: cross-platform (`aarch64-darwin`, `x86_64-darwin`,
  `aarch64-linux`, `x86_64-linux`) Nix flake package and check definition.

## Toolchain and Validation

- Go minimum language version (`go`) and exact development compiler
  (`toolchain`) are pinned in `go.mod` and enforced via `GOTOOLCHAIN=go1.27.4`.
- Repository hooks are defined in `.pre-commit-config.yaml` and run through
  `prek` (`>= 0.4.14`). Activate hooks per clone with `prek install`.
- In `.github/workflows/ci.yml`, `prek-version: "0.4.x"` is a workflow action
  input and is not updated automatically by Dependabot; bump it manually when
  raising `minimum_prek_version`.

Run these exact validation commands:

- Full commit-stage validation:
  `GOTOOLCHAIN=go1.27.4 prek run --all-files`
- Full push-stage validation:
  `GOTOOLCHAIN=go1.27.4 prek run --all-files --hook-stage pre-push`
- Targeted validation for changed files:
  `GOTOOLCHAIN=go1.27.4 prek run --files <paths...>`
  and
  `GOTOOLCHAIN=go1.27.4 prek run --files <paths...> --hook-stage pre-push`
- Documentation-only validation:
  `prek run --files <doc-paths...>`
- Go binary build:
  `GOTOOLCHAIN=go1.27.4 go build -o bin/context-audit ./cmd/context-audit`
- Nix package and check validation:
  `nix flake check`

## Git, Publication, and Release Governance

### Commits and Branches

- Base branch: `main`.
- Commit subjects must match `prefix: imperative summary` or
  `prefix(scope): imperative summary` (lowercase alphanumeric/hyphen scope, no
  trailing period). AI attribution trailers and signatures are forbidden.
- Allowed commit prefixes:
  - `feat`: new capability
  - `fix`: bug fix
  - `docs`: documentation
  - `refactor`: behavior-preserving reorganization
  - `test`: test coverage
  - `build`: dependencies, Nix, or build tooling
  - `ci`: CI workflows and hook configuration
  - `chore`: maintenance
  - `revert`: undo
- Git lanes:
  - Read-only inspection is allowed in any checkout.
  - Small, isolated edits may land on synchronized `main` when explicitly
    authorized.
  - Substantive changes use a `<prefix>/<lowercase-hyphenated-topic>` branch in
    a sibling worktree and merge via pull request.
- Require separate, explicit user authorization before running commit, push, PR
  creation, merge, tag, or release actions.

### Publication

- Publication target: public GitHub repository
  (`https://github.com/zydtiger/context-audit`) under the MIT License in
  `LICENSE`.
- Keep all repository files self-contained and free of private infrastructure
  names, credentials, or machine-local paths.

### Releases

- Releases use annotated SemVer tags (`vX.Y.Z`) created from clean,
  synchronized `main`.
- Public surfaces governing version bumps are CLI subcommands, flags, exit
  codes, and JSON output schemas. While pre-`1.0.0`, use a minor bump for
  breaking changes and a patch bump for compatible additions and fixes.
- GitHub release notes are the sole version history (do not maintain a separate
  changelog file).
- Update `version` in `flake.nix` in a focused release-preparation commit when a
  new release changes it.
- Published `v*` tags are immutable and must be protected on GitHub by an active
  tag ruleset covering `refs/tags/v*` (`deletion`, `non_fast_forward`, `update`)
  enabled before creating the first release tag.
