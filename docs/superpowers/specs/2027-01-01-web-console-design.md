# Fuse local web console — design proposal

**Date:** 2027-01-01 · **Status:** Design direction and screens approved by Ronny, January 1 at 10:55 CET. Prioritized for v0.4.0 next after v0.3.0.  
**Stack:** Approved in conversation: React, TypeScript, Vite, Mantine, TanStack Query, Go HTTP server.  
**Target:** v0.4.0 as soon as the complete feature and predecessor releases are verified, ideally before the January 15 checkpoint. Stage A (read-only console) and Stage B (signed approvals) are internal acceptance increments of ONE stable release; no standalone public read-only release. The original mockup date/version labels are superseded; the screens and behavior remain approved.

## 1. Product intent

A first-class browser alternative to `fuse monitor` (TUI) and native applications. One user can see what their coding agents are asking to do, why Fuse classified requests as it did, how the system is performing, and (once the approval milestone ships) approve or deny requests securely without switching terminals. The browser does not become an execution engine or a new policy authority.

### Scope and acceptance
- Local HTTP console launched on demand by `fuse web`; one Go binary, no separate Node server, database, account or cloud service for end users.
- Overview with live freshness, current posture, decision observations, trends, pending count and priority notifications.
- Approvals queue, verified request details, remaining lifetime, scopes, response state, grant history and revocation when supported. No approval action in internal Stage A; handoff to TUI/native. Stage B adds approved scopes and deny-once; both ship in v0.4.0.
- Activity, filters, pagination, event inspector, safe JSON export; dedicated statistics (time range, source/agent, evidence status, judge agreement, observed response outcomes).
- Integrations/health and settings: current mode, profile, effective policy source, schema and integration status; read-only configuration. Local preferences for appearance and alerts.
- Responsive desktop and same-device mobile viewport layouts; keyboard accessibility, dark/light/system themes, clear stale/loading/empty/error states.
- Preserve the existing CLI/TUI/native behavior; closing or losing the web console cannot bypass policy, authorize a request, or stop normal agent processing.

Not initial scope: LAN/Internet access, mobile companion reaching a different computer, multi-user authentication, external notifications/push, cloud history/telemetry, execution/terminal endpoint, policy editor, integration mutation, bulk approvals, approval from the notification itself, or remote decision-model configuration. A separate design is needed for remote access because it changes the trust model. Future decision-model metrics may extend statistics with versioned fields; the web UI does not make model decisions.

## 2. Current implementation and reuse

This proposal was assessed against main `3f3d5ee41d0dc79184c3944e2f30de53ceb17ff3` (2027-01-01) and the existing weekly roadmap. Revalidate exact interfaces against main against the stabilized v0.3.0 predecessor before implementation and again against the actual release commit before merge.

| Existing source | Reuse / necessary extension |
|---|---|
| `internal/cli/monitor.go`, `internal/tui/model.go` | Existing database lifecycle and monitor patterns. New Cobra command in observe group, separate from hook/run hot path. |
| `internal/approve/manager.go`, `hmac.go` | Existing request/pending lifecycle, HMAC verification, approval scopes, expiry, denial precedence, signed-context consumption. Expose a narrow verified-display/read method and shared monitor response service; no alternate signing path. |
| `internal/db/pending.go`, `approvals.go`, `approvals_list.go` | Existing stored records and atomic delete-exact-pending + grant insertion. Read verified snapshots with bound limits and explicit expiry, integrate with shared service. |
| `internal/tui/approvals_view.go` | Current approve/deny call `CreatePendingApproval`, logs explicit response, handles revocation. Refactor TUI/web response attribution together without changing scope meanings; no direct web SQL grant writes. |
| `internal/db/events.go`, `event_analysis_summary.go`, `judge_stats.go` | Existing event rows and aggregation, plus pagination/time-bucket queries. Retain distinction between effective, structural, minimum and historical outcomes. |
| `internal/cli/events_export.go`, `aggregate_export.go`, `docs/EVENT_DIAGNOSTICS.md`, `docs/schemas/` | Share allowlisted export/normalization logic in a new internal package; leave existing CLI JSON shapes compatible. Version web-specific read models separately. |
| `internal/cli/doctor.go`, `config`, `runtimepolicy` | Extract bounded, read-only structured health data from doctor/check logic; no shelling out to Fuse CLI or reimplementing policy evaluation. |
| `justfile`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `.goreleaser.yml` | Web build/test, generated bundle freshness, cross-platform package smoke, Sonar TypeScript and Go coverage, clean source install. |

