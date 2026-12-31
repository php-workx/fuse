# Fuse weekly release train

Target release day: Friday (Europe/Berlin). These dates are goals, not a reason to waive safety or quality checks. A smaller, complete release is preferable to shipping unverified security behavior.

| Target | Version | Primary deliverable | Acceptance evidence |
|---|---|---|---|
| 2027-01-08 | 0.3.0 | Harness coverage and fail-closed hooks | Installer and doctor fixtures, per-call integration contracts, live benign canaries on pinned available Claude/Codex versions; limitations explicit |
| 2027-01-15 | 0.4.0 | MCP identity and schema trust | Bind approval to server/tool/schema identity; detect schema drift; test fake downstream and list changes |
| 2027-01-22 | 0.5.0 | Self-protection and coverage/drift monitoring | Detect stale/missing registrations and integrity drift, with clear corrective diagnostics |
| 2027-01-29 | 0.6.0 | Local web dashboard | Loopback-only authenticated read-only dashboard, live event stream, approval queue, stats and opt-in browser notifications |
| 2027-02-05 | 0.7.0 | Web approval parity | Same signed approval service as TUI, exact request identity, anti-replay, expiry, denial, CSRF/Origin/Host protection and concurrent clients |
| 2027-02-12 | 0.8.0 | Production-aware context | Resolve account, cluster, namespace, workspace or remote without trusting labels alone; fail safe when unresolved |
| 2027-02-19 | 0.9.0 | Secret-flow protection | Bounded local correlation, synthetic secrets, no raw secret retention or external transmission |
| 2027-02-26 | 0.10.0 | Composable rule packs | Versioned schema, deterministic precedence, original paired fixtures and license provenance |
| 2027-03-05 | 0.11.0 | Multi-agent and unattended safety | Scoped approval budgets and expiry, isolation, replay and concurrency tests |
| 2027-03-12 | 0.12.0 | Additional harness and native Windows verification | Real supported-host test matrix with versions and observable outcomes; no cross-build-only runtime claims |

Monday: lock a small scope based on current evidence, upstream review and dependencies. Tuesday–Thursday: test-first implementation and independent review. Friday: ship only exact reviewed versions with all CI, Sonar, CodeQL, coverage, package and Homebrew gates satisfied; otherwise roll unfinished work forward. Semantic version indicates shipped change, not the calendar. No empty releases. Record execution tasks in epos.

Keep the pending v0.2.0 release candidate isolated until its stable tag and tap are verified; stage this release in separate branches and revalidate against the actual release commit. Maintain a fortnightly upstream review, using compatible code only with documented provenance; restrictive projects are documentation-only references.


## Local web interface direction

Build a local browser-based alternative to `fuse monitor`, not a hosted service. Prefer a single Go executable serving embedded responsive assets via `net/http`; use Server-Sent Events or an equivalent bounded stream for live activity and statistics. The read-only milestone displays current decisions, trends, pending approvals and optional browser notifications. The second milestone allows authorized approval/denial with the same signed approval authority and request identity as the TUI. A browser dashboard is not an enforcement mechanism on its own.

Default to loopback only, no remote access. Require an authenticated local browser session, short-lived launch credentials and strict Host/Origin checks and CSRF protection. No GET approvals or unauthenticated WebSockets/SSE; no raw secrets in URLs, browser storage, logs or notifications. Validate pending state, exact identity, expiry and one-time consumption on the server. Provide explicit notification opt-in, clear offline/suspended status and safe shutdown; no external push service. Test hostile web origins, stale/replayed requests, simultaneous TUI/web approval, cross-platform launch, and session expiry. Threat-model and choose the exact browser authentication scheme before implementation.
