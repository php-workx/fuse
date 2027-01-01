# Fuse local console

This is the build-time frontend for the existing Go binary, not a second
server. The console connects to the local Go server for live observations, signed
approvals, and verified grant history; read-only mode disables mutations.

Use Node and npm versions pinned in `.node-version` and `package.json`.

```sh
npm ci --ignore-scripts
npm run build
npm run check
```

Vite emits the tracked bundle in `../internal/webui/dist`. A separate
temporary rebuild compares the file inventory and every byte, including
the bundled third-party notices. Git marks the generated bundle as raw bytes
to avoid normalizing upstream license text or minified code. When authored frontend sources change,
regenerate and commit the bundle. Run `npm run check` before committing.
Go-only builds do not run npm and compile against those exact files.
The intentionally empty nested Go-module boundary keeps third-party Go
files that npm dependencies may contain out of root-module package
discovery; the generated assets remain in the root Go module.
Release verification rebuilds the assets independently before packaging.

The build has no runtime CDN assets, telemetry or external client service.
The development Vite server, if used, is loopback-only by default and
must not be deployed as the production console.

See the [approved design](../docs/superpowers/specs/2027-01-01-web-console-design.md)
and [implementation plan](../docs/superpowers/plans/2027-01-01-web-console-plan.md).

## Real browser smoke test (Linux)

The CI web quality gate also runs Chromium, Firefox and WebKit smoke tests against a compiled
Fuse binary, with isolated synthetic configuration/state, real terminal
pairing, read-only reveal and exports, WCAG axe audits, authentication,
live pending requests, disconnection/reconnection, and clean shutdown. A second
smoke exercises signed approval, denial, consumption, and explicit revocation.

From the repository root, after building the committed frontend assets:

```sh
python3 -m venv /tmp/fuse-web-test-venv
/tmp/fuse-web-test-venv/bin/pip install -r web/tests/requirements.txt
/tmp/fuse-web-test-venv/bin/python -m playwright install --with-deps chromium firefox webkit
CGO_ENABLED=0 go build -o /tmp/fuse-web-test ./cmd/fuse
FUSE_WEB_BINARY=/tmp/fuse-web-test /tmp/fuse-web-test-venv/bin/python web/tests/browser_smoke.py
FUSE_WEB_BINARY=/tmp/fuse-web-test /tmp/fuse-web-test-venv/bin/python web/tests/approval_smoke.py
```

Set `FUSE_WEB_BROWSER` to `chromium` (default), `firefox`, or `webkit`. Set `FUSE_CHROMIUM_PATH` only when testing an already-installed compatible
browser. Native OS notifications may remain denied in headless browsers;
the smoke verifies the actual in-console fallback in that case.
