# Startup

```sh
context-audit startup "$session" --phase planning \
  --global-file "$global" --project-file "$root"
```

Use the actual harness targets. Each file option can repeat. Add
`--catalog-file` for an exported listing. Omit the session to measure only
the supplied files. For Codex, a local `codex debug prompt-input` array
can be inspected with `--harness codex` separately from a real rollout.

- `sources` counts trimmed file bodies. `matches` counts exact occurrences
  in observed initial blocks. Two matches warrant checking the source and
  worktree. Wrapping, omission and normalization can hide matches.
- `visible` estimates available sections using o200k_base. A tool schema
  may be reserialized. Count skill listings separately from later reads.
  Avoid adding file counts to the same text in the prompt.
- `first_reported_input` can include the user message, previous history,
  tools and harness overhead. Check session provenance before calling it
  a cold start. Empty Pi and Claude Code usage placeholders are skipped.
  Cache reads are a subset. When only an aggregate exists,
  keep it separate. Do not infer hidden overhead by subtraction.
