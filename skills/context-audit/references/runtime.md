# Runtime

```sh
context-audit runtime "$session" --phase verification \
  --since "$start" --until "$end" > "$report"
jq '.groups[] | {harness,role,fork,sessions,measured,flags,usage,
  checkpoint_usage,unreported_requests,
  replay:(.replay | del(.by_tool,.by_size))}' "$report"
```

Pass one or more authorized files. Write to a private temporary report.
Use inclusive start and exclusive end with explicit zones, or omit both
for whole sessions. A bounded window excludes untimed results and requests,
prior tool history and later requests outside the window.

## Reported usage

`groups` separates harnesses, workers and forks. Check flags and model mix
before interpreting sums. Visible totals cover all samples. `measured` counts
sessions contributing observed requests to `usage` and `replay`. Missing
fields stay null. `unreported_requests` counts identified request records
without input usage. Gaps can understate both totals.

Codex response records, AGY planner steps and generic assistant usage support
replay. `input` includes `cached`. Reasoning is part of Codex output. Never add
either subset twice. AGY `checkpoint_usage` is separate. Legacy Codex counts,
stream totals, Pi and Claude Code still support startup or visible results
without inferring request order from aggregate or partial records.

## Find expensive observations

```sh
jq '.groups[] | select(.replay) | {harness,role,fork,
  tools:(.replay.by_tool | to_entries | sort_by(-.value.exposure)[:3])}' "$report"
jq '[.samples[] | .source as $s | .replay.highest[]? + {source:$s}]
  | sort_by(-.exposure)[:5]' "$report"
```

Use one-based `source` and `record` to inspect the JSONL line or array element.
Each result contributes its visible text size times subsequent observed
requests until compaction or checkpoint. `overlap_exposure` counts only the
repeated portion. `excess_2000` and `excess_4000` apply the same multiplier
to text above those thresholds. These estimates hold the trajectory fixed.
They are neither measured savings nor additional billable tokens.

- `text` measures visible tool returns with o200k_base. `nontext` counts
  known unpriced blocks. `large` counts returns of at least 2,000 tokens.
  `truncated` detects common markers independently, including short returns.
- `by_size` uses lower-inclusive bands. `tool_text` and `by_tool` use call
  hints. `guide_batch` includes entire shell batches mentioning skill or
  reference paths. Verify the actual content before attributing cost.
- `overlap` estimates repeated full results or runs of at least three
  identical lines and 100 tokens since the last recorded compaction.
  The first result in a window starts with an empty history.

Keep workers and forks separate. A transcript can include abandoned branches,
revisions and incomplete calls. Inspect flags. Counts describe recorded
events and cannot recover actual context occupancy, billing or omissions.

Check whether repeated material changed or was required after a boundary.
Prefer local aggregation with drill-down for exceptions. Preserve full
evidence and verification before optimizing output length.
