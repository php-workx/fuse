# Local classifier diagnostics

`fuse test classify --json --profile strict -- 'fuse-synthetic-unknown'` emits
version 1 of the classifier-only JSON contract. It hashes the exact joined input
and returns the structural and effective decisions, analysis status, mandatory
minimum decision, stable reason codes, rule ID (if matched), and sub-results.
It omits raw commands, inline bodies, inspection paths, authorization keys and
human reasons that might embed request data. Treat rule IDs and input hashes
as local diagnostics, not authorization proofs. No command is executed and no
LLM judge is called. The current configured profile is the JSON default;
`--profile relaxed|balanced|strict` selects profile defaults while retaining the
validated local policy and URL trust settings. `--profile current` applies the
actual validated profile configuration, including custom settings. The existing
human output retains its structural decision and adds the effective decision
when a profile is selected explicitly.

`fuse test replay-events --db /path/to/redacted-copy.db --profile strict --json`
compares stored decisions with reconstructed shell classification under that
profile, without an LLM. Without `--profile`, historical behavior is retained:
the current decision is structural. Replay snapshots the supplied SQLite DB in a
private temporary directory via SQLite `VACUUM INTO` from a read-only source,
including committed WAL rows, and migrates only the snapshot. Its temporary copy
is removed on normal return. A source database may need SQLite's usual WAL/SHM
read access. Never share unredacted source databases or diagnostic reports.

The report retains the historical/current decision matrix and cluster counts.
Additional numbers distinguish total and classified rows, known non-shell rows,
missing/whitespace commands (`unreplayable_events`), unrecognized historical
decision labels (`unrecognized_historical_decision_events`),
unknown-simple rows, analysis statuses, evidence codes accompanying a mandatory
floor, redaction/truncation markers and comparable excluded rows. Exclusion
categories may overlap. The comparable denominator omits redaction/truncation,
classification errors, recognized non-shell rows, commands that cannot be
reconstructed because their input is empty, historical decision labels outside
SAFE/CAUTION/APPROVAL/BLOCKED, and known missing-file replay drift. The legacy
historical histogram retains normalized historical labels, including unknown or
invalid labels; the comparison denominator only includes recognized tiers. Other historical context may still be lost.
`comparable_unique_keys` uses the reconstructed diagnostic key for both sides;
`comparable_new_approval_prompt_keys` counts keys currently requiring approval
that had no historical approval in the comparable sample. Compare historical
and current approval rates against the same denominator. These are counts of
estimated diagnostic keys, not measured prompts or reusable authorization keys.
Recorded decisions may reflect judge results, profiles, or historical policy;
replay cannot recreate those settings or original files. No telemetry is sent.

## Regression harness

The existing fixture `expected` value remains the structural decision; optional
`analysis_status`, `minimum_decision`, `reason_code` and `effective_decisions`
assert evidence and profile defaults. Review all intentional changes individually;
never regenerate risk expectations from candidate output. The fuzz harness uses
bounded grammar fragments from Fuse's own command families, not external test
corpora, and checks deterministic classification and mandatory floors without
execution. CI runs a short fuzz pass and a longer pass on its weekly schedule.
Run locally with:

```sh
go test ./internal/core -run '^$' -fuzz '^FuzzClassificationEvidence$' -fuzztime=30s -parallel=2
go test ./internal/core -run '^$' -bench '^BenchmarkClassifyEvidence$' -benchmem -count=5
```

Compare benchmark runs on the same host/compiler with the same corpus and
settings. The Go benchmark reports average per-operation timing per run, not
actual per-operation p95; collect distributions separately before setting a
latency SLA. Synthetic fixture and replay results do not estimate real-world
prompt rates. A representative redacted dataset is needed before accepting a
production friction budget.
