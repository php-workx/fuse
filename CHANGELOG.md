# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Security

- Bind grants to exact operation, resolved execution context, validated policy and
  MCP server identity; verify the complete signed approval inside the atomic
  authorization transaction and revalidate before mediated execution or forwarding.
- Upgrade approval storage to schema v8. Legacy approvals are retained as stale
  history and require reapproval; stale pending requests no longer authorize retry.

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
