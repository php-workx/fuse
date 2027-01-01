# Fuse weekly release train

Regular release checkpoint: Friday (Europe/Berlin). Release sooner when an exact candidate is verified, especially v0.4.0. These dates are targets, not a reason to waive safety or quality checks. Ronny approved the web console screens and requested moving the complete feature to v0.4.0 on January 1, 2027; this supersedes the earlier order.

| Target / checkpoint | Version | Primary deliverable | Acceptance evidence |
|---|---|---|---|
| 2027-01-08 or earlier | 0.3.0 | Harness coverage and fail-closed hooks | Installer and doctor fixtures, per-call integration contracts, live benign canaries on pinned available Claude/Codex versions; limitations explicit |
| ASAP after 0.3.0; Jan 15 checkpoint | 0.4.0 | Full local web console | Loopback-only authenticated React/Mantine dashboard, live events, stats, notification opt-in, signed approval/denial and grant history/revocation; exact identity, expiry, anti-replay, concurrent clients, cross-platform and Go-only install tests |
| 2027-01-22 | 0.5.0 | MCP identity and schema trust | Bind approval to server/tool/schema identity; detect schema drift; test fake downstream and list changes |
| 2027-01-29 | 0.6.0 | Self-protection and coverage/drift monitoring | Detect stale/missing registrations and integrity drift, with clear corrective diagnostics |
| 2027-02-05 | 0.7.0 | Production-aware context | Resolve account, cluster, namespace, workspace or remote without trusting labels alone; fail safe when unresolved |
| 2027-02-12 | 0.8.0 | Secret-flow protection | Bounded local correlation, synthetic secrets, no raw secret retention or external transmission |
| 2027-02-19 | 0.9.0 | Composable rule packs | Versioned schema, deterministic precedence, original paired fixtures and license provenance |
| 2027-02-26 | 0.10.0 | Multi-agent and unattended safety | Scoped approval budgets and expiry, isolation, replay and concurrency tests |
| 2027-03-05 | 0.11.0 | Additional harness and native Windows verification | Real supported-host test matrix with versions and observable outcomes; no cross-build-only runtime claims |
| 2027-03-12 | — | Stabilization buffer | Resolve verified carryover and release if warranted; no artificial minor bump |

Monday: lock a small scope based on current evidence, upstream review and dependencies. Tuesday–Thursday: test-first implementation and independent review. Throughout the week (Friday is a checkpoint): ship only exact reviewed versions with all CI, Sonar, CodeQL, coverage, package and Homebrew gates satisfied; otherwise roll unfinished work forward. Semantic version indicates shipped change, not the calendar. No empty releases. Record execution tasks in epos.

Keep the pending v0.2.0 release candidate isolated until its stable tag and tap are verified; stage this release in separate branches and revalidate against the actual release commit. Maintain a fortnightly upstream review, using compatible code only with documented provenance; restrictive projects are documentation-only references.


## Local web interface direction

Build a local browser-based alternative to `fuse monitor`, not a hosted service. Use the approved React + TypeScript + Vite + Mantine + TanStack Query frontend embedded into a single Go executable serving responsive assets via `net/http`; use a bounded authenticated SSE-framed fetch stream for live activity and statistics. Stage A displays current decisions, trends, pending approvals and optional browser notifications. Stage B adds authorized approval/denial with the same signed approval authority and request identity as TUI, plus grant history and revocation. Both internal stages ship together in stable v0.4.0. Begin isolated development after the v0.3.0 scope is stabilized, publish immediately once both stages and predecessor release/tap are verified; January 15 is a checkpoint, not a minimum date. No public Stage A release. See the [approved design and implementation plan](https://github.com/php-workx/fuse/tree/design/web-console-review/docs/superpowers). A browser dashboard is not an enforcement mechanism on its own.

Default to loopback only, no remote access. Require an authenticated local browser session, short-lived launch credentials and strict Host/Origin checks and CSRF protection. No GET approvals or unauthenticated WebSockets/SSE; no raw secrets in URLs, browser storage, logs or notifications. Validate pending state, exact identity, expiry and one-time consumption on the server. Provide explicit notification opt-in, clear offline/suspended status and safe shutdown; no external push service. Test hostile web origins, stale/replayed requests, simultaneous TUI/web approval, cross-platform launch, and session expiry. Follow the approved threat model and one-time terminal pairing/session bearer design. Preserve the existing Go-only source install with deterministic embedded assets and separate clean-module and native-package smoke. Verify exact interfaces against v0.3.0 and preserve read-only mode.