The most important architectural constraint is that a browser click may respond only to an actual, current, integrity-verified pending request. It cannot grant an arbitrary command. Pending records include signed immutable fields; the manager signs the grant and the DB atomically matches/deletes the pending row. Runtime independently consumes the grant and revalidates the action context. UI state and server status are not proof of command execution or complete harness coverage.

## 3. Stack and trade-offs

| Approach | Benefits | Trade-off |
|---|---|---|
| **React + TypeScript + Vite + Mantine** | Mature MIT components, responsive AppShell, menus, modal, tables, accessible chart library, predictable static distribution | JS build tooling at build time; must keep frontend security/dependency hygiene |
| React + Material UI | Mature, broad enterprise component set (MIT core) | More adaptation of default visual styling; runtime styling/CSP integration needs testing |
| Go templates + HTMX | Smaller bundle, no SPA state, server-side HTML | More custom interactions for live queue/detail, filters/charts and mobile UI |

Chosen: first option. Use Mantine Core/Hooks; Mantine Charts (Recharts) for time series with accessible tabular equivalents, not custom chart code. TanStack Query for fetching, request deduplication, invalidation, bounded cache and explicit mutations; React Router for non-sensitive SPA routes (no raw request/command/secret in URL or browser history). Plain React state/context for local UI, no Redux. CSS modules + Mantine theme tokens; local system fonts, bundled icons, no CDN. No Next.js, SSR, Node server, service worker, analytics SDK, or proprietary component tiers. Standard Go `net/http`, `embed.FS`, `crypto/rand`, `encoding/json`, existing Cobra/SQLite. Prefer stdlib over an extra HTTP framework for the small same-origin API. A future remote API is not implied.

Testing: Vitest + React Testing Library, Playwright (Chromium, Firefox, WebKit), axe-core, ESLint, TypeScript strict. Pin compatible stable versions and Node active LTS at implementation; use lockfile, npm ci, exact CI action pins, dependency updates, SPDX/license inventory and vulnerability scan; no speculative version numbers. Test Mantine chart tooltip/portal styles against CSP before adoption; use local static styles/nonce if needed. No unsafe script execution, eval or weakening CSP to make a component work.

