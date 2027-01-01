# Fuse Web Console Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. **Owner approved framework and screens; v0.4.0 is next after v0.3.0.** Rebase path/interface assumptions on the stabilized v0.3.0 baseline before coding; use isolated branches and reverify on actual predecessor release before merge. Stage A and B are internal work increments, not separate stable releases.

**Goal:** Deliver a local, secure, responsive web alternative to Fuse's TUI, with live monitoring and complete signed pending approvals in v0.4.0, as soon as fully verified after v0.3.0.

**Architecture:** Go `net/http` server in the existing binary embeds Vite static assets. A shared monitor read/response service fronts the existing local database and approval manager; React never evaluates policy or constructs grants. A bounded authenticated change stream drives query invalidation, with explicit stale/error states.

**Tech Stack:** React, TypeScript, Vite, Mantine (Core/Hooks/Charts), TanStack Query, React Router, CSS Modules; Go/Cobra/net/http/embed/SQLite; Vitest, React Testing Library, Playwright, axe-core. Approved framework direction. See [design](../specs/2027-01-01-web-console-design.md).

## Global constraints

- Source CLI, TUI/native, policy, hook/run hot path, mandatory floors, signing/verification and one-use semantics stay compatible. No side-effect route in Stage A except auth/logout/local reveal.
- Bind literal `127.0.0.1` only; default OS-assigned ephemeral port, optional explicit port, no wildcard, hostname, LAN, external CORS or proxy; no external telemetry/remote services.
- Pairing 256-bit single-use code 2 min, 5 failures/min, bearer 256-bit, inactivity 15 min and absolute 8h; sessionStorage same origin only, no raw data persistence; no credentials in URL, logs, CLI args, notification, export or DOM markup.
- Strict CSP without unsafe-inline scripts/eval, no user HTML. Authenticated requests enforce exact Host, Origin for POST, bearer, Fetch Metadata when present; no CORS, frame-ancestors none; bounded input/read/output/streams and safe generic errors.
- Pending displayed with expiry, authenticity and scope allowances from server; no actionable incomplete/truncated review; approve once default, deny once, only permitted reusable scope after explicit choice. Response uses existing Manager.CreatePendingApproval path and DB atomic matching; no arbitrary command grants. No automatic mutation retry/optimistic success; runtime consumes independently.
- Stage A read-only all users, Stage B explicit `--read-only` remains. Session expiration/offline/pending gone/competing client disables actions. No policy/config mutation, notifications actions, bulk approval, PWA push, cloud service or remote listener.
- Bounded API default list 50 max 100; bounded worker pending 250–500ms, summary 2–5s, status 15–30s, heartbeat 5s, stale after 10s; stream cap 4 per session and 16 global; cancellation/backoff and full refresh on gap.
- Safe exports preserve v2 existing schemas/allowlists; local detail explicit, HMAC/decision key never in DTO, commands never in notifications. Unknown/legacy/dry-run remain distinct; judge agreement not correctness.
- Full packaged app and Go-only tagged source install without Node. Deterministic pinned bundle tracked and freshness/hash/license checks; existing Go and Sonar quality gates unchanged. Authored TypeScript covered by lint, tests and Sonar LCOV; no fake implementation or static passing tests.
- Release target is ASAP after verified v0.3.0, with January 15 a checkpoint not a deadline or minimum date. No public Stage A release. Use isolated feature branches; this docs-only branch is not automatically merged. No gate relaxation.

## Review focus

1. **Cross-origin loopback:** malicious site/other localhost port/DNS-rebinding cannot pair, read, stream, approve or frame. Task 3/9.
2. **Display/authorization desynchronization:** tampered/expired signed row, replacement with same request ID, network loss, TUI/TTY competing responses; must never issue a stale grant. Task 2/8/9.
3. **Privacy and hostile text:** raw secret-bearing command/ANSI/bidi, renderer injection, accidentally copied hidden key; notifications/error paths and safe export exclude. Task 2/3/5/6/8/9.
4. **Build:** CI snapshot works but tagged module missing embedded frontend; test both with Node removed and native packages. Task 1/7/10.
5. **DB contention/degraded stream:** missing DB or secret, 100k rows and concurrent inserts, restart/slow subscriber, log pruning; no blocking hook or fabricated current state. Task 2/4/5/7/9.

## Module/file map (proposed)

