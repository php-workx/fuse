# Fuse Profiles

Fuse uses one profile per installation to set sensible defaults for the judge
caution fallback behavior and handling of unmatched literal commands.

## Profiles

| Profile | Summary |
|---------|---------|
| `relaxed` | Minimal friction. CAUTION logs by default. |
| `balanced` | Judge-enabled default for most users. |
| `strict` | Judge-enabled mode with tighter review on suspicious commands and unmatched literal commands. |

## Behavior

- `fuse install claude` and `fuse install codex` prompt for a profile when run
  interactively.
- `fuse profile` shows the current profile and the effective settings.
- `fuse profile set <name>` updates the active profile in
  `~/.fuse/config/config.yaml`.
- The generated config scaffold documents the `llm_judge` and
  `caution_fallback` and `unknown_command_policy` settings so users can override them if needed.

## Defaults

- Missing `profile` in an existing config maps to `relaxed`.
- Existing configs with `llm_judge.mode: active` resolve to `balanced`.
- `caution_fallback: log` keeps CAUTION as a non-blocking warning.
- `caution_fallback: approve` requires approval for CAUTION when there is no
  successful active judge review (judge off, shadow-only, unavailable, skipped,
  timed out, or failed). A successful active review retains the reviewed decision.

### MCP tool calls

Destructive tool-name prefixes (such as `delete_` and `destroy_`) classify
as APPROVAL rather than CAUTION. The earlier CAUTION default assumed a
contextual judge review, which is not available in the MCP proxy. This is a
structural classification, not a mandatory floor: explicit user rules and
the optional hook judge retain their existing non-mandatory decision behavior,
and neither can lower mandatory analysis floors. A name-based SAFE
classification is not proof of read-only behavior.

The MCP proxy applies the configured CAUTION fallback to the structural
decision without invoking an LLM judge; `caution_fallback: approve` therefore
holds CAUTION calls for approval even when the profile's judge is active.
It revalidates the effective decision and bound policy/operation context
before forwarding an allowed or approved request. Dry-run still only observes.

## Unknown commands and incomplete analysis

- `unknown_command_policy: allow` (relaxed, balanced and custom defaults) retains
  the previous SAFE fallback for simple unmatched literal commands.
- `unknown_command_policy: log` raises that fallback to CAUTION and respects
  `caution_fallback`.
- `unknown_command_policy: approve` (strict default) requires approval for simple
  unmatched literal commands. Existing strict installations therefore review
  commands lacking a matching rule; set an explicit override to retain the old
  fallback. A specific user allow rule can cover a resolved literal command.
- Incomplete analysis requires at least APPROVAL in every enabled profile;
  allowing unmatched literals, tag overrides, or an optional judge cannot lower
  the minimum. Unknown or incomplete requests that require approval use an
  exact-context, one-use grant rather than reusable approval scopes.

The `fuse test classify` command reports analysis status and evidence codes as
well as its structural risk tier. See [Trust model](TRUST_MODEL.md) for what
these statuses mean. Disabled and global dry-run mode retain their explicit
non-enforcing behavior.
