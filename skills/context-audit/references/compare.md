# Compare

Generate two [startup](startup.md) or [runtime](runtime.md) JSON reports.
Use the same non-sensitive `--phase` for equivalent tasks. Redirect each
to a separate private file outside the source tree.

```sh
context-audit compare "$before" "$after"
```

For rollout comparisons, select whole sessions on opposite sides. Check
project, harness version, task scope, stage, model and completion manually.
Keep workers separate. Inspect skips and flags before interpreting medians.
Missing usage, mixed cohorts, replayed forks or partial records can prevent
a comparison. Report the reason and any independently verified measurements.

Runtime medians include `usage_*` and replay metrics only when every sample
has request data without known gaps. Check `usage_skipped` and omitted fields.
Keep checkpoint costs separate. Compare acceptance, follow-up reads and time
as well as tokens. A shorter first result may require more requests.

For a phase inside longer sessions, give both bounds for both reports.
Single-bound reports are for inspection only, even when every event fits.
`bounded_windows` compares only those intervals. Confirm each interval
covers the phase. Events outside it can set `resumed` and `continues`.
Keep such samples out of deployment and whole-session conclusions.

For file-only startup comparisons, pass matching source roles in the same
order. Deltas are after minus before. A smaller entry point is useful only
if the full task reads less while preserving required checks. Report sample
sizes and uncertainty. Avoid projecting a single pair onto all workflows.