- `internal/webui/server.go`, `auth.go`, `middleware.go`, `assets.go` — server/listener, authentication/session lifecycle, HTTP security, embedded assets.
- `internal/webui/api/{dto,read,approvals,stream,errors}.go` — strict request/DTO/pagination/response and change stream, no direct signing. Avoid package cycles; service interface in webui and concrete adapters in internal/monitor.
- `internal/monitor/{read,pending,response,health,export}.go` — shared monitor use cases, read models, verified pending snapshots, delegation and response auditing.
- `internal/db/{web_queries,web_queries_test}.go` — bounded time ranges, cursor, revision/counts queries; existing schema/migration only if proven necessary and reviewed.
- `internal/approve/{manager,hmac}.go` — narrow exported verification/scope methods using existing private helpers; test in package. Existing pending transaction preserved.
- `internal/cli/web.go`, help/group wiring; `internal/tui/approvals_view.go` consumes shared response service in Stage B without changing TUI behavior.
- `web/{package.json,package-lock.json,vite.config.ts,tsconfig.json}`, `web/src/{app,api,components,features,styles,test}/`; `web/tests/e2e/`; `internal/webui/dist/` generated embed, bounded static files and license notices.
- `docs/schemas/web-api-v1.yaml`, `docs/WEB_CONSOLE.md`, `docs/TRUST_MODEL.md`, README/QUICKSTART/CHANGELOG; justfile, CI, GoReleaser, Sonar configs. Existing exported CLI formats remain compatible.

## v0.4.0 Stage A — Read-only local console (internal increment)

### Task 1 (Mon): Reproducible app shell and embedded distribution

**Files:** frontend package/lock, Vite config, strict TS, Mantine CSS modules/AppShell, Go embed package, justfile, CI workflow, license manifest.
**Interfaces:** `webui.Assets() fs.FS` exposes only bundled output; `just web-build` generates `internal/webui/dist`; `just web-check` typecheck/lint/unit/build verification; `web/src/app/App.tsx` includes route shell and read-only review banner.

- [ ] First test no-Node build: Go embed asset test expects index + hashed script/css, no dynamic path traversal; frontend test shell includes Overview/Approvals/Activity/Statistics/Integrations/Settings nav and read-only state.
- [ ] Run Go and frontend test red; set compatible pinned stable tools, npm ci, generate app bundle and vendor notices, verify offline assets and no CDN references.
- [ ] Implement clean deterministic build compare, prevent stale bundle and ensure module zip includes files; explicit output directory; no placeholder UI.
- [ ] Run `just web-check`, `go test ./internal/webui/...` and CGO-disabled cross builds for all targets. Verify clean Go-only `go install` from local module proxy fixture without Node and normal checksum rules; release candidate later tests actual tag.
- [ ] Commit shell/source/bundle/tests only, verify generated asset diff tied to source.

### Task 2 (Mon–Tue): Typed read service, privacy projection, pending verification

**Files:** monitor read/pending/export/health, db web_queries and tests, approve narrow verified-read methods, existing CLI export refactor compatibility tests, OpenAPI.
**Interfaces (draft):** `Reader.Summary(ctx, Range) (Summary, error)`, `Reader.Events(ctx, EventQuery) (EventPage, error)`, `Reader.Status(ctx) (Status, error)`, `Reader.Pending(ctx, PendingQuery) (PendingPage, error)`, `Reader.PendingDetail(ctx, handle) (PendingDetail, error)`; verified snapshot internal-only, not serialized. Stream reads revision tokens separately.

- [ ] Test red fixture: 100k synthetic rows + simultaneous inserts; 50 records max by stable ID cursor, no duplicates across insertion, allowlisted filter, UTC window boundaries, legacy/unknown/dryrun handling; count approval-required effective policy not approval grants. List missing DB -> empty/setup, schema mismatch -> explicit unavailable without migration; connect query-only without invoking existing OpenDB migration/creation path.
- [ ] Test signed request full verification; tamper expiry/action/source/context/HMAC, stale/expired/unsigned not actionable, no raw signing fields. Test scrub/inert display, ANSI/bidi/long text, sensitive safe export, source/agent labels. Existing CLI v2 output byte/semantic contracts remain compatible.
- [ ] Implement bounded context queries and projections; factor shared normalization/export helpers out of CLI (not broaden export). Aggregate with explicit denominators, range/legacy semantics and allowlisted labels. Reuse structured doctor checks without side effects, current posture not inferred live coverage. Verified pending view checks HMAC not just presence; missing secret disables details, no secret creation.
- [ ] Run targeted DB/approve/monitor/CLI tests and race concurrency; query plans and matched 100k-row benchmark, p95 per design, check no migration or hook latency regression.
- [ ] Commit narrow read service and schema, review against existing trust model.

