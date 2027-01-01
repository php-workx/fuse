# Local web console (development preview)

The local console is an alternative to the existing `fuse monitor` TUI. It is
embedded in the Fuse executable, so a packaged binary or Go-only source install
needs no Node runtime. At this development checkpoint the server is read-only;
web approval mutation endpoints are closed. Use the existing TUI to act on a
pending request until signed web approvals are implemented and verified.

## Start and pair

```sh
fuse web --no-open --read-only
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
  tab. If storage is unavailable, pairing is memory-only. Loss of verified
  connectivity removes the persisted bearer; local logout always clears it.
  Sessions expire after 15 minutes without user interaction or eight hours
  absolutely. Background refresh never renews idle expiry. Re-pair after expiry.
- All private routes require bearer authentication and the exact loopback Host.
  POST requests additionally require an exact same-origin browser Origin; wrong
  Fetch Metadata, forwarded/proxy headers, cross-origin preflight, and invalid
  paths are rejected. There are no cookies, CORS or unauthenticated data routes.
  The HTML shell and bundled, explicitly listed static assets contain no secrets.
- The backend uses existing read-only SQLite access and a separate read-existing
  secret verifier. It never creates or migrates a missing database, initializes an
  approval signing key, writes policy, changes settings, or resolves an approval.
  A missing database is an honest setup state, not synthetic stats. SQLite may
  use its usual local WAL coordination files; there are no logical DB writes.
- Events and statistics omit commands, identities, workspace paths and other
  sensitive text from default metadata and exports. Explicit local reveal is a
  separate authenticated POST and is never part of export or persistent browser
  storage. Pending handles are random, session-bound, expire with the verified
  request and are tied to the exact signed row. The server re-verifies current
  state; a changed, expired or tampered row cannot be treated as the same request.
- No UI claim of live harness protection follows merely from configured status.
  The read API reports observation counts, separate recorded TUI responses and
  dry-run markers. Judge agreement is not an accuracy metric.

The current front end supports interactive pairing, reload, logout, and actual
configured local status. The server now has an authenticated invalidation stream and coalesced summary cache. Client-side live updates, the detailed dashboard, native notifications, and signed web response views are still being developed. The
read-only API draft is in [web-api-v1.yaml](schemas/web-api-v1.yaml); mutation
routes are not part of this checkpoint. The full web release will include both
stages only after the release gates pass.
