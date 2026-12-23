# Select local inputs

Give explicit files, one session per file. Prefer completed sessions.
Use a trusted export if the native session is unavailable. Never collect
secrets, inspect opaque stores or start agents to fill gaps.

| Harness | Typical local input | Measurement boundary |
| --- | --- | --- |
| Codex | `~/.codex/sessions/YYYY/MM/DD/*.jsonl` | Count `token_usage_record` once per response ID. Input includes cache reads. Legacy `token_count` can repeat after a tool result and serves only for startup. |
| AGY | `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl` | Planner input plus cache reads. Match GENERIC steps to calls in order. Skip chunks and reduced copies. A stream-json result total stays separate. |
| Pi | `~/.pi/agent/sessions/<project>/*.jsonl` | Initial system sections and toolResult blocks. Input includes cache reads and writes. |
| Claude Code | `~/.claude/projects/<project>/<id>.jsonl` | Initial shape, instruction and skill attachments, user tool results. Skip replay blobs. Add read and creation cache to fresh input. |
| Other | JSONL, JSON message array or messages object | Supply normalized records or chat messages with roles, tool results and usage. |

Detection uses the first record. Use `--harness` with `codex`, `agy`, `pi`,
`claude` or `generic` for ambiguous exports. Select the intended project and
worktree before reading. `--cwd DIR` requires an exact recorded directory.
AGY often lacks it. Session IDs exposed by the environment are excluded when
matched. Pass `--exclude ID` if the current audit cannot be identified.
Do not select copied exports under new names or a fork with replayed history
for a baseline. Unknown worker status defaults to main.

## Generic JSONL example

```json
{"type":"session","id":"example","model":"m","cwd":"/repo"}
{"type":"instructions","content":"Global and project rules"}
{"type":"catalog","content":"Available skills"}
{"role":"assistant","usage":{"input_tokens":900,"cached_input_tokens":400,"output_tokens":60}}
{"type":"tool_result","tool":"read","content":"Visible text"}
{"role":"assistant","usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":20}}
{"type":"compaction"}
```

Emit one assistant usage per request in order, before its tool results.
Use total input including cache, or OpenAI-style `prompt_tokens`. For time
filters, include a zoned ISO `timestamp` on each record. Session metadata
can flag `worker` or `fork`. Keep a stable ID across copies. Model and sample
identities are compared by digest. Phase labels are printed verbatim.

`context-audit` embeds the `o200k_base` vocabulary in its static binary and
runs completely offline with no runtime downloads or `uv` startup overhead.
No session data is sent to a model or service by the tool.
