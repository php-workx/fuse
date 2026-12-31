# v0.3.0 harness coverage design

Goal: make visible, version-specific guarantees about actual host delivery of Fuse-mediated calls. Do not equate hook registration, mocked protocol tests or outer code inspection with a sandbox or live harness certification.

Approach: extend the existing Go installer, doctor and hook adapters; exercise real entry points in isolated test homes. An outer-code static scanner alone cannot know dynamically computed tool inputs, and rebuilding a general sandbox is out of scope. Use documented host event semantics and preserve the existing classifier, approval and audit boundaries.

First slice: configure Claude-owned registered command hooks to block on failure (`onFailure: block`, supported by Claude Code >=2.1.295). Do not alter unrelated hooks or Codex configuration. Ensure these owned handlers are synchronous; doctor distinguishes missing/legacy/nonblocking settings from configured failure blocking without asserting live host support. Document the version floor and manual live verification. Avoid making older versions or unavailable harnesses appear certified.

Next slices: investigate documented `PreSkillShellCommand` (>=2.1.332), secure native Grep/Glob semantics and Code Mode resolved inner calls. Ensure any new handler's actual inputs are classified, not silently allowed by current unknown-tool behavior. Use representative official event schemas, real benign sentinel operations, protected-path fixtures, no real secrets or destructive execution. Verify in independent isolated hosts if a usable CLI/account is available; clearly label unavailable versions/OSs as unverified. Only register a matcher once its adapter, failure behavior, upgrade/uninstall, doctor, test and docs agree.

Sources: [Claude hooks](https://code.claude.com/docs/en/hooks), [Claude Code Mode](https://code.claude.com/docs/en/code-mode), [Codex hooks](https://developers.openai.com/docs/hooks). Recheck contract versions before implementation. This design deliberately does not enable broad wildcard hooks or claim interception of an operation absent from the host callback.
