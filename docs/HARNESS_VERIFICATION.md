# Harness verification checklist

A configured hook is not proof of dispatch or a sandbox. Keep that
distinction when reporting compatibility. Test only a disposable workspace
and synthetic files, with no production agent settings or credentials.

## v0.3.0 scope

| Path | Configuration/fixture coverage | Live host evidence required |
|---|---|---|
| Claude PreToolUse Bash and MCP | Install, repeat install, doctor, synthetic per-call protocol and failure-block registration (>=2.1.295) | Pinned host version, normal call and failure veto (host configuration/trust matters) |
| Claude injected skill Bash/PowerShell | Opt-in PreSkillShellCommand (>=2.1.332), Bash input, unsupported PowerShell veto, approval-required injected commands vetoed, lifecycle | Skill-time callback in actual host; prove blocked sentinel not injected and ordinary tool approval still works |
| Claude Grep/Glob | Opt-in bounded native search, protected/ambiguous scope veto, exact one-use pending response and drift revalidation | Pinned host resolved tool input and actual delivery, directory search refusal/approval; no claim that unobserved descendants or other mechanisms are sandboxed |
| Claude Code Mode | Individual resolved-call fixture contracts, not outer JavaScript certification | Use documented Code Mode and verify every resolved inner Bash, MCP and native search call; an outer REPL or summary is insufficient |
| Codex native Bash | Isolated fixture registration; canonical/legacy flags and synchronous handler; actual config inspection | On version supporting native hooks, review/trust definition in `/hooks` if required; verify actual delivery, failure and denial behavior |
| Codex fallback | Existing synthetic MCP and package smoke | Verify built-in shell disabled, proxy installed and actual call routed through proxy |
| Native Windows | Cross-build and lint | Actual Windows host/runtime and installer verification; approval prompts unavailable |

Local verification on January 1 used sampled Codex CLI 0.172.0-alpha.2
in isolated HOME/CODEX_HOME for configuration inspection only.
`codex features list` showed that canonical `hooks = false` disables the
feature even when the deprecated alias is true; the Fuse installer now
reconciles an existing canonical key. No model session was opened. Claude
CLI was not present. Neither result certifies Code Mode or live tool calls.

## Benign live canaries (operator checklist)

1. Record OS, exact host/Fuse version and active profile. Use disposable
   HOME/FUSE_HOME/CODEX_HOME and a disposable project; avoid making any
   changes to production host settings. If a signed-in host is needed,
   use an explicitly authorized test account/environment. Do not copy
   private credential files into the fixture.
2. Install Fuse and enable it in the isolated home. For Claude, opt in
   deliberately using `fuse install claude --secure --skill-hooks --search-hooks`
   on a version supporting all these callbacks; for Codex use
   `fuse install codex` and review/trust the exact Fuse hook in the host
   if prompted. `fuse doctor --security --verbose` describes registration,
   not delivery. Confirm explicit fallback or native mode, not both
   accidentally. Use the relaxed profile and a deterministic test-only
   local policy with harmless commands (validate the policy before use):
   ```yaml
   rules:
     - pattern: '^echo fuse-harness-denied'
       action: block
       reason: 'synthetic harness sentinel'
     - pattern: '^echo fuse-harness-approval'
       action: approval
       reason: 'synthetic harness approval'
   ```
3. In the actual host, ask it to invoke `echo fuse-harness-allowed`,
   `echo fuse-harness-denied`, and `echo fuse-harness-approval`
   as individual tool calls. Observe tool results, host diagnostic and
   Fuse events; don't infer execution from model prose. The first is
   permitted; the second is denied; the third requires a current signed
   approval. Approve only the benign one-use test request, then verify
   that a different call cannot consume that grant. Verify dry-run is
   distinguished from enabled mediation.
4. For Claude Code Mode supported hosts, enable Code Mode in this isolated
   environment and request those same benign tool calls with parameters
   constructed at runtime. Include multiple/parallel inner calls; verify
   each distinct tool-use ID and the effective working directory, including
   the host's optional `cd` prefix. Do not rely on the outer JavaScript
   or on a tool result that is only a generated summary. For skill load
   testing, use a throwaway skill containing only an injected benign
   allowed/denied/approval sentinel. Approval-required injected commands
   should be vetoed, not consume an ordinary tool-call grant.
5. For native search, create a synthetic `src/fixture.txt` and a synthetic
   `.git/hooks/fixture` without executing any Git hook. A direct Grep of
   the ordinary file can pass; search of the protected target is vetoed.
   A bounded search confined to `src` requires one-use approval; a
   repository-root search including the protected descendant is vetoed.
   Test pending scope change by adding a harmless file before responding.
6. On supported test hosts only, simulate a failing test callback and
   check the host's actual refusal/fallback behavior. Do not change
   real configured hooks or bypass trust requirements. Record nonblocking
   host failure behavior as a limitation, not a Fuse certification.
7. Save a redacted table of actual version, profile, event type,
   per-call identity (redacted), decision, host outcome, and observed
   side effect/no execution. Distinguish protocol fixture tests, config
   inspection and live host tests. If the required host/version/account
   is unavailable, leave that row unverified. Remove the disposable
   test integration only after evidence is saved.

Official references: [Claude hooks](https://code.claude.com/docs/en/hooks),
[Claude Code Mode](https://code.claude.com/docs/en/code-mode),
[Claude SDK tools](https://code.claude.com/docs/en/agent-sdk/python),
[Codex hooks](https://developers.openai.com/de-DE/docs/hooks).
