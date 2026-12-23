# context-audit

`context-audit` is an offline Go CLI for auditing startup context, tool outputs,
token usage (using the `o200k_base` tokenizer), and replay exposure across local
agent sessions (`codex`, `claude`, `pi`, `agy`, and `generic` exports).

## Installation

### Nix profile

```sh
nix profile install github:zydtiger/context-audit
```

### Nix flake input

```nix
{
  inputs.context-audit.url = "github:zydtiger/context-audit";
}
```

Use `inputs.context-audit.packages.${system}.default` (supports
`aarch64-darwin`, `x86_64-darwin`, `aarch64-linux`, and `x86_64-linux`).

### Build from source

Requires Go `1.27+`:

```sh
go build -o bin/context-audit ./cmd/context-audit
```

## Usage

All commands emit structured JSON to stdout.

### `startup`

Audit startup instruction sources, skill catalogs, overlap, and first reported
input tokens from optional session transcripts:

```sh
context-audit startup [FILES...] \
  [--harness codex|claude|pi|agy|generic] \
  [--cwd DIR] \
  [--exclude ID]... \
  [--phase LABEL] \
  [--global-file PATH]... \
  [--project-file PATH]... \
  [--catalog-file PATH]...
```

### `runtime`

Audit token usage, costly tool outputs, and replay exposure across one or more
local transcript files:

```sh
context-audit runtime <FILES...> \
  [--harness codex|claude|pi|agy|generic] \
  [--cwd DIR] \
  [--exclude ID]... \
  [--phase LABEL] \
  [--since ISO] \
  [--until ISO]
```

`--since` (inclusive) and `--until` (exclusive) accept ISO-8601 timestamps with
timezone offsets.

### `compare`

Compare two JSON reports produced by `startup` or `runtime` before and after a
change:

```sh
context-audit compare <BEFORE.json> <AFTER.json>
```

## Agent skill

This repository ships a self-contained agent skill under
[`skills/context-audit/`](skills/context-audit/SKILL.md) with reference guides
for startup, runtime, compare, and harness input discovery.

## License

[MIT](LICENSE)
