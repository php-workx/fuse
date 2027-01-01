# Maintenance and release verification

## Integration support

Fuse's installer registers Claude Code PreToolUse hooks for Bash and MCP;
`--secure` additionally registers the supported native file operations. Codex
uses native Bash hooks on supported versions/platforms, otherwise the
`fuse-shell` MCP fallback with the host's built-in shell tool disabled.
`fuse run -- 'command'` and separately configured MCP proxies are also supported.
Fuse cannot intercept an operation that the host never sends to a registered
hook or proxy. A host's code-mode or alternate shell does not imply interception.

Claude registrations request synchronous host failure blocking (`onFailure: block`).
Claude Code supports this command-hook setting starting at v2.1.295. Upgrade
the host before relying on it, reinstall Fuse to refresh legacy registrations,
and verify on a disposable workspace. Doctor reports configuration only; it
does not execute the host or certify Code Mode. Older hosts may not enforce
this setting. See the [official hooks reference](https://code.claude.com/docs/en/hooks).

For injected skill commands, Claude Code >=2.1.332 delivers a separate
`PreSkillShellCommand` callback. Upgrade before running
`fuse install claude --skill-hooks` (combine with `--secure` if desired).
Earlier hosts ignore the event and may warn. This opt-in registers both
Bash and PowerShell with synchronous failure blocking. Bash uses the
existing classification and mode semantics; in enforcement mode a
decision requiring approval is denied at skill-load time, without
consuming an ordinary tool-call grant or queuing an approval. Request
the operation as an ordinary tool call instead. PowerShell callbacks are
rejected because the PowerShell classifier is not supported. Malformed
or unexpected event envelopes fail closed. Plain reinstall repairs
previously installed Fuse skill hooks, including host background/conditional
handler fields that prevent mediation. Doctor warns when `disableAllHooks`
is set; Fuse does not change this user setting. Uninstall removes Fuse entries
without altering unrelated handlers. Doctor distinguishes configuration
from live certification.

A Code Mode action can use native search tools without going through
Bash. `fuse install claude --search-hooks` is an explicit opt-in that
registers Grep and Glob with the same synchronous failure blocking (Claude
>=2.1.295). It can be combined with `--skill-hooks` and `--secure`. A
verified regular-file Grep uses native file path protection. Directory
searches are not assumed safe even when the glob looks harmless: Fuse
conservatively inventories potential descendants (metadata only, not file
contents), ignoring host filtering assumptions, up to 1,024 entries, depth
32 and a 100 ms inventory budget. Protected entries, symlinks inside the
scope, special targets or unreadable metadata, uncertain glob/path syntax and budget
failure veto the operation in enabled mode. This may block a repository-root
search if it contains protected Git hooks; narrow to a known source directory.
Otherwise broad search requires a signed one-use approval bound to the exact
tool, raw input, resolved root, inventory, session and tool-call ID, with a
fresh inventory before allowing. Sensitive single-file searches likewise
require one-use approval. Unknown or invalid request identity cannot obtain
a grant; dry-run observes valid classified decisions and allows, but malformed
or unresolved inputs fail closed.

The explicit approval flow displays the original local search request; normal
search classification and hook response history use a tool/root label, not a
raw pattern. As with other approval flows, the local pending request and TUI
response observations may contain signed review details; privacy-safe v2
exports omit raw commands, paths and opaque grant identities. Inventory checks
are conservative observations before host execution, not filesystem locking
or a sandbox. They cannot guarantee protection after a host callback returns,
or when the host never delivers a callback, and they do not prove content
identity or hardlink security. Native Windows approvals remain unavailable.
The host can also insert file references without invoking a tool.
See the [Code Mode reference](https://code.claude.com/docs/en/code-mode) and
[Agent SDK tool inputs](https://code.claude.com/docs/en/agent-sdk/python).
The host's own read-deny filtering is best-effort, not a reason to bypass
protected-target checks. Live host behavior remains unverified.

Current Codex uses the canonical `[features].hooks` setting and accepts
`codex_hooks` as a legacy alias. Explicit native installation enables the
legacy key and reconciles an existing canonical key; a conflicting or disabled
setting is not treated as verified. Local native installation refuses a
managed-only hook configuration rather than overriding administrator policy.
Codex versions that require trust review skip unmanaged hooks until the user
reviews and trusts their exact definition in `/hooks`; Fuse does not
automatically trust or bypass this step. Doctor reports configuration, not
proof that a host dispatches a hook or refuses a failed hook. Consult the
[Codex hooks reference](https://developers.openai.com/de-DE/docs/hooks).

Use `fuse doctor` and `fuse doctor --security` to check registration, the actual
hook executable on PATH and mediation posture. Do not execute an untrusted
PATH binary to learn its version. When the doctor reports a stale or unknown
hook binary, reinstall the appropriate verified package and check again.

The local package smoke registers Claude secure hooks and the Codex fallback in
isolated homes, checks repeated install and uninstall preserve unrelated hooks,
checks a benign standalone sentinel executes, and checks a blocked command only
as classifier input. Existing release-check tests exercise the Codex MCP
protocol using synthetic JSON. Native Codex registration is tested with a
fixture capability check; these are not tests against a real agent account.

Linux/macOS compatibility tests cover the supported shell wrappers. Windows
cross-build and lint verify compilation, **not** native execution or file-lock
behavior on Windows. The PowerShell binary installer remains a separate native
verification item: stop Fuse processes before upgrading; do not assume an
in-use binary can be safely replaced. Native Windows installer and hook tests
require a Windows runner before declaring native behavior verified.

See [Harness verification](HARNESS_VERIFICATION.md) for the version-specific
contract matrix and an isolated live verification checklist with benign canaries.

## Safe installation changes

Agent configuration files are replaced using a private same-directory staged
file. Existing permission modes are retained. Fuse serializes complete install
and uninstall operations, including purge, with a persistent per-home
`.fuse-operation.lock`; per-directory `.fuse-install.lock` files also serialize
agent configuration updates. An interrupted process releases its OS-backed lock
handles automatically. Leave the persistent lock files in place. A custom
purge path that would contain the operation lock is refused. If another
installer holds a lock, retry after it finishes. External editors, agent
processes, and separate user homes do not necessarily honor the same lock.
This is not a transaction spanning two files.

Fuse rejects malformed hook settings and nonregular configuration targets
before activating or removing hooks; a failed uninstall must not purge state.
Before a Codex integration switch, Fuse validates the hook JSON and checks both
configuration targets. It parses the original and updated TOML with the pinned
MIT-licensed BurntSushi/toml dependency and checks that unrelated semantic
settings remain identical. Doctor uses the same parser and checks the native
hook command, type, and timeout rather than trusting a textual match. An
unrelated MCP server named `fuse-shell` is not owned by Fuse; if a textual representation cannot be safely edited, installation
reports the error without changing the agent files. It writes the native hook
before enabling native mode and activates the MCP fallback before removing the old native hook. If an
interruption happens between replacements, rerun the same installation and
verify via doctor. If hook cleanup fails, uninstall reports the error and does
not purge Fuse state. Repair the invalid settings or filesystem issue and retry.

## Adding or changing a rule

Use a normal built-in policy rule for a proven command-specific intent. Prefer
structural parser evidence when quoting, executable position, option ownership,
unknown expansion, or destination context determines whether an apparent command
is actually executable. Do not express unknown execution or integrity failures
as ordinary policy risk that a permissive rule can lower; use the existing
mandatory evidence floor for incomplete analysis. Preserve explicit higher
risk decisions and tag override behavior.

Each change needs original paired fixtures for the risky case and its closest
ordinary/read-only counterpart, including wrapper, quoting and malformed cases
where relevant. Cite the applicable tool's documentation and test the actual
classifier, not a regular expression in isolation. Never execute a supplied
harmful command to prove classification. Review changes in decision and prompt
rates using synthetic or voluntarily supplied redacted local replay data; note
sample size and exclusions. Include focused fuzz and benchmark checks for parser
changes and compare against the same toolchain/baseline. Report meaningful
regressions; do not suppress linters or lower quality thresholds to pass CI.

## Release checklist

- Verify the reviewed commit and clean green CI: formatting, vet, race tests,
  lint (including Windows cross-lint), dependency checks, code review and
  Sonar quality gate. Use the module's current Go requirement and pinned tools.
- Build the six supported targets (Linux/macOS/Windows, amd64/arm64). Build
  unpublished snapshot archives and Linux `.deb`, `.rpm`, and `.apk` packages.
- Run `bash scripts/smoke-release.sh dist`: every required asset must appear
  exactly once in `checksums.txt`; verify hashes, archive executable names,
  isolated installation/mediation and Debian package executable smoke.
- Run `bash scripts/test-homebrew-formula.sh dist/checksums.txt`: validate each
  platform URL/checksum pairing and stable version ordering. Before a stable
  release, verify `TAP_GITHUB_TOKEN` configuration through the authorized
  repository settings without displaying its value. If tap publication fails, rerun the failed
  Update Homebrew Formula job in the existing release workflow; do not
  re-upload release assets to retry the tap.
- Verify native Windows behavior independently if claiming Windows installer
  support. A cross-build is not a native package installation test.
- Publish only after required approvals. Verify the released checksum manifest
  against the actual downloaded assets. The checksum manifest is an integrity
  check, not signed provenance; do not claim signed attestation unless an
  actual trusted provenance verification has been configured and performed.
- Communicate policy or approval-storage migration implications and beta
  limitations in the release notes. Do not use real user approval databases
  or agent settings for CI tests.
