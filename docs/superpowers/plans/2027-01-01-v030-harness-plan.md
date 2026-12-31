# v0.3.0 implementation plan

Base: the v0.2.0 candidate `3f3d5ee41d0dc79184c3944e2f30de53ceb17ff3`. Work on its own branch until v0.2.0 is tagged and tap verified.

## Host failure blocking

`internal/cli/install.go`: extend the Claude hook registration representation with optional `onFailure`. Set it to `block` for newly installed and recognized existing Fuse Claude hooks; ensure they remain synchronous. Preserve unrelated hook entries and settings. Do not add a Claude-specific field to Codex hooks. `internal/cli/doctor.go`: inspect configured failure behavior on required and installed owned matchers, report a warning for old/nonblocking/async settings and describe the minimum supported host version even when configured. Test actual install/upgrade against temporary home and repeat install; check doctor output for legacy and configured entries, confirm unrelated hooks preserved. Test red before changing production code. Update maintenance and README integration description to separate configuration from live verification.

## Native and skill hooks

Review version-specific input envelopes from public official documentation. Before adding a registered matcher, implement supported safe/blocked/malformed adapter cases and approval invariants. Test installed configuration, repeat installation, uninstall preserving other event entries and legacy upgrade. Include accurate doctor feature/coverage summaries and minimum versions. Do not treat unresolved/unknown or broad file patterns as proven safe.

## Live contract verification

Use local harness versions only in isolated HOME/CODEX_HOME and disposable fixture workspaces. Record actual version and observed allowed and blocked benign canaries; use no real sensitive files or destructive commands. Distinguish synthetic protocol fixtures from live CLI behavior. For Code Mode verify resolved inner tool calls (dynamic arguments, multiple/parallel calls, denial not executed, per-call session/approval identity) rather than certify outer source. If CLI/account unavailable, report support as unverified and provide reproducible instructions; do not lower release gates.

## Integration and release

Run focused red/green tests, full clean suite/race, lint and vet, cross-build, fuzz as relevant; inspect exact patch, independently review exact head and resolve all actionable findings. Rebase against actual v0.2.0 release if it changes, then require hosted exact CI, coverage, Sonar, CodeQL and release package smoke. Read `docs/MAINTENANCE.md` for stable release and tap verification. Never merge before v0.2.0 tag and verified publication.
