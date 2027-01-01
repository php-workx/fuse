# Fuse Trust Model

This document describes what fuse does and doesn't do on your system. Read this
before deciding whether to adopt fuse.

## What Fuse Touches

Fuse creates and modifies the following files:

| What | Path | Purpose | Created by |
|------|------|---------|------------|
| Base directory | `~/.fuse/` | Fuse home (override with `FUSE_HOME`) | First run |
| Config | `~/.fuse/config/config.yaml` | User settings (log level, LLM judge, MCP proxies) | `fuse doctor` or manual |
| Policy | `~/.fuse/config/policy.yaml` | Custom classification rules | Manual |
| State database | `~/.fuse/state/fuse.db` | Event log, approval records (SQLite, WAL mode) | First classification |
| HMAC secret | `~/.fuse/state/secret.key` | Signs approval records (tamper detection) | First approval |
| Enabled marker | `~/.fuse/state/enabled` | Whether fuse is active | `fuse enable` |
| Dry-run marker | `~/.fuse/state/dryrun` | Whether fuse is in dry-run mode | `fuse dryrun` |
| Claude Code hook | `~/.claude/settings.json` | Adds `PreToolUse` hook entries for Bash, MCP, optional native file and search tools, and opt-in `PreSkillShellCommand` (Claude >=2.1.332) | `fuse install claude` |
| Codex config | `~/.codex/config.toml` | Enables native hooks when supported; otherwise adds fuse-shell MCP server entry | `fuse install codex` |
| Codex hooks | `~/.codex/hooks.json` | Adds a Bash `PreToolUse` hook when the installed Codex CLI supports native hooks | `fuse install codex` |

## Network Behavior

**Fuse makes zero network calls.** Everything runs locally. There is no
telemetry, no phoning home, no update checks.

**Exception:** The optional LLM judge feature (`llm_judge` in config.yaml)
invokes locally-installed CLI tools (`claude` or `codex`) which may make their
own network calls to their respective APIs. Fuse itself does not make these
calls — it invokes the CLI binary via `exec` and reads stdout. The judge is
off by default and must be explicitly enabled.

## Uninstall

```bash
# Remove hook integrations from Claude Code and Codex
fuse uninstall

# Also remove all fuse state (~/.fuse/ directory)
fuse uninstall --purge

# Temporarily disable without uninstalling
fuse disable
```

**What `uninstall --purge` removes:**
- `~/.fuse/` (entire directory: config, state, database, secret)
- Fuse hook entries from `~/.claude/settings.json`
- Fuse MCP entry from `~/.codex/config.toml`
- Fuse hook entries from `~/.codex/hooks.json`

**What `uninstall --purge` does NOT remove:**
- The `fuse` binary itself (installed via `go install` or package manager)
- To fully remove: `fuse uninstall --purge && rm $(which fuse)`

## Security Boundaries

### What fuse protects against

- **Accidental destructive commands** — an AI agent running `rm -rf /` or
  `DROP DATABASE` when it meant something safer
- **Unreviewed risky operations** — `git push --force origin main`, `terraform
  destroy`, `kubectl delete` without human confirmation
- **Script execution without inspection** — `bash deploy.sh` where the script
  contents haven't been reviewed

### What fuse does NOT protect against

- **Malicious agents deliberately evading classification** — an agent that
  obfuscates commands (base64 encoding, variable expansion, indirect execution)
  can bypass heuristic pattern matching
- **TOCTOU in hook mode** — Claude Code or Codex asks fuse for approval, then executes
  the command itself. Fuse cannot guarantee the command that executes is the
  one that was classified. In proxy and run modes, fuse controls execution
  directly and rechecks the policy and operation immediately beforehand; OS-level file
  and symlink changes can still occur after checks
- **OS-level containment** — fuse does not sandbox the agent. It does not use
  seccomp, AppArmor, namespaces, or containers. It is a classification and
  gating layer, not an isolation boundary
- **File content inspection for all tools** — native Claude Code file tools
  (Read, Write, Edit) are checked for path-based rules only, not content

### Classification Limits

- Classification combines heuristic rules (including regex matching) with bounded
  structural shell analysis. It is a guardrail, not a guarantee.
- Built-in rules cover common patterns (git, AWS, GCP, Kubernetes, security tools).
  Novel or obscure commands may not match any rule.
- The LLM judge (optional) adds semantic understanding but is also fallible.

### Approval Integrity

- Approval records and pending request displays are authenticated with a per-user
  HMAC-SHA256 secret (`~/.fuse/state/secret.key`). The grant signature covers
  its context-bound identity, decision, scope, session, pending identity,
  creation time and expiry. This is local tamper-evidence, not protection
  against an OS principal who can modify the DB and its signing secret or
  delete/restore records.
- Authorization identities use domain-separated HMAC-SHA256 with the installation
  secret, avoiding exposed unkeyed fingerprints of environment credentials or
  operation arguments. Missing or invalid keys cannot mint approval identities.
  A process-local key is used only for safe-request revalidation when approval
  state is unavailable; it never creates or looks up grants.
