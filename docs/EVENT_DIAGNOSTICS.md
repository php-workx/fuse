# Local event diagnostics and exports

Fuse records structural analysis separately from effective policy and the
historical decision/outcome. Database schema v9 adds diagnostic-only metadata
to the event table after the v8 approval-integrity migration. It does not
change signed approval records, reusable authorization keys or the approval
protocol. Old rows have `analysis_status: unknown`, no inferred minimum or
effective decision, and `policy_state: unknown`. The migration is transactional;
if it fails, do not delete the database. Repair or restore a local backup and
rerun Fuse. Older versions do not support the newer schema; keep a pre-upgrade
backup if rollback is needed.

New classification events capture the actual request snapshot's policy load
state (`primary`, `default`, `last_known_good` or `invalid` where policy loading
failed); no policy content, policy digest, input identity, keys or secret fields
are added to the event metadata. The `analysis_status`, `minimum_decision`,
`analysis_reason_codes`, `analysis_subcommands` and `analysis_inputs` fields
describe classifier evidence, not proof that the operation was safe or even
executed. Reason labels are an allowlisted, bounded vocabulary. Legacy `decision`
retains its previous event semantics, while `effective_decision` describes the
profile-adjusted policy decision without conflating a later approval outcome.
Dry-run records describe the decision that would have been made, not enforcement.
Unavailable or non-classified observations are left unknown; never infer
`complete` from successful execution. Runtime integrity failures are not shell
classifications. Proxy tool classifications are observed without storing tool
names or argument bodies; their event decision is not proof of forwarding.

## JSON compatibility

- `fuse events --json` retains the historical array and its local command
  details, with additive analysis fields. It is not a sharing-safe export.
- `fuse events --json --schema-version 2` returns a versioned envelope with
  `events: []` for no rows. It deliberately omits commands, arguments, free-form
  reasons, workspaces, sessions, approval identifiers, judge text and raw data.
- `fuse stats --json --schema-version 2` returns versioned aggregate counts,
  omitting workspace paths and unrecognized free-form dimension labels.
- `fuse test replay-events --json --schema-version 2 --db /path/to/redacted.db`
  returns aggregate-only replay diagnostics, without cluster examples, paths,
  free-form errors or request details. The legacy output remains local-only.
- `fuse test classify --json --profile strict -- 'fuse-synthetic-unknown'` emits
  the version 1 classifier contract described in [CLASSIFIER_REPLAY.md](CLASSIFIER_REPLAY.md),
  with additive policy state and evidence counts. It does not execute input,
  consult the judge, or inspect a history database.

Schema definitions are in [schemas/](schemas/). Additive fields may appear
within an existing schema version; consumers should ignore unknown fields.
The exported input hash (classify only) is diagnostic, not anonymization or
an authorization key. Keep all diagnostics local unless reviewed before sharing.
Do not export a full database: it also stores private local authorization state.

`fuse stats` and monitor's Stats view distinguish historical unknown, incomplete
and unknown-simple events and evidence labels. Both surfaces display analysis
status and approval-required event counts by source/agent. Approval counts use
the recorded effective policy decision when known (including user-denied
requests that required approval), falling back to the legacy decision only for
older or unclassified rows without a known effective decision. Counts are
event observations, not the number of unique prompts or granted approvals.
Replay reports both historic stored analysis and newly reconstructed analysis;
redaction/truncation and missing-file drift are separate exclusions. TUI response
observations remain in historical counts, not shell replay denominators. Replayed
inputs are not equivalent to their original execution environment.

`fuse doctor` shows the active mode, profile and fallback, effective policy
source/hash prefix, database schema and approval-envelope version. Run
`fuse doctor --security` to inspect installed integration coverage. Policy recommendations count only explicit, recorded TUI user approvals of
verified shell requests. Native-file and MCP approvals are not shell rules.
Older responses without an action-kind label are ambiguous and cannot support
recommendations; classification events requiring approval are not user responses. A configured
hook does not prove that the agent invokes it for every possible execution path.