Sources: [Mantine Vite guide and MIT license](https://mantine.dev/guides/vite/), [Mantine components and license](https://mantine.dev/getting-started/), [AppShell](https://mantine.dev/core/app-shell/), [Mantine Charts](https://mantine.dev/charts/getting-started/), [Mantine CSS Modules](https://mantine.dev/styles/css-modules/), [Mantine CSP nonce](https://mantine.dev/theming/mantine-provider/), [Vite production build](https://vite.dev/guide/build), [TanStack Query](https://tanstack.com/query/latest/docs/framework/react/overview), [Go embed](https://pkg.go.dev/embed), [Material UI](https://mui.com/material-ui/getting-started/), [HTMX SSE](https://htmx.org/extensions/sse/).

## 4. UX and visual direction

See the separately delivered **Fuse-web-UI-mockups.pdf**, seven synthetic design screens (not working software). All metrics, commands and statuses are illustrative. No live data or actual approvals.

| Screen | v0.4.0 Stage A (read-only increment) | v0.4.0 Stage B (full console) |
|---|---|---|
| Overview | 24h count and chart; safe/caution/approval/blocked; live pending queue, recent activity, last refresh | Quick navigate to focused request, not one-click approve |
| Approvals | Oldest-first queue and signed-detail preview; copy TUI command / native handoff where available | Explicit review, approve/deny, allowed scopes; history, revoke, fresh receipt |
| Activity | Cursor pagination + filter, details panel, safe export | Distinct human web response observation and grant state |
| Statistics | Time ranges (24h/7d/30d), decisions, source/agent, evidence, judge diagnostics | Approval counts/response latency with precise denominators |
| Integrations | Current configured state separately from verified live coverage; read-only doctor status | Same, with drift warnings |
| Settings | Theme, in-app notification settings, opt-in browser OS notifications, session/logout | Same; read-only switch at command launch |
| Exception states | Stale/offline/loading/integrity error, unsupported notifications | Expired, resolved elsewhere, rejected, submitting, committed-but-outcome-unknown |

**Design language:** compact technical operations console, neutral dark/navy surfaces, blue accent, legible sans-serif, monospace only for user input, consistent textual risk chips (green SAFE, blue CAUTION, amber APPROVAL, red BLOCKED, gray unknown), no color-only meaning. Light and system themes from Mantine. Desktop sidebar + top bar, content cards and tables; narrow viewport collapses navigation to menu, stats in one column, full-width request detail, persistent bottom action group only while verified current. Tables scroll within their container, no body overflow. Keyboard/tab order, labelled dialogs with focus restoration, WCAG 2.2 AA contrast and visible focus, screen-reader status announcements, reduced motion. No time-based auto-submit or approval shortcut while focus is in text. Countdown reflects server clock + authenticated refresh; never extends expiry.

**Approval flow:** select pending item → server verifies request integrity, deadline, current actionable state and allowed scopes → reveal complete exact operation/context as deliberate local-only review (initial previews redacted, styled as plain text; reveal cannot use user input to construct grant) → explicit decision. Default once; command/session scopes show 24h expiry and exact context restriction, forever has additional confirmation and requires permitted context, denial always once. Unknown session disables session scope; incomplete/scoped requests once only. No fallback from rejected scope into broader or even once without explicit new choice. Truncated/ambiguous/unavailable exact content cannot be approved from web. Show "response recorded" only after durable server commit; show later "consumed" only from verified state. If request expires, another client responds, context changes, network is stale or session logs out, disable controls and refetch. No optimistic "approved"; no automatic retries of mutation. If server commits but connection fails, display "response outcome unknown; refresh", never repeat side effect.

## 5. Architecture and data boundaries

```text
   Existing agent hooks / CLI / MCP proxy
              │  classify + enforce (unchanged)
              ├── signed request / event ───► local SQLite (WAL)
              │                                    ▲
              │                existing verified Manager / DB transactions
              │                                    │
              ├── TUI and native clients ──────────┤
              │                                    │
              └── polls / revalidates grant        │
                                          monitor service (shared)
                                                    ▲
                          fuse web (Go process) ────┘
                          ├── authenticated JSON read/write API
                          ├── bounded change stream (SSE framing over fetch)
                          └── embedded static React assets
                                    ▲
                       same-origin loopback browser
```

CLI command `fuse web [--listen-port=0] [--no-open] [--read-only]`. Stable explicit port is optional for browser permission persistence; random ephemeral port is default. Always bind literal IPv4 loopback `127.0.0.1`; refuse wildcard/domain/remote bind and no reverse-proxy mode. IPv6 loopback is backlog subject to explicit separate tests. Default foreground process opens tokenless local URL via OS launcher without shell; on failure prints tokenless URL; Ctrl-C cleanly closes clients/listener, not pending requests or grants. No child shell, browser executable from untrusted input or command execution route. `--read-only` disables approval mutation endpoints server-side in v0.4.0. Stage A always read-only. Closing UI does not affect Fuse enforcement. Start/stop not alter mode/policy. Local database not initialized solely by read-only console: no DB -> empty/setup state, lazily open existing valid db; do not generate approval secret/migrate from browser. Startup checks that schema compatible and state owner/permissions follow existing trust model; report mismatch clearly; CLI owns upgrades. Long-running reader uses a new strictly read-only/query-only DB connection and bounded queries with cancellation; do not call the current OpenDB path (which creates/migrates/checkpoints). Preserve existing WAL readers and verify read-only URI handling on all platforms; no new DB on page view, no external database. First-time empty state can recover after Fuse creates DB without server restart. Stage B requires existing legitimate approval secret; use a read-existing verifier path, never EnsureApprovalSecret from a read-only request; never read secret into browser DTOs. Missing/tampered secret -> approvals disabled, diagnostics visible.

### Live update strategy

One server polling/coalescing worker, not repeated SQL per tab: pending/high-water events 250–500 ms while active, summary 2–5 s and health 15–30 s (tune with measurements); no unbounded scans on hook path. Poll DB rather than relying on in-process channels because agents run as separate processes. Versioned stream sends only invalidation epochs / monotonic sequence and heartbeat (no raw details). Browser fetch-stream with Authorization header + bounded parser (SSE frames, not native EventSource which cannot set auth header); TanStack Query invalidates and refetches only changed views. Reconnect with exponential backoff+jitter, full snapshot on gaps/restart; fallback authenticated polling when stream unavailable, show degraded state. Abort background fetch when hidden where appropriate, keep pending freshness notifications if opted in; refresh on focus. Heartbeat 5s, stale after 10s without successful authenticated freshness; immediately disable mutations on disconnected/stale/401/DB error (server also rejects non-current). Cap 4 concurrent streams per session, 16 per process; clean up on logout/expiry/shutdown, bounded queues dropping invalidations with full refresh rather than blocking writer. No open WebSockets, push subscription or browser extension.

## 6. API contract (draft)

Same-origin JSON `/api/v1`; typed Go DTOs, strict TypeScript runtime shape checks, OpenAPI/JSON schemas as contract, generated TS types checked in CI. Every private endpoint bearer authenticated. Requests have header/body/size limits, explicit method and allowed parameters, no arbitrary SQL/paths, `Cache-Control: no-store`. Standard error shape `{code, message, request_id}` using generic allowlisted text, no internal stack paths/IDs/HMAC. All list endpoints bounded, e.g. 25/50 default, max 100; use stable cursor ordered event ID (never offset pagination amid insertion); UTC timestamps and server_now. Unknown legacy records remain unknown. User text is never interpolated into SQL or HTML. Raw detail is a different explicitly authenticated route, never in exported metadata.

| Method / endpoint | Return or behavior |
|---|---|
| POST /api/v1/session/pair | single-use pairing challenge → short-lived bearer + expiry + session capabilities |
| GET /api/v1/session | authenticated session, capability/version, server time; no credential echo |
| POST /api/v1/session/logout | revoke session and streams, clear client data |
| GET /api/v1/status | configured mode/profile, policy source, database state, app version, integration health, server_time |
| GET /api/v1/summary?range=24h | bounded aggregate decisions, approval-required event counts, source/agent/evidence, time buckets, accuracy-agreement fields with window/denominator |
| GET /api/v1/events?cursor=...&limit=50&source=... | normalized allowlisted filters on time/source/agent/decision/status, redacted DTO; server-side metadata search only (no command search by default) |
| GET /api/v1/events/{id} | structured redacted event detail; no raw metadata dump |
| POST /api/v1/events/{id}/reveal | optional local sensitive detail where data retained; scrub + explicit user action; no rehydrating redacted historical command |
| GET /api/v1/exports/events or /exports/stats | privacy-safe v2-compatible JSON; range and limits explicit; no raw database |
| GET /api/v1/pending | verified live pending summaries, count, continuation, deadline, display handles, rejected-row aggregate |
| GET /api/v1/pending/{handle} | verified redacted snapshot + opaque display revision and available scopes; no decision key/signature/HMAC |
| POST /api/v1/pending/{handle}/reveal | only authenticated explicit request, return complete verified display and current revision or error; raw local data never persists client-side |
| POST /api/v1/pending/{handle}/response (Stage B) | strict body {revision, decision: approve or deny, scope: once/command/session/forever}; backend matches server-bound exact snapshot, policy-allowed scope, authenticates user and delegates manager; deny scope once |
| GET /api/v1/grants (Stage B) | verified history states, server-display IDs not authorization keys |
| POST /api/v1/grants/{handle}/revoke (Stage B) | explicit confirm, re-read verified current record, shared revocation transaction; cannot undo consumed action |
| GET /api/v1/stream | authenticated change invalidation frames + heartbeat; no private data in stream |

Response outcomes: 200/202 recorded only after known commit (not proof of claim); 400 invalid JSON/filter/scope; 401 missing/expired session; 403 read-only/invalid origin/disallowed scope; 404 nonexistent or not visible; 409 stale revision/resolved (no fallback/no action); 410 expired; 413 oversized; 429 rate bound; 503 DB/secret/integrity unavailable. Treat 5xx/transport failure after submit as uncertain until refreshed; never auto-retry. Revoke does not imply blocking a previously executing action. API DTO capabilities computed by server; UI never sends trusted risk labels, action content, HMAC, context digest, session ID from pending record, or decision key.

### Approval safety and auditing

- Create verified snapshot read service in `internal/approve`: HMAC-verify pending, version, expiry and usable action context; derive allowed scopes using existing key/session rules; only signed rows can yield actionable handles. No HMAC/signing material or raw decision key in browser.
- In-memory opaque random display handle and revision mapped to exact pending snapshot and authenticated session, bounded and expiring no later than request; server re-reads on reveal/respond. At write, compare exact snapshot fields before `CreatePendingApproval`; existing transaction verifies row matches all signed fields, expiry at write, removes row and inserts signed grant. Runtime consumes grant under existing verification and context revalidation. Changed signed row, cancellation, deadline, policy/context drift, another client winning, bad signature, unavailable manager/DB all fail closed.
- Do not use blanket `CreateApproval` from web; never permit arbitrary signed grant issuance. Use shared response service with `tui` / `web` allowlisted origin, explicit scope and decision, verified action-kind metadata. Preserve TUI response contract and prior recommendations. Extend `FrequentApprovals` narrowly to explicitly verified shell web responses only; native/MCP, legacy, tampered, ambiguous and inferred approvals stay excluded. Separate event classification observations from response/grant history. If audit cannot be transactional in first pass, record known commit truthfully; surface generic audit-write failure and do not retry resolved request. Prefer one transaction for durable response + safe audit, validate if it can be introduced without changing denial and runtime semantics. No new unsigned mutable execution flags.
- Protect review text from injection: render text/code only (not Markdown, HTML, shell, clickable links); preserve whitespace, escape ASCII control/bidi chars with visible representation; show truncation explicitly, deny web approval if complete verified operation cannot be safely presented. No `dangerouslySetInnerHTML` for user data. Do not copy raw data except explicit local reveal/copy, never include it in notifications, URLs, telemetry, browser storage or logs.
- Grant revocation and simultaneous TTY/TUI/native/web responses reuse existing DB arbitration; one pending response max, one-time grant is consumed at most once; deny precedence and mandatory floors preserved. Expired prompts/actions cannot turn safe because web server is offline.

## 7. Local threat model and authentication

Assume one OS user with same-user trusted operator. Fuse is not a sandbox and cannot protect itself against malware or a sufficiently privileged process running as the same user; a coding agent under the same OS identity may have access to local files. The browser service nevertheless must resist unauthenticated local processes and hostile web pages, DNS rebinding, CSRF, XSS, stale/replay/race actions and accidental LAN exposure; local binding alone is insufficient.

- Literal loopback bind and exact Host allowlist for bound address:port; reject forwarded host/proxy headers and nonloopback peer, DNS-rebinding/invalid Host/test wrong port. No CORS, reject cross-origin preflight. Require exact Origin for POST (including pair), reject missing/opaque/null and cross-site Sec-Fetch-Site if present. For private GET require Authorization + same-origin Fetch Metadata when present; no credentials on ordinary navigation. Sensitive GETs return JSON only, nosniff; not embeddable.
- Pairing: 256-bit crypto/rand one-time code displayed only in interactive terminal, expires 2 minutes, consumed atomically after success; URL is tokenless, user pastes once; 5 failed attempts per minute per listener and global cap. Never print tokens in ordinary logs or expose pairing in process args/URL. Do not auto-authorize first browser to arrive. To pair another tab or after timeout operator requests fresh code by explicit local terminal operation (foreground prompt); non-tty startup must not write credentials to logs, provide explicit safe manual workflow or refuse pairing. No password/account/cloud.
- Bearer session generated independently (256 bits), token hash stored server memory, constant-time checks, per exact bind instance. Use sessionStorage per browser origin for only short-lived bearer to survive reload; no cookie (cookies not port-scoped), no localStorage, no sensitive cache persistence. If sessionStorage blocked, in-memory only and require pairing after reload. 15-minute idle / 8-hour absolute expiry (heartbeat alone does not reset user idle); revoke on logout/process stop and terminate streams, clear Query cache and raw detail. Re-pair after expiry. Session tokens never enter query keys, errors, referrers, notifications, logs or copy/export; explicit reveal never cached.
- Strict CSP script-src 'self' (no unsafe-inline/eval); default-src 'none'; connect-src 'self'; style-src 'self' plus server nonce for necessary injected trusted styles; use static CSS modules, component/chart test for policy compatibility; restrict img/font to same origin/data only if proven necessary, frame-ancestors 'none', form-action 'self', base-uri 'none', object-src 'none'; X-Frame-Options DENY, X-Content-Type-Options nosniff, Referrer-Policy no-referrer, Permissions-Policy restrictive. Authenticated API no-store and static hashed assets cacheable only if public/nonsecret. No service worker, no external origins, no persistent raw data.
- Hard caps on HTTP read headers/body, per-client rate, streams, JSON result limit, concurrency, poll intervals and timeouts. Request cancellation and graceful shutdown. No state/config modification endpoints except signed response/revocation in Stage B; read-only means no approval secret writes, no DB writes/migrations via HTTP. No unsafe input-based filenames, traversal, debug/profiler expose or unrestricted static directory serving.
- Security tests exercise hostile foreign origins including another localhost port, DNS-rebinding Host, invalid/expired/replayed/challenge, race double-pair/response, cross-tab/TUI/TTY cancel/expiry, browser script injection, tampered signed snapshots, stale proof, invalid session and scope, network failures, raw/export secret redaction, API version/method/path constraints. Mandatory floors and runtime execution policy remain unchanged.

## 8. Notifications, statistics and observability

In-app always first: pending badge, queue and notification drawer, persistent "disconnected/stale" banner; dedupe by opaque request and severity, expire/remove when no longer pending; health alert for policy invalid/last-known-good, DB errors, lost connection, verified integration drift only. Toasts never replace queue. Optional OS browser notices only after explicit user gesture/permission; generic "Fuse: 1 request requires review", clicking focuses existing console, never approves. Browser support/mobile restrictions vary; loopback can be trustworthy, but ephemeral port changes origin and may require permission again. Offer fixed local port explicitly (no widening binding) if user wants persistent origin; port collision fail with clear guidance. No remote push, service worker or notification guarantee when tab/browser/sleep disconnects. Permission denied/unsupported show inline fallback. Browser open and session live required. Sound opt-in/off by default.

[MDN Notifications API](https://developer.mozilla.org/en-US/docs/Web/API/Notifications_API); [using notifications](https://developer.mozilla.org/en-US/docs/Web/API/Notifications_API/Using_the_Notifications_API); [secure contexts](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Secure_Contexts); [same-origin policy](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Same-origin_policy).

Metric semantics:
- Decision counts are observations, not unique commands, prompts, grants or executions. Time buckets from actual recorded UTC timestamps in explicitly selected range; show unknown legacy separately, "no data" not zero confidence, dry-run separately flagged if known.
- Approval-required uses effective decision with existing legacy fallback, not user responses; distinguish human response count and consumed grant count. Count observed duration only when it represents metric measured; don't conflate human waiting with classifier time.
- Judge agreement vs structural result, mode (shadow/active where observed), evaluations and judge latency; not "accuracy" without independent labels. Show denominators and time range. No invented provider/decision model stats until data exists.
- Integration health: configured vs live-certified separate; current health from structured doctor checks/cache; missing/unsupported/degraded/unknown are distinct. No "protected" assertion simply because hook installed.
- No SaaS telemetry. Safe exports preserve existing schema v2 allowlists and deliberate omissions. Performance/status diagnostics log route template and generic code, not raw request.

## 9. Distribution and CI

Vite static build into `internal/webui/dist`; Go `embed.FS` includes it in all platform binaries and source module builds. Debian/RPM/APK, Homebrew, tar/zip/Windows existing installer flows remain unchanged for users. Existing README advertises `go install github.com/php-workx/fuse/cmd/fuse@latest`; preserve **full UI without Node installed** by tracking deterministic generated assets in repo at release (including assets and third-party license notices, excluding source maps); pin Node/npm and package lock, no network external asset fetch during generation. Build checks compare clean rebuild with committed bundle byte-for-byte, verify module zip includes dist, fail on stale/missing bundle (no placeholder fallback claiming UI works); use a team-approved reproducibility process if dependencies embed variable build metadata. `go test`/Go builds run without Node; frontend source changes require rebuild with explicit `just web-build`. GoReleaser uses validated bundle; CI gate rebuild and verify before release. Generated minified bundle excluded from hand-authored code analysis only, not from artifact integrity/secret/dependency scan; TypeScript authored files covered by Sonar with LCOV, Go thresholds remain unchanged. No general exclusion or suppression.

Verify: clean tagged module `go install` in isolated Go-only environment with normal checksum verification; bundled UI responds and pairing/read works on actual installed binary; no npm/Node on PATH. Separate GoReleaser snapshot packaging verification per target, native smoke Linux/macOS/Windows where runner available, tar/zip and applicable formula/package installers; verify all checksums; no public tag until existing Homebrew blocker resolved and release gates pass. Release documentation and Changelog explain local-only and read-only stage. All current test gates, CodeQL, Codecov, Sonar quality gate, secret scan, go vet/race/vulnerability checks, Windows crosscompile, budgets and hooks remain in force.

Proposed measurable targets (acceptance targets, not yet measured): pending visible p95 ≤ 1 s from DB insert in a 100k event DB under 2 tabs; authenticated request mutation submit-to-commit p95 ≤ 250 ms locally excluding human decision and runtime polling; overview GET p95 ≤ 200 ms (normal warm DB), cold load interactive ≤ 2 s on documented test machine, initial JS+CSS gzip ≤ 500 KiB target, full embed ≤ 2 MiB target; no change in hook classifier p95 SLO (<150 ms classification-only) and no sustained >10% regression in matched benchmark for enabled web process. Track CPU/SQLite lock duration/resident memory and adjust polling/indexes; load test 100k rows and concurrent inserts, never production histories. Do not lower existing gates to hit schedule.

## 10. Decision and next steps

Ronny approved the proposed framework and screens and requested v0.4.0 immediately after v0.3.0, ahead of the scheduled checkpoint if feasible. Follow the staged implementation plan, revalidate interfaces on the stabilized v0.3.0 baseline, and keep the feature isolated until predecessor release/tap and exact review gates pass. User-facing release includes both stages. This documentation update does not alter main, release tags, policy, approvals or the database.