- An approval is for the exact operation, not a normalized display string.
  Shell grants include the effective resolved working directory, execution
  shell/environment context, inspected content and validated policy fingerprint.
  Native file grants include action and resolved target; MCP grants include
  configured server identity and complete arguments. Run and fuse-shell can
  share an identical local-executor grant; native hooks cannot prove the same
  execution environment, and hook MCP names are isolated from proxy servers. Without a trusted mapping
  to an actual downstream server the hook allows only exact pending once grants.
  Unknown or incomplete context permits only an exact pending once approval
  where supported; otherwise it is denied.
- Scope durations: `once` (one pending request, expires after one hour),
  `command` (same exact operation/context, 24 hours), `session` (same exact
  operation/context and known session, 24 hours), `forever` (no time expiry,
  still bound to policy and context). Explicit matching denial takes precedence;
  a consumed one-time denial does not revoke all future grants. Revoke a
  reusable grant in the monitor to stop future authorizations.
- Approval selection, signature verification, expiry and once consumption are
  serialized with revocation through a SQLite transaction. Revocation affects
  authorizations after that transaction; it does not cancel already granted
  operations. Inline execution and mediated forwarding re-read current policy
  and operation immediately before acting. A hook cannot control what the
  agent executes after return.
- Pending requests expire or are removed on cancellation; request a fresh
  approval rather than attempting to approve an expired monitor item.

#### Upgrading approval state

Schema v8 invalidates legacy v1 approvals (their immutable fields were not all
authenticated) and removes old pending prompts. History and event records are
preserved; request approvals again. Earlier unkeyed context identities cannot
match the keyed authorization identities. `fuse doctor` reports retained stale approvals.
The migration is transactional. Older binaries cannot use upgraded state.

Before upgrading, stop fuse and agents using it, and make a private local backup
of the entire `$FUSE_HOME/state/` directory when `FUSE_HOME` is set, or
`~/.fuse/state/` otherwise, including SQLite WAL/SHM files if present.
Protect the database, secret, and backup with your usual private-file permissions;
do not upload or share them. Do not downgrade by restoring stale grants: if you
must restore recovery state, keep agents stopped until you can use the current binary
and re-request authorization. Never manually edit signatures or schema
versions.

## Enforcement Model by Mode

| Mode | Enforcement | TOCTOU gap? |
|------|------------|-------------|
| **Hook** (Claude Code) | Advisory — fuse classifies, Claude Code executes | Yes — agent controls execution |
| **Hook** (Codex CLI) | Advisory — fuse classifies Bash tool calls, Codex executes | Yes — agent controls execution |
| **Proxy** (MCP) | Inline — fuse intercepts and gates tool calls | No — fuse controls the pipe |
| **Run** (manual) | Inline — fuse classifies, then executes | No — fuse controls execution |
| **Codex shell** (MCP) | Inline — fuse is the shell server | No — fuse controls execution |

In hook mode, the agent respects fuse's classification (exit 0 = allow, exit 2
= block). But fuse cannot enforce this — a modified or misconfigured agent could
ignore the exit code. This is a fundamental property of the hook architecture,
not a bug. Codex native hook mode currently covers Bash tool calls only; when
native hooks are not available, `fuse install codex` falls back to the inline MCP
shell server path.

## Data Retention

- **Event log** (`fuse.db`): stores classification events with command, decision,
  timestamp, agent, workspace. Pruned to 10,000 rows by default (configurable
  via `max_event_log_rows` in config.yaml).
- **Approval records**: stored in the same database, scoped by lifetime.
- **Local storage only**: fuse keeps recorded commands and decisions only on
  your machine for visibility and approvals. It does not transmit them
  externally. Command contents may still include PII such as filenames, email
  addresses, or other user-supplied text. Use `fuse events` to inspect what was
  recorded, and avoid putting sensitive PII directly into commands if that
  matters for your workflow.
- **Credential scrubbing**: a broad set of credential patterns is redacted
  before storage and before sending content to the LLM judge, including common
  API keys, auth headers, cookies, PEM blocks, URL userinfo, and similar secret
  material across command, reason, metadata, and judge fields.

### Configuration integrity and last-known-good policy

When Fuse is enabled, every mediated tool/command requires valid configuration and a valid policy snapshot. Invalid configuration, invalid policy without a usable fallback, or malformed mediated input is rejected rather than evaluated against permissive defaults. Run `fuse doctor` to see the failing file and effective policy state. Explicitly disabled mode remains pass-through; dry-run still does not enforce valid classification decisions, but cannot classify or forward malformed input or invalid runtime configuration.

