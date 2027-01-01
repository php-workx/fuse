# Local web console

The local console is an alternative to the existing `fuse monitor` TUI. It is
embedded in the Fuse executable, so a packaged binary or Go-only source install
needs no Node runtime. The console supports local signed responses and grant
revocation through the same authority as the TUI. Use `--read-only` to disable
all browser mutations.

## Start and pair

```sh
fuse web --no-open
```

Run this in a private interactive terminal on the same machine as Fuse. The
terminal prints a tokenless `http://127.0.0.1:<port>` URL and a one-time pairing
code. Open the URL, enter the code in the console, and connect. Omit `--no-open`
to ask the operating system to open the local URL. Press Enter in the terminal
to rotate the code, or Ctrl-C to stop the server. Terminal EOF also stops it.
The code expires after two minutes; never share it or record it in logs. The
server refuses redirected/non-interactive startup. There is no remote listener,
background service, tunnel, cloud account, or external notification service.

The default listener uses an operating-system-assigned local TCP port. Optional
`--listen-port=<port>` selects a stable loopback port if available; port conflicts
fail rather than widening the bind address. Only literal IPv4 `127.0.0.1` is
supported. Other devices (including a phone) cannot access this server directly.

## Data and session boundaries

- A random single-use 256-bit pairing code establishes a separate random bearer
  session. The server holds only hashes in memory. Pairing is rate-limited to five
  failed attempts in a rolling minute, with bounded sessions and connections.
- Browser session storage holds only the bearer, to survive reload in the same
  tab. If storage is unavailable, pairing is memory-only. A failed authenticated
  session check removes the persisted bearer; ordinary stream interruptions
  mark data stale without clearing the bearer. Local logout always clears it.
  Sessions expire after 15 minutes without user interaction or eight hours
  absolutely. Background refresh never renews idle expiry. Re-pair after expiry.
- All private routes require bearer authentication and the exact loopback Host.
  POST requests additionally require an exact same-origin browser Origin; wrong
  Fetch Metadata, forwarded/proxy headers, cross-origin preflight, and invalid
  paths are rejected. There are no cookies, CORS or unauthenticated data routes.
  The HTML shell and bundled, explicitly listed static assets contain no secrets.
- The backend opens existing read-only SQLite connections for observation and a
  read-existing secret verifier. It never creates or migrates a missing database,
  initializes an approval signing key, writes policy, or changes settings. Only an
  explicit signed response or revocation opens existing writable state.
  A missing database is an honest setup state, not synthetic stats. SQLite may
  use its usual local WAL coordination files; read-only mode makes no logical DB writes.
- Events and statistics omit commands, identities, workspace paths and other
  sensitive text from default metadata and exports. Explicit local reveal is a
  separate authenticated POST and is never part of export or persistent browser
  storage. Pending handles are random, session-bound, expire with the verified
  request and are tied to the exact signed row. The server re-verifies current
  state; a changed, expired or tampered row cannot be treated as the same request.
- No UI claim of live harness protection follows merely from configured status.
  The read API reports observation counts, separate recorded TUI/web responses and
  dry-run markers. Judge agreement is not an accuracy metric.

## Using the console

- Overview and Statistics show actual bounded observation totals and time
  buckets (24 hours, 7 days, 30 days), explicit approval-required decisions
  separately from recorded human responses, and judge agreement only among
  comparable decisions.
- Activity offers safe metadata filters, fixed-window cursor paging, explicit
  local operation reveal, and page/aggregate v2 JSON exports. No raw detail
  is exported. Closing the inspector discards its revealed text.
- Approvals shows only integrity-verified pending rows and permits local
  review. Explicitly reveal the operation to enable signed response controls.
  Approval defaults to once; command and session scopes expire after 24 hours,
  and reusable/forever scopes require explicit confirmation where available.
  Incomplete or redacted displays cannot be approved; denial is always once.
  A response receipt means the signed response was recorded, not that the
  operation ran. Reconnect and refresh after an uncertain result; never retry
  automatically. Grant history shows the latest 100 verified records, identified
  by stable non-authorizing references. Explicitly reveal the separately signed
  operation/context before confirming revocation. Older grants may have no
  retained display; confirm their exact reference instead. Revocation removes
  only a current unconsumed grant; it cannot undo an operation already claimed
  or executed. For corrupted grants that fail verification, the local TUI
  offers a separate confirmed `R` repair action, never exposed in the browser.
  Repair refuses valid grants and does not issue replacements.
- Integrations reads bounded static Claude Code and Codex configuration with
  the same validators used by doctor. It reports configured hook categories,
  native or fallback mode and MCP proxy count, not raw commands, paths, or
  credentials. Static findings at the launch context are not live delivery
  certification or a guarantee about project-specific overrides. Run
  `fuse doctor --security` locally for detailed diagnostics.
- Settings selects dark, light or system appearance (only that allowlisted
  preference persists locally), opens the shared notification controls, and
  shows local session expiry and logout. Browser notifications require an
  explicit user gesture and permission, show generic counts only, and focus
  the existing console rather than approve. They may not work with a closed
  tab, sleeping system or changed port; in-console notifications remain.

The authenticated change stream uses bounded invalidations and a coalesced
summary cache. The browser reconnects on interruption, marks stale readings
unavailable and never renews session idle expiry from passive updates.
The versioned API is documented in [web-api-v1.yaml](schemas/web-api-v1.yaml).
Read-only mode rejects signed response/revocation requests at the server.


## State upgrade and local retention

Database schema v10 adds a separate local signed operation/context display for
new pending-response grants. It is committed atomically with the grant and
retained until that grant is removed. Existing v9 grant signatures remain valid;
older history has no invented display. Browser-only startup does not migrate
state. Run a normal Fuse runtime or CLI command that opens state with the new
binary first. Older binaries reject the newer schema; back up local state before
downgrading. Revealed text stays local and is excluded from list/export data.