### Task 3 (Tue): Local server, pairing and security boundary

**Files:** webui server/auth/middleware/assets and tests, API read/DTO/error, cli web/help, documentation for launch.
**Interfaces:** `Server.Run(ctx, Options) error` options port/readOnly/openBrowser; `NewHandler(deps) http.Handler`; authenticated API private route group, tokenless SPA shell, explicit pairing POST; `Options` disallows listener override. No web mutation endpoint in this milestone.

- [ ] Test red with httptest and real loopback sockets: only literal loopback, refuse bad Host/peer/forwarded headers and foreign/missing/null Origin on POST; reject absent/expired/invalid bearer, foreign Fetch Metadata/OPTIONS, replay/multi-submit pairing, blocked/expired sessions, rate-limit, body cap, traversal and wrong method. Test no raw tokens in logs, headers or URL; no cookie, no CORS, no-store, CSP/nonce, clickjacking, script injection payloads rendered as escaped strings.
- [ ] Implement single-use terminal pairing, concurrency-safe session memory/token hash, server session expiry/logout, foreground Ctrl-C, local safe launcher and tokenless manual URL; explicit non-tty safe policy. Serve only whitelisted asset paths; no open debug routes. Use context timeouts, max headers/body and per-route bounds.
- [ ] Implement DTO/contract routes using reader, fail-closed read-only capability and proper HTTP status; generic errors, private detail explicit reveal, no direct DB writes. SessionStorage bearer only in frontend, memory fallback; all other fetched data in bounded ephemeral state.
- [ ] Run unit, race and integration tests plus actual `fuse web --no-open` from built binary against isolated DB; assert no external network; paired GET succeeds, unauthenticated GET fails, all approval writes absent/rejected.
- [ ] Commit server/auth/read-only slice. Independently security-review exact handler.

### Task 4 (Wed): Live change stream and resilient local notifications

**Files:** webui API stream/broker, monitor revision worker, frontend API stream/TanStack query hooks, Notifications component/tests.
**Interfaces:** `ChangeFeed.Subscribe(ctx, session) (chan Invalidation, error)`, SSE-framed `{epoch, sequence, changed, server_now}`; authenticated streaming fetch and refetch callbacks. Session idle expiring closes stream even without UI logout.

- [ ] Red tests: multi-process inserts trigger event/pending invalidations; no sensitive fields; 4/16 stream caps, slow reader bounded, sequence gap/full refetch, logout/expiry/shutdown close; missing DB recovery, pruning, restart; browser disconnect/stale after 10s; no duplicate notification, deny/unsupported browser permission fallback.
- [ ] Implement one bounded poll worker, coalescing change frames, heartbeat, cancellable streaming and fallback request polling. Respect active/idle limits. UI marks stale and clears disabled actions; reconnect backoff+jitter.
- [ ] Use Mantine notifications/in-app drawer; opt-in browser system notices on user gesture, generic category and count only, click focuses local console. No approval action; no persistent push. Explicit ephemeral-port permission caveat. Light/dark/system pref and reduced motion.
- [ ] Verify 100k-row load + 2 tabs, pending visible p95 ≤ 1s, no regression in existing classifier budget. Browser test offline/start/stop, permissions denied/available and generic text; no claims about tab-closed notices.
- [ ] Commit live/read-only stream.

### Task 5 (Wed–Thu): Overview, activity, statistics and pending queue

**Files:** feature overview/activity/statistics/approvals, DTO TS type generation, shared RiskBadge/Freshness/Empty/Error/CodePreview components, query hooks and tests.
**Interfaces:** route paths `/`, `/approvals`, `/activity`, `/statistics`; no sensitive detail in URL, data fetch typed via central API client. Chart includes table fallback; review mockup PDFs as visual reference.

- [ ] Red component tests for all states; correct 1,284 synthetic count breakdown, approval-required vs human response, unknown/dry-run and judge agreement labels, empty/loading/error/stale. Filter changes invalidate cursor, dedup events, no raw field in URL/export; select request/detail and read-only handoff.
- [ ] Implement Mantine dashboard, queue, activity table and inspector, charts, sync-state and time ranges; capped server queries; accessible keyboard/focus/no color-only risk. No in-app approve button in Stage A (disabled mock handoff labels clearly read-only). Explicit local reveal only and escape control/bidi text.
- [ ] Add responsive nav/cards/tables, 375px/768px/1440px viewport, light/system/dark; test keyboard navigation/dialog focus and axe. Compare charts to source summary fixtures; no fake/static production data.
- [ ] Run `npm run test`, typecheck/lint, browser tests for filtering/pagination/queue and safe export. Visual check both themes and narrow screen; commit.

