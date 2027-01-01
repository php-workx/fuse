# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Security

- Honor `caution_fallback: approve` when an active judge review fails or cannot
  complete; do not bypass cached denials or lower more restrictive decisions. (#20)
- Fail closed on invalid enforcement configuration, invalid policy without a
  usable last-known-good fallback, or malformed mediated requests. Validate and
  atomically refresh a bounded last-known-good policy, and expose the effective
  policy state in doctor. (#21)
- Report structural analysis completeness and evidence independently of policy
  outcomes. Incomplete analysis has a mandatory approval floor that permissive
  overrides and judge downgrades cannot clear. Unknown literal commands are
  configurable through `unknown_command_policy`; strict now defaults to approval.
  Unverified requests requiring approval are limited to exact-context one-use
  authorizations where supported; otherwise they are denied. (#22)
- Bound shell execution-role analysis, including nested commands, executable
  words, targets, redirects, wrappers and interpreter input. Verify complete
  referenced-file digests and refuse to claim unavailable identities. (#24)
- Distinguish proven literal output and interpreter stdin from executable shell;
  preserve restrictive policy and protected output destination checks. (#26)
- Bind grants to exact operation, resolved execution context, validated policy
  and MCP server identity. Authenticate grant and pending-request fields, verify
  and consume grants transactionally, and revalidate before mediated execution
  or forwarding. **Schema v8 invalidates legacy grants** and removes old pending
  prompts; history is retained and authorization must be requested again. (#23)
- Extend filesystem removal, archive mutation/extraction, process termination,
  shell startup, Git/cloud CLI context and find-action checks with argument-role
  and protected-target evidence. (#27, #28)
- Inspect sensitive relative output redirects only where the working directory is
  proven; retain approval for unproven, nested and compound contexts. Distinguish
  descriptor operations and standard output devices from file destinations. (#29)
- Classify advertised destructive MCP tool-name prefixes as structural APPROVAL;
  apply the configured CAUTION fallback and revalidate the effective decision
  alongside signed operation/policy context before proxy forwarding. Preserve
  explicit policy overrides, mandatory floors and hook judge behavior; the proxy
  does not invoke a judge. Record structural and effective decisions separately
  without retaining tool names or arguments. A name is not proof of actual
  capabilities. (#32)

### Added

- Add an embedded, local-only web console with authenticated pairing, live
  invalidations, decision statistics, event inspection, privacy-safe exports,
  static integration health and verified pending-request review. Signed browser
  approval/denial and grant revocation share the TUI transaction authority;
  grant history uses separately authenticated operation details and stable
  references, with explicit reveal before revoke. Additive schema v10 preserves
  existing grants; local TUI invalid-grant repair is separate from signed
  revocation. `--read-only` disables mutations. Browser notifications require
  explicit permission. (#36)
- Profile-aware `fuse test classify --json` and read-only event replay with
  structural/effective decisions, bounded evidence, comparable unique-key
  denominators and explicit exclusions. Add bounded classifier fuzzing and
  benchmark/regression gates. Replay is diagnostic, not execution or a measure
  of representative production approval rates. (#30)
- Additive event schema v9 keeps diagnostic observations separate from signed v8
  authorizations and historical outcomes. Provide versioned v2 event, stats and
  aggregate replay exports that omit raw command/request data, private reasons,
  workspaces, approval identifiers and other private labels. Existing local JSON
  contracts remain; old observations remain unknown rather than being inferred. (#31)
- Show evidence and policy state in doctor and monitor. Count approvals required
  using effective decisions; exclude TUI responses from comparable shell replay.
  Policy recommendations use only explicit recorded TUI approvals of verified
  shell requests, not classification events or native-file/MCP approvals. (#31)

### Fixed

- Validate Claude and Codex settings before changing integrations, preserve
  unrelated configuration, stage replacements and serialize Fuse install,
  uninstall and purge with OS-backed locks. Refuse purge if hook cleanup fails;
  clarify the recovery path for interrupted integration switches. (#25)
- Strengthen unpublished snapshot CI for the six archive targets and six Linux
  packages: verify required checksum records and packaged-binary mediation, and
  validate Homebrew formula generation and stable version ordering. (#25)
- Publish the stable Homebrew formula in an independent retryable release job to
  the shared `php-workx/homebrew-tap`; retries cannot downgrade a newer formula
  or republish binary assets. (#19)

### Upgrade and compatibility

- Stop Fuse and agent processes before upgrading; privately back up the entire
  local `state/` directory, including SQLite WAL/SHM files if present. Older
  binaries cannot use the upgraded schema. Re-request approvals; never restore
  stale grants or edit signatures/schema manually. See [Trust model](docs/TRUST_MODEL.md)
  and [event diagnostics](docs/EVENT_DIAGNOSTICS.md).
- Some previously benign nested/compound relative redirects now require approval
  when context cannot be proven. The challenge-heavy synthetic comparison is not
  representative of production; no production prompt-rate or latency claim.
- The declared minimum Go version remains 1.25.8; CI and release builds use Go 1.26.x.
  Add BurntSushi/toml v1.6.0 and go-cmp v0.7.0. The independent grouped dependency
  update #18 is not part of this release.
- Public beta; Claude Code is the primary integration, Codex is beta and Windows
  is early-adopter testing. Cross-build/lint do not verify native Windows installer,
  lock or hook behavior; stop running Fuse processes before replacing the binary.
  Run `fuse doctor` and `fuse doctor --security` after upgrading.
- Fuse gates only mediated operations and is not an OS sandbox. Hook-mode
  execution is controlled by the agent after Fuse returns. Code Mode and other
  alternate execution paths are not certified or automatically intercepted.

## [0.1.3] - 2026-12-31

### Changed

- Refresh direct Go dependencies within the existing Go 1.25.8 compatibility floor;
  build CI and release binaries with the supported Go 1.26 patch series.
- Lock the development tooling dependency graph in a separate Go module and
  enforce it during tool installation; pin GitHub Actions and add scheduled checks, automated
  dependency-update PRs and snapshot package smoke tests.
- Recognize quoted and unquoted shell parser diagnostics when replaying
  redacted command events.

### Fixed

- Correct Linux package installation instructions to use versioned release assets.
- Independently classify process substitutions attached to compound redirects.
- Detect reordered and mixed recursive/force rm flags before the option terminator,
  and normalize POSIX traversal in the catastrophic-target guard.
- Preserve verified, already-consumed DB approvals on cancellation; otherwise
  fail closed without hanging and retain pending requests for TUI approval.
- Terminate the dedicated Unix MCP downstream process group on agent EOF or
  termination signals, preventing long-lived children and stuck output pipes.
- Preserve nested launcher argument boundaries and shell-script quoting so
  inner destructive commands receive the intended policy checks.
- Fix worktree setup for repositories with many tracked tickets; avoid an early
  pipe close that could skip marking ticket files as skip-worktree.
- Reduce classifier false positives around heredocs, environment dumps and
  inert loopback literals.
- Add native Codex hooks when supported, retaining the MCP fallback, initialize
  the event database on install, and warn when the hook binary is stale.

### Security

- A user `allow` rule no longer clears a command fuse cannot parse, or the commands inside subshells, `{ }` groups, `if`/`while`/`for`/`case` bodies, functions, and process substitutions; hardcoded rules now run before user rules for unparseable input
- Built-in rules now see commands inside compound constructs, behind git global options (`git -C dir push --force`), and behind about 50 launchers (`mise exec`, `stdbuf`, `chrt`, `uv run`, `npx`, `doppler run`, `time -p`, `exec`, and others); `su -c`, `runuser`, and `pkexec` escalate like `sudo`
- Every recursive `rm` spelling (`-fr`, `-Rf`, `-rfv`, `-R -f`, `-r`, `--recursive`) aimed at a home or system directory is blocked, not only `-rf`
- ssh remote commands are analyzed like `sh -c`, including nested `bash -c`, `eval`, and further ssh hops
- Process substitution into a shell (`bash <(...)`, `source <(...)`, `> >(sh)`) is flagged like piping to a shell
- Text echoed back to agents in deny and caution messages (reasons, file paths, MCP tool names) is capped at 256 bytes

## [0.1.2] - 2026-04-12

### Added

- Windows PowerShell installer, console approval prompts, shell handling,
  Job Object process management and Windows security rules.
- Tiered classification pipeline and dark/light demo GIFs.

### Fixed

- Improve heredoc classification, keyboard navigation in the approvals view,
  and multiline PowerShell quote-state handling.

## [0.1.1] - 2026-03-24

### Added

- Debian, RPM and Alpine packages through GoReleaser/nFPM.

## [0.1.0] - 2026-03-24

Initial public beta release.

### Added

- Classification pipeline: SAFE, CAUTION, APPROVAL, BLOCKED for shell commands and MCP tool calls
- Three runtime modes: Claude Code hook, Codex shell MCP server, generic MCP proxy
- `fuse run` manual execution wrapper with TOCTOU checks and environment sanitization
- TUI monitor (`fuse monitor`) with live event stream, approval command center, and stats dashboard
- LLM judge for AI-assisted classification review (shadow and active modes)
- Per-tag enforcement mode with configurable rule overrides via `policy.yaml`
- Secure install mode (`fuse install claude --secure`) with native file-tool path checks
- HMAC-signed approval records with scoped lifetimes (once, command, session, forever)
- SQLite event log with local observability commands (`fuse events`, `fuse stats`)
- `fuse doctor` setup verification with optional `--live` TTY/classification checks
- Built-in classification rules for git, AWS, GCP, Kubernetes, security, and infrastructure commands
- Shell compatibility checks for bash, zsh, and fish (gated by `FUSE_RELEASE_CHECK=1`)

### Platforms

- macOS: darwin/arm64, darwin/amd64
- Linux: linux/amd64, linux/arm64
- Windows: not supported in v1

[Unreleased]: https://github.com/php-workx/fuse/compare/v0.1.3...HEAD
[0.1.3]: https://github.com/php-workx/fuse/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/php-workx/fuse/releases/tag/v0.1.2
[0.1.1]: https://github.com/php-workx/fuse/releases/tag/v0.1.1
[0.1.0]: https://github.com/php-workx/fuse/releases/tag/v0.1.0