A genuinely absent policy with neither an LKG nor a prior refresh marker uses built-in rules. If both files disappear but `policy.yaml.lkg.lock` remains, the prior-policy evidence causes an integrity failure rather than a silent reset. A valid primary policy refreshes `policy.yaml.lkg` atomically when `policy_lkg.enabled` (default `true`) is set. A missing, unreadable or invalid primary with a fresh, checksum-valid LKG uses that LKG and reports a warning. The fallback's maximum age is `policy_lkg.max_age_days` (default `7`, permitted range `1`–`365`). An expired, malformed, missing or disabled fallback does not authorize requests. Write a valid `rules: []` or `{}` primary policy to intentionally remove custom restrictions; do not simply delete the primary while a restrictive LKG exists. To reset configuration, use a valid empty mapping (`{}`), not malformed or null YAML. Unrecognized configuration/policy fields and multiple YAML documents are rejected, so update old or misspelled keys rather than assuming they are enforced.

LKG checks detect corruption and invalid policy contents, not a local account able to modify both the policy and its checksum. Refreshes lock `policy.yaml.lkg.lock` across Fuse processes and recheck the current primary bytes before replacing the LKG; a delayed reader cannot overwrite an already refreshed newer policy. If LKG refresh fails or the lock is busy, the valid primary still applies and Fuse reports a warning; the previous LKG is not deliberately truncated. A non-directory or unreadable mode-state path is not treated as an explicit disable. Invalid optional judge settings (mode, provider, thresholds, timeout, trigger decisions and rate) are rejected instead of silently selecting fallback behavior; documented empty/zero defaults remain supported. Runtime checks are request-scoped; the external hook's post-return execution boundary remains unchanged.

## Analysis coverage and mandatory decisions

Analysis status is independent of the four decision tiers. `complete` means the
supported rule and structure analysis completed, not proof of arbitrary code
safety. `unknown_simple` is an unmatched literal command with no observed
incomplete path. `incomplete` means part of the executable or input could not
be analyzed: the minimum decision is APPROVAL, or BLOCKED when a mandatory
block matches. Nested results retain the least complete status and strongest
mandatory decision. In enabled mode neither a permissive policy nor a judge
can lower that floor. Explicit global disabled/dry-run modes remain
non-enforcing as documented above.

Stable evidence IDs contain no source text:

| Code | Meaning |
| --- | --- |
| `known_safe`, `known_risk` | Recognized command or risk heuristic |
| `user_policy`, `builtin_rule` | Matching user or bundled rule |
| `hardcoded_block` | Mandatory blocked rule |
| `unknown_command` | Unmatched literal fallback |
| `dynamic_executable` | Unresolved or empty executable word |
| `dynamic_target`, `dynamic_payload`, `dynamic_context` | Unresolved target, executable text or execution context |
| `unsupported_shell_dialect` | Explicit code in an unmodeled shell dialect |
| `parse_error`, `wrapper_incomplete`, `inline_incomplete` | Parse or nested extraction incomplete |
| `analysis_budget_exhausted` | Input or extraction limit reached |
| `inspection_missing`, `inspection_unavailable`, `inspection_truncated`, `inspection_unsupported` | Referenced file could not be fully inspected |
| `file_inspected` | Supported file scan completed |
| `binary_identity_unverified` | Executable identity verification failed |

Unverified requests requiring approval are limited to one use and bound to the
exact request, resolved working directory, source and session when available. A hook
cannot bind a scoped grant if its cwd is relative or unresolved. Scoped requests
cannot reuse an ordinary cached approval. An MCP proxy without a stable downstream
request identity denies incomplete analysis rather than forwarding under a broad
grant. This does not claim that arbitrary dynamic targets, interpreter input or
shell dialects are fully analyzed. See [shell analysis coverage and limits](SHELL_ANALYSIS.md)
for the supported role-aware subset and request budgets. Ordinary grants use the
context-bound v2 identity and signed envelope documented above.

### Literal output and redirected writes

A single direct `echo` or `printf` with literal arguments, or `cat` consuming a
single quoted literal heredoc, may be classified as data rather than executable
shell. This proof excludes ambiguous wrappers, compound and pipeline execution,
dynamic arguments, and other stdin receivers. It does not erase the actual
redirection targets, URL protections, or explicit restricting user policy.
Relative destinations require a known existing absolute working directory;
otherwise the analysis is incomplete and requires approval. Sensitive output
locations require approval and existing mandatory blocks remain
in force. Static absolute output targets are also checked in nested shell
constructs; dynamic targets retain the mandatory incomplete-analysis floor.
Known standard output devices remain available.

The `sensitive_redirect` evidence code records a recognized sensitive write
target. Path checks are lexical with bounded resolution of existing symlinks,
preserving parent components until filesystem resolution; they cannot enforce
filesystem immutability or determine all foreign runtime
targets. Heredoc Python analysis uses the actual recognized stdin interpreter
and its existing language scanner rather than interpreting Python as shell.
Other interpreter stdin remains incomplete unless supported; scanner signals
can raise the decision but do not establish complete interpretation.

SSH configuration-print commands (`ssh -G`) retain the conservative SSH verdict
when the effective configuration is unknown. A syntactically read-only flag is
not sufficient evidence that all configuration-driven behavior is inert; Fuse
does not execute SSH or read private SSH configuration to prove that here.