### Task 6 (Thu): Settings, health, help and privacy

**Files:** status/integrations/settings routes, local preferences, docs/WEB_CONSOLE.md, README quickstart and trust model.
**Interfaces:** health reads structured doctor data, explicit "configured vs live certified" fields; session logout; local prefs for theme/notices/sound only. No raw configuration and no policy mutations.

- [ ] Test red enabled/dryrun/disabled, last-known-good/invalid, missing DB/secret, integration configured but unverified, unsupported/denied/system notices, session expiry and logout clear cache; privacy-safe diagnostics contain no session credentials or command/path/user response bodies.
- [ ] Implement settings and health screen with read-only config guidance, generic notification prefs and state changes; privacy defaults, clear errors. Add no remote access/closed tab caveat and local pairing instructions. Ensure contrast, responsive and accessible.
- [ ] Run unit/browser tests and compare mockups; verify no hidden write routes and disabled UI state. Commit.

### Task 7: Evaluation and internal Stage A acceptance gate

- [ ] Run all new checks and existing `just dev`, Go race/vet/lint/budgets, vulnerability/secret scan, frontend tsc/ESLint/Vitest/Playwright+axe, TS LCOV and Go coverage, CodeQL, Sonar, Codecov; no suppressions. Native Chrome/Firefox/WebKit where supported and Windows/macOS/Linux package smoke; document gaps and defer affected release claims.
- [ ] Verify paired read-only local package installed via GoReleaser snapshot (all six target builds) and separate clean Go-only module install; strict checksum manifest and formula upgrade path. Browser no external network.
- [ ] Measure normal overview GET p95 ≤200ms, pending visibility p95 ≤1s, initial load ≤2s on named host, gzip JS/CSS goal ≤500KiB and embedded ≤2MiB, no sustained >10% matched hook regression and classification p95 <150ms; measure rather than claim.
- [ ] Independent whole exact branch review, address every valid review finding and retest. Check docs privacy/read-only/notifications caveats, CHANGELOG, verified release target and existing release blocker. Complete Stage A internal acceptance only when all applicable gates actually green; do not publish or tag Stage A. Advance to Stage B when accepted.

## v0.4.0 Stage B — Approval parity (complete user-facing release)

### Task 8 (Mon–Tue): Shared signed response service (TUI + web)

**Files:** monitor response/pending, approve manager tests, DB approval tx tests, TUI approvals view/tests and recommendations queries, web API approval routes.
**Interfaces:** `Responder.Respond(ctx, sessionHandle, displayRevision, Decision, Scope, Origin) (ResponseReceipt, error)`; switch origin internal constant not browser trusted. Generator `VerifyDisplay(pending)` derives capabilities; service holds exact snapshot, uses `Manager.CreatePendingApproval`, existing DB exact-row transaction. `Responder.Revoke(ctx, grantHandle, revision) error` calls shared existing revocation with verified current record, no new all-command signing. Receipt only durable response recorded; runtime claim observed later.

- [ ] Red tests: legitimate once approval/deny via web and TUI, verified command/session/forever if allowed; incomplete+unknown session scope restriction; expiry race at commit, changed valid signed row same ID, HMAC tampering, malformed scope, stale display revision/foreign session, duplicate POST, two browsers, TTY/TUI vs browser, denial precedence, cancellation and revalidation on consume. Exactly one grant/response, no future reusable once, no arbitrary grant; serialized revoke/consume. Read-only switch rejects all mutations. Audit failure after commit returns known commit/uncertain observation safely, no retry. Recommendation SQL includes verified shell web only; legacy/MCP/native/tampered excluded.
- [ ] Extract reusable service without altering HMAC envelope/decision-key/DB rules or mandatory floors. Use opaque session-bound display handles/revisions and server-side exact snapshot matching; no browser-supplied action or key. Default once; require explicit selection of scope. Use existing manager for signed response; transaction matches full row and expiry. Preserve TUI provenance and semantics, add allowlisted web audit with verified action kind; if audit cannot be transactional, clearly indicate committed response vs missing observation.
- [ ] Add authorized `response`/grant history/revoke routes with strict JSON/status, server capability gates and replay protection. API response must not expose HMAC or authorization key. Tests validate actual signed grant consuming through real manager and shell/MCP classification-only inert fixture, no dangerous execution.
- [ ] Run approve/db/tui/monitor/API races, regression golden and integration; review exact diff independently. Commit.

