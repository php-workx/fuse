# v0.3.0 implementation plan

Base: the v0.2.0 candidate `3f3d5ee41d0dc79184c3944e2f30de53ceb17ff3`. Work on its own branch until v0.2.0 is tagged and tap verified.

## Host failure blocking

`internal/cli/install.go`: extend the Claude hook registration representation with optional `onFailure`. Set it to `block` for newly installed and recognized existing Fuse Claude hooks; ensure they remain synchronous. Preserve unrelated hook entries and settings. Do not add a Claude-specific field to Codex hooks. `internal/cli/doctor.go`: inspect configured failure behavior on required and installed owned matchers, report a warning for old/nonblocking/async settings and describe the minimum supported host version even when configured. Test actual install/upgrade against temporary home and repeat install; check doctor output for legacy and configured entries, confirm unrelated hooks preserved. Test red before changing production code. Update maintenance and README integration description to separate configuration from live verification.

## Native and skill hooks

Review version-specific input envelopes from public official documentation. Before adding a registered matcher, implement supported safe/blocked/malformed adapter cases and approval invariants. Test installed configuration, repeat installation, uninstall preserving other event entries and legacy upgrade. Include accurate doctor feature/coverage summaries and minimum versions. Do not treat unresolved/unknown or broad file patterns as proven safe.

### Injected skill commands (first native/skill increment)

Use explicit `--skill-hooks` opt-in rather than executing an untrusted
host binary for version detection. Older versions ignore the event.
Use the documented Bash/PowerShell matcher; reject PowerShell rather than
misclassifying it as Bash. Validate the event and tool-use ID. Skill
commands with an effective approval requirement are denied instead of
consuming an existing Bash tool-call grant or creating a pending grant;
ordinary Bash approval behavior remains unchanged. Preserve dry-run
and disabled semantics for valid classified Bash input. Reinstall and
uninstall tests verify unrelated skill/other-event entries survive, and
malformed event settings are not overwritten. Report configured vs live
unverified in doctor.

### Bounded native search increment

Register Grep/Glob only on explicit `--search-hooks` opt-in. Accept documented
typed tool fields and resolvable local paths, preserving raw symlink/parent
order. Direct regular-file Grep uses native path rules. Inventory every
potential directory descendant conservatively using metadata only and bounded
entry/depth/time budgets; reject protected paths, unsupported entries, symlinks
and incomplete inventory. Never infer SAFE from a broad pattern or host ignore
behavior. Require exact session/call/root/inventory-bound once approval and
repeat observation before returning allow. Existing signed manager is the only
approval authority. Treat host runtime coverage and post-callback filesystem
changes as limitations, not certification. Test real callback entry point and
signed pending response including inventory drift; no real search execution.

### Codex configuration and trust contract

Verify with the locally installed version (observed 0.172.0-alpha.2) in
isolated HOME/CODEX_HOME without starting a model session. Canonical
`features.hooks=false` overrides `codex_hooks=true`; installer must reconcile
both when canonical is present, and doctor must not report inconsistent/
disabled hooks or background handlers as configured mediation. Respect
managed-only restrictions. Document required host trust review via `/hooks`
and do not auto-trust or claim deployment certification.

## Live contract verification

Use local harness versions only in isolated HOME/CODEX_HOME and disposable fixture workspaces. Record actual version and observed allowed and blocked benign canaries; use no real sensitive files or destructive commands. Distinguish synthetic protocol fixtures from live CLI behavior. For Code Mode verify resolved inner tool calls (dynamic arguments, multiple/parallel calls, denial not executed, per-call session/approval identity) rather than certify outer source. If CLI/account unavailable, report support as unverified and provide reproducible instructions; do not lower release gates.

## Integration and release

Run focused red/green tests, full clean suite/race, lint and vet, cross-build, fuzz as relevant; inspect exact patch, independently review exact head and resolve all actionable findings. Rebase against actual v0.2.0 release if it changes, then require hosted exact CI, coverage, Sonar, CodeQL and release package smoke. Read `docs/MAINTENANCE.md` for stable release and tap verification. Never merge before v0.2.0 tag and verified publication.
