"""Actual signed approval/revocation browser smoke, isolated inert hook requests."""
import json
import os
import pty
import re
import select
import signal
import subprocess
import tempfile
import time
import threading
import math
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

repo = Path(__file__).resolve().parents[2]
binary = str(Path(os.environ["FUSE_WEB_BINARY"]).resolve())
engine = os.environ.get("FUSE_WEB_BROWSER","chromium")
assert engine in ("chromium","firefox","webkit"), "Unsupported browser engine"
browser_options = {"headless": True}
if browser_path := os.environ.get("FUSE_CHROMIUM_PATH"):
    assert engine=="chromium", "FUSE_CHROMIUM_PATH only supports chromium"
    browser_options["executable_path"] = str(Path(browser_path).resolve())

with tempfile.TemporaryDirectory(prefix="fuse-web-approval-") as tmp:
    home = Path(tmp) / "home"
    home.mkdir(mode=0o700)
    env = {"PATH": os.environ["PATH"], "HOME": str(home), "FUSE_HOME": str(Path(tmp) / "fuse"),
           "TERM": "xterm", "LANG": "C.UTF-8", "FUSE_HOOK_TIMEOUT": "45s"}
    subprocess.run([binary, "enable"], env=env, cwd=home, capture_output=True, check=True, timeout=10)
    subprocess.run([binary, "hook", "evaluate"], input=b'{ "tool_name":"Bash", "tool_input":{"command":"echo bootstrap-fixture"} }',
                   env=env, cwd=home, capture_output=True, check=True, timeout=10)
    policy = Path(env["FUSE_HOME"]) / "config" / "policy.yaml"
    policy.write_text("rules: [{pattern: '^echo fuse-web-action', action: approval}]\n")
    policy.chmod(0o600)
    master, slave = pty.openpty()
    server = subprocess.Popen([binary, "web", "--no-open"], stdin=slave, stdout=slave, stderr=slave,
                              env=env, cwd=home, start_new_session=True)
    os.close(slave)
    hooks = []
    try:
        data = b""
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            if select.select([master], [], [], 0.5)[0]:
                data += os.read(master, 4096)
            if b"Pairing code:" in data and b"Press Enter" in data:
                break
        url = re.search(rb"Fuse console: (http://127\.0\.0\.1:[0-9]+)", data).group(1).decode()
        code = re.search(rb"Pairing code: ([A-Za-z0-9_-]{43})", data).group(1).decode()
        with sync_playwright() as pw:
            browser = getattr(pw,engine).launch(**browser_options)
            context = browser.new_context(viewport={"width": 1200, "height": 900})
            page = context.new_page()
            requests, errors = [], []
            page.on("request", lambda r: requests.append(r.url))
            page.on("pageerror", lambda _: errors.append("pageerror"))
            page.add_init_script("window.__violations=[];document.addEventListener('securitypolicyviolation',e=>window.__violations.push(e.violatedDirective));")
            page.add_init_script(path=str(repo / "web/node_modules/axe-core/axe.min.js"))
            page.goto(url)
            page.get_by_label("Pairing code", exact=True).fill(code)
            with page.expect_response(lambda response: response.url.endswith("/api/v1/session/pair")) as pairing:
                page.get_by_role("button", name="Connect", exact=True).click()
            paired=pairing.value
            assert paired.status==200, f"{engine} pairing status {paired.status}; origin={paired.request.all_headers().get('origin')}; fetch-site={paired.request.all_headers().get('sec-fetch-site')}"
            expect(page.get_by_text("Approval enabled", exact=True)).to_be_visible(timeout=10000)
            expect(page.get_by_text("Live updates", exact=True)).to_be_visible()
            page.get_by_role("link", name=re.compile("Approvals")).click()

            def audit(label):
                violations = page.evaluate("""async()=>{const r=await axe.run(document,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21a','wcag21aa']}});return r.violations.map(v=>({id:v.id,nodes:v.nodes.map(n=>n.target)}))}""")
                assert not violations, f"axe {label}: {violations}"
                print(f"axe {label}: zero violations", flush=True)

            def queue(name, freeze=False):
                proc = subprocess.Popen([binary, "hook", "evaluate"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                        stderr=subprocess.PIPE, env=env, cwd=home)
                hooks.append(proc)
                command = f"echo fuse-web-action-{name}"
                payload = {"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":command},
                           "session_id":"web-action-"+name,"tool_use_id":"web-tool-"+name,"cwd":str(home)}
                proc.stdin.write(json.dumps(payload).encode())
                proc.stdin.close()
                expect(page.get_by_role("button",name="Review request").first).to_be_visible(timeout=8000)
                if freeze:
                    os.kill(proc.pid, signal.SIGSTOP)
                page.get_by_role("button",name="Review request").first.click()
                assert command not in page.locator("body").inner_text()
                page.get_by_role("button",name="Reveal operation").click()
                expect(page.get_by_text(command,exact=True)).to_be_visible(timeout=5000)
                return proc

            approver = queue("approve")
            audit("explicit signed approval")
            expect(page.get_by_role("radio",name="Once",exact=True)).to_be_checked()
            started = time.monotonic()
            page.get_by_role("button",name="Approve once",exact=True).click()
            expect(page.get_by_text("Response recorded",exact=True)).to_be_visible(timeout=5000)
            print(f"Observed click-to-recorded display: {(time.monotonic()-started)*1000:.1f} ms",flush=True)
            assert approver.wait(timeout=8)==0, "actual hook did not consume approved response"
            expect(page.get_by_text("Consumed",exact=True).first).to_be_visible(timeout=10000)
            denier = queue("deny")
            page.get_by_role("button",name="Deny once",exact=True).click()
            expect(page.get_by_text("Response recorded",exact=True)).to_be_visible(timeout=5000)
            assert denier.wait(timeout=8)==2, "actual hook did not consume denied response"

            # A second independently paired browser sees the same pending row
            # through a different opaque handle and display revision.
            competing = queue("competing")
            os.write(master,b"\n")
            data=b""
            deadline=time.monotonic()+5
            while time.monotonic()<deadline:
                if select.select([master],[],[],0.5)[0]:
                    data+=os.read(master,4096)
                if b"Pairing code:" in data and b"Press Enter" in data:
                    break
            second_code=re.search(rb"Pairing code: ([A-Za-z0-9_-]{43})",data).group(1).decode()
            second_context=browser.new_context()
            second=second_context.new_page()
            second.goto(url)
            second.get_by_label("Pairing code",exact=True).fill(second_code)
            second.get_by_role("button",name="Connect",exact=True).click()
            expect(second.get_by_text("Live updates",exact=True)).to_be_visible(timeout=5000)
            second.get_by_role("link",name=re.compile("Approvals")).click()
            second.get_by_role("button",name="Review request").first.click()
            with second.expect_response(lambda r:r.url.endswith("/reveal")) as revealed:
                second.get_by_role("button",name="Reveal operation").click()
            reply=revealed.value.json()
            expect(second.get_by_text("echo fuse-web-action-competing",exact=True)).to_be_visible()
            path="/api/v1/pending/"+reply["summary"]["handle"]+"/response"
            payload={"revision":reply["revision"],"decision":"approve","scope":"once"}
            # Even a hostile local origin possessing this synthetic session
            # cannot cross the exact Origin/CORS boundary.
            class HostilePage(BaseHTTPRequestHandler):
                def do_GET(self):
                    self.send_response(200)
                    self.send_header("Content-Type","text/html")
                    self.end_headers()
                    self.wfile.write(b"<html><title>Isolated hostile fixture</title></html>")
                def log_message(self,*_args):
                    pass
            hostile=ThreadingHTTPServer(("127.0.0.1",0),HostilePage)
            worker=threading.Thread(target=hostile.serve_forever,daemon=True)
            worker.start()
            try:
                attacker=second_context.new_page()
                attacker.goto(f"http://127.0.0.1:{hostile.server_port}/")
                bearer=second.evaluate("sessionStorage.getItem('fuse.console.session')")
                rejected=attacker.evaluate("""async ({url, bearer, payload})=>{
                    try { await fetch(url,{method:'POST',headers:{Authorization:'Bearer '+bearer,'Content-Type':'application/json'},body:JSON.stringify(payload)});return false; }
                    catch { return true; }
                }""",{"url":url+path,"bearer":bearer,"payload":payload})
                assert rejected,"foreign-origin browser received an authenticated mutation response"
                attacker.close()
                assert competing.poll() is None, "foreign origin resolved the pending request"
            finally:
                hostile.shutdown();hostile.server_close();worker.join(timeout=3)
            # A background queue invalidation can deliberately discard a
            # displayed review while the second browser is being paired.
            # Explicitly review the still-pending item again before the only
            # mutation, rather than expecting an old dialog to stay actionable.
            if page.get_by_role("dialog",name="Review pending request").is_visible():
                page.get_by_role("button",name="Close pending review").click()
            page.get_by_role("button",name="Review request").first.click()
            page.get_by_role("button",name="Reveal operation").click()
            expect(page.get_by_text("echo fuse-web-action-competing",exact=True)).to_be_visible(timeout=5000)
            page.get_by_role("button",name="Approve once",exact=True).click()
            expect(page.get_by_text("Response recorded",exact=True)).to_be_visible(timeout=5000)
            assert competing.wait(timeout=8)==0
            status=second.evaluate("""async ({path,payload})=>{
              const r=await fetch(path,{method:'POST',headers:{Authorization:'Bearer '+sessionStorage.getItem('fuse.console.session'),'Content-Type':'application/json'},body:JSON.stringify(payload)});
              return r.status;
            }""",{"path":path,"payload":payload})
            assert status==409,f"stale competing revision returned {status}"
            expect(second.get_by_role("button",name="Review request")).to_have_count(0,timeout=5000)
            second_context.close()
            print("Foreign-origin browser mutation refused; independently paired competing revision rejected after one real hook claim.",flush=True)
            frozen = queue("revoke",freeze=True)
            try:
                page.get_by_role("button",name="Approve once",exact=True).click()
                expect(page.get_by_text("Recorded (awaiting claim)",exact=True)).to_be_visible(timeout=8000)
                page.get_by_role("button",name="Review revocation").click()
                expect(page.get_by_role("button",name="Revoke grant")).to_be_disabled()
                page.get_by_role("button",name="Reveal grant operation").click()
                expect(page.get_by_text("echo fuse-web-action-revoke",exact=True)).to_be_visible(timeout=5000)
                audit("explicit revocation confirmation")
                page.get_by_role("button",name="Revoke grant").click()
                expect(page.get_by_text("Grant revoked",exact=True)).to_be_visible(timeout=5000)
                # Wait for a new successful verified history response after the
                # commit; a hidden stale table does not prove revocation.
                with page.expect_response(lambda r: "/api/v1/grants?" in r.url and r.status==200) as refreshed:
                    page.get_by_role("button",name="Refresh history").click()
                history=refreshed.value.json()
                assert all(item["status"]!="recorded" for item in history["items"]), "revoked grant remains recorded"
                expect(page.get_by_text("Consumed",exact=True).first).to_be_visible(timeout=5000)
                expect(page.get_by_text("Recorded (awaiting claim)",exact=True)).to_have_count(0,timeout=5000)
            finally:
                os.kill(frozen.pid,signal.SIGCONT)
                frozen.terminate()
                frozen.wait(timeout=5)
            samples=[]
            for sample in range(int(os.environ.get("FUSE_WEB_LATENCY_SAMPLES","0"))):
                waiter=queue(f"latency-{sample}")
                with page.expect_response(lambda r:r.url.endswith("/response")) as written:
                    start=time.monotonic()
                    page.get_by_role("button",name="Approve once",exact=True).click()
                response=written.value
                elapsed=(time.monotonic()-start)*1000
                assert response.status==200 and response.json()["recorded"] is True
                samples.append(elapsed)
                assert waiter.wait(timeout=8)==0
                expect(page.get_by_role("button",name="Review request")).to_have_count(0,timeout=5000)
            if samples:
                p95=sorted(samples)[math.ceil(len(samples)*0.95)-1]
                print(f"Actual browser submit-to-durable-receipt n={len(samples)}, p95={p95:.1f} ms, max={max(samples):.1f} ms",flush=True)
            audit("grant history")
            page.get_by_role("link",name="Settings",exact=True).click()
            page.get_by_text("Light",exact=True).click()
            page.get_by_role("link",name=re.compile("Approvals")).click()
            expect(page.get_by_text("Grant history",exact=True)).to_be_visible()
            audit("grant history light")
            for width in [375,768,1440]:
                page.set_viewport_size({"width":width,"height":900})
                page.wait_for_function("() => document.documentElement.scrollWidth <= window.innerWidth + 1",timeout=3000)
            assert not page.evaluate("window.__violations"), "CSP violation"
            assert not errors,errors
            assert all(request.startswith(url+"/") for request in requests),"external request"
            assert page.evaluate("Object.keys(sessionStorage)") == ["fuse.console.session"]
            page.get_by_role("button",name="Log out").click()
            expect(page.get_by_label("Pairing code",exact=True)).to_be_visible()
            assert page.evaluate("sessionStorage.getItem('fuse.console.session')===null")
            browser.close()
    finally:
        for proc in hooks:
            if proc.poll() is None:
                os.kill(proc.pid,signal.SIGCONT)
                proc.terminate()
                proc.wait(timeout=5)
        if server.poll() is None:
            os.killpg(server.pid,signal.SIGINT)
            server.wait(timeout=5)
        os.close(master)
    assert server.returncode==0
    print("Actual loopback browser approved and denied inert hook requests, observed consumption, and revoked a recorded unconsumed grant. No command executed.")