### Task 9 (Wed–Thu): Approval review interaction and adversarial end-to-end

**Files:** approvals page/details, reveal/scope/modal, response receipt/history/revoke and alert states, stream integration and Playwright E2E.
**Interfaces:** `usePendingDetail(handle)` returns actionable revision/scopes; `useRespond` no retries; route capability `canRespond`, server clock freshness, explicit safe reveal. On grant result invalidate pending/history/summary; never optimistic approval. Use structured receipts.

- [ ] Red tests: exact request/details; default once and explicit deny; reusable scope confirmation; disabled scoped/unknown session/forever when not allowed; unreadable/truncated review prevents approve; navigation/keyboard/escape do not submit. User clicks once, result commits, then mock/runtime consumes; TUI resolves elsewhere or request expires while modal open → disable, 409/410; server commit+connection drop → uncertainty and refresh no retry. Browser offline/reconnect with stale data, read-only switch, logout/expiry clear detail.
- [ ] Implement approved screen, compact queue with oldest-first and timing, explicit verification, exact review only local reveal, no implicit broad grant/no bulk approvals. Request revocation confirmed and honest if consumed. Accessible dialog/labels, focus return, neutral pending status, caution on forever. Preserve full detail text and visible escapes, render untrusted strings only as escaped text nodes (never injected HTML/attributes); no raw strings in URLs, browser storage or logs.
- [ ] Adversarial end-to-end run against isolated real binary and test DB: hostile page on different loopback port cannot read/submit, wrong Host, invalid Origin, session replay and concurrent POST; tampered DB row and incomplete action refused; no script injection or external requests; notification click only opens console; original runtime definitions unchanged. Integration test normal CLI/TUI continue with browser open/closed.
- [ ] Browser run across Chromium/Firefox/WebKit and responsive sizes both themes; keyboard/axe; verify p95 submission-to-commit ≤250ms excluding human/runtime. New state screens reviewed against mockups. Commit.

### Task 10: Complete v0.4.0 release certification

- [ ] Entire Stage A acceptance gate unchanged plus exact approval-focused tests, audit and recommendation semantics, race/replay/expiry counters, read-only mode and runtime consumption. Verify all gate outputs against exact artifact/PR SHA, independent reviewer and no unresolved comments.
- [ ] Verify packaged and Go-only source install with approval feature, native smoke (where available), release assets and Homebrew formula checks. Native/Windows unsupported claims explicitly noted; no shortcuts or skipped security gate.
- [ ] Document signed approval behavior, scope/expiry, pairing and session timeout, stale/offline states, no remote access, user-impact of generated bundle and verification evidence. Changelog/release notes and roadmap update.
- [ ] Merge/release only fully verified with owner-approved design and standing release authorization; if any mandatory assumption fails, keep web approvals read-only and defer launch rather than weakening approval/security controls.

## Proposed acceptance summary

Demo: start `fuse web` from installed single binary → pair locally → see current stats and pending from isolated real Fuse process → review request in the internal read-only increment and use monitor; in full v0.4.0, submit once or deny via web → runtime consumes signed grant, conflicting client sees nonactionable stale/retired row → notifications show generic count, no raw details; stop browser/server and verify Fuse remains operational. Verify Go-only install and package separately. Every release gate is evidence-based; session/local-only security and live coverage caveats are never hidden.

## Approved direction and validation decisions

1. Visual direction and navigation approved; compact dark-first with light/system mode.
2. Both increments deliver together as v0.4.0 next after v0.3.0. Ship as soon as fully verified, ahead of the January 15 checkpoint if feasible.
3. Use terminal pairing once per short authenticated session and browser-open notification support as the initial local-only behavior; verify UX in end-to-end testing. Remote mobile/persistent external notifications remain separate.
4. Preserve approved screens; policy editor and remote provider management deferred until their trust/API designs are approved.

**Next action:** finalize exact implementation interfaces against stabilized v0.3.0 and start Stage A in its own branch as soon as possible. Advance Stage B after Stage A acceptance. Verify v0.2/v0.3 release and Homebrew before integrating/tagging v0.4.0. No product code added by this docs update.
