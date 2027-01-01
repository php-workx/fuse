import json
import os
import pty
import re
import select
import signal
import subprocess
import tempfile
import time
import socket
from urllib.parse import urlparse
from pathlib import Path
from playwright.sync_api import sync_playwright, expect, Error as PlaywrightError

# Linux PTY integration test. The requested executable is the real built
# Fuse binary; all agent files and state below are synthetic and isolated.
repo = Path(__file__).resolve().parents[2]
binary = str(Path(os.environ["FUSE_WEB_BINARY"]).resolve())
browser_path = os.environ.get("FUSE_CHROMIUM_PATH")
engine = os.environ.get("FUSE_WEB_BROWSER","chromium")
assert engine in ("chromium","firefox","webkit"), "Unsupported browser engine"
browser_options = {"headless": True}
if browser_path:
    assert engine=="chromium", "FUSE_CHROMIUM_PATH only supports chromium"
    browser_options["executable_path"] = str(Path(browser_path).resolve())
with tempfile.TemporaryDirectory(prefix='fuse-web-smoke-') as tmp:
    home = Path(tmp)/'home'; home.mkdir(mode=0o700)
    env = {'PATH':os.environ['PATH'],'HOME':str(home),'FUSE_HOME':str(Path(tmp)/'fuse'),'TERM':'xterm','LANG':'C.UTF-8'}
    env['CODEX_HOME']=str(home/'.codex')
    (home/'.claude').mkdir();(home/'.codex').mkdir()
    (home/'.claude'/'settings.json').write_text(json.dumps({'hooks':{'PreToolUse':[{'matcher':m,'hooks':[{'type':'command','command':'fuse hook evaluate','timeout':30,'onFailure':'block'}]} for m in ['Bash','mcp__.*']]},'env':{'TOKEN':'SYNTHETIC_PRIVATE_KEY'}}))
    (home/'.codex'/'config.toml').write_text('[features]\nhooks=true\n')
    (home/'.codex'/'hooks.json').write_text(json.dumps({'hooks':{'PreToolUse':[{'matcher':'Bash','hooks':[{'type':'command','command':'FUSE_HOOK_AGENT=codex fuse hook evaluate','timeout':30}]}]}}))
    p = subprocess.run([binary,'enable'],env=env,cwd=home,capture_output=True,timeout=10)
    assert p.returncode==0, 'isolated enable failed'
    p = subprocess.run([binary,'hook','evaluate'],input=b'{"tool_name":"Bash","tool_input":{"command":"echo fuse-web-fixture"}}',env=env,cwd=home,capture_output=True,timeout=10)
    assert p.returncode==0, 'synthetic safe classification failed'
    assert (Path(env['FUSE_HOME'])/'state'/'fuse.db').exists(), 'synthetic event database missing'
    master,slave=pty.openpty()
    server=subprocess.Popen([binary,'web','--no-open','--read-only'],stdin=slave,stdout=slave,stderr=slave,env=env,cwd=home,start_new_session=True)
    os.close(slave)
    try:
        data=b''; deadline=time.monotonic()+10
        while time.monotonic()<deadline:
            if select.select([master],[],[],0.5)[0]: data+=os.read(master,4096)
            if b'Pairing code:' in data and b'Press Enter' in data: break
        u=re.search(rb'Fuse console: (http://127\.0\.0\.1:[0-9]+)',data)
        c=re.search(rb'Pairing code: ([A-Za-z0-9_-]{43})',data)
        assert u and c,'local pairing did not start'
        url=u.group(1).decode(); code=c.group(1).decode()
        assert code not in url
        with sync_playwright() as pw:
            browser=getattr(pw,engine).launch(**browser_options)
            context=browser.new_context()
            page=context.new_page(); requests=[]; errors=[]
            page.on('request',lambda r:requests.append(r.url))
            page.on('pageerror',lambda _:errors.append('pageerror'))
            page.add_init_script("window.__violations=[];document.addEventListener('securitypolicyviolation',e=>window.__violations.push(e.violatedDirective));")
            page.add_init_script(path=str(repo / 'web/node_modules/axe-core/axe.min.js'))
            def audit(label):
                # Assess the settled UI, not transient opacity during a drawer/modal transition.
                page.wait_for_function("() => document.getAnimations().every(a => a.playState !== 'running' || !Number.isFinite(a.effect?.getComputedTiming().endTime))")
                axe=page.evaluate("async()=>{const r=await axe.run(document,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21a','wcag21aa']}});return r.violations.map(v=>({id:v.id,impact:v.impact,nodes:v.nodes.map(n=>({target:n.target,html:n.html,summary:n.failureSummary}))}))}")
                print('axe '+label+':',axe,flush=True)
                assert not axe,'WCAG violations '+label+': '+str(axe)
            page.goto(url,wait_until='networkidle')
            expect(page.get_by_role('heading',name='Overview')).to_be_visible(timeout=5000)
            page.get_by_label('Pairing code',exact=True).fill(code)
            with page.expect_response(lambda response: response.url.endswith('/api/v1/session/pair')) as pairing:
                page.get_by_role('button',name='Connect',exact=True).click()
            paired=pairing.value
            assert paired.status==200, f"{engine} pairing status {paired.status}; origin={paired.request.all_headers().get('origin')}; fetch-site={paired.request.all_headers().get('sec-fetch-site')}"
            expect(page.get_by_text('Connected to local service')).to_be_visible(timeout=10000)
            expect(page.get_by_text('enabled',exact=True)).to_be_visible()
            expect(page.get_by_text('ready',exact=True)).to_be_visible()
            expect(page.get_by_text('Live updates', exact=True)).to_be_visible(timeout=5000)
            expect(page.get_by_text('Current snapshot',exact=True)).to_be_visible(timeout=10000)
            expect(page.get_by_text('Total observations',exact=True)).to_be_visible()
            expect(page.locator('.recharts-surface').first).to_be_visible(timeout=10000)
            expect(page.get_by_role('heading',name='Recent activity')).to_be_visible()
            page.get_by_role('link',name='Activity',exact=True).click()
            expect(page.get_by_role('heading',name='Recorded events')).to_be_visible(timeout=5000)
            page.get_by_role('combobox',name='Effective decision').click()
            page.get_by_role('option',name='BLOCKED',exact=True).click()
            expect(page.get_by_text('No observations match the selected filters.')).to_be_visible(timeout=5000)
            page.get_by_role('combobox',name='Effective decision').click()
            page.get_by_role('option',name='SAFE',exact=True).click()
            expect(page.get_by_role('button',name=re.compile('Inspect event')).first).to_be_visible(timeout=5000)
            with page.expect_download() as downloaded:
                page.get_by_role('button',name='Export page (safe JSON)').click()
            file=downloaded.value.path()
            obj=json.loads(Path(file).read_text());assert obj['schema_version']==2 and len(obj['events'])>0 and 'fuse-web-fixture' not in str(obj)
            page.get_by_role('button',name=re.compile('Inspect event')).first.click()
            expect(page.get_by_role('dialog',name='Event details')).to_be_visible()
            audit('event inspector')
            page.get_by_role('button',name='Reveal operation').click()
            expect(page.get_by_text('echo fuse-web-fixture',exact=True)).to_be_visible(timeout=5000)
            page.get_by_role('button',name='Hide operation').click()
            expect(page.get_by_text('echo fuse-web-fixture',exact=True)).to_have_count(0)
            page.keyboard.press('Escape')
            expect(page.get_by_role('dialog',name='Event details')).to_be_hidden()
            page.get_by_role('link',name='Statistics',exact=True).click()
            expect(page.get_by_role('heading',name='Judge diagnostics')).to_be_visible(timeout=10000)
            audit('statistics')
            with page.expect_download() as downloaded:
                page.get_by_role('button',name='Export statistics (safe JSON)').click()
            obj=json.loads(Path(downloaded.value.path()).read_text())
            assert obj['schema_version']==2 and obj['report']['total']>0 and obj['report']['by_workspace'] is None
            page.get_by_text('7d',exact=True).click()
            expect(page.get_by_text('Current snapshot',exact=True)).to_be_visible(timeout=10000)
            page.get_by_role('link',name='Integrations',exact=True).click()
            expect(page.get_by_text('Live delivery not certified',exact=True)).to_be_visible()
            expect(page.get_by_text('Claude Code',exact=True)).to_be_visible()
            expect(page.get_by_text('2 of 4',exact=True)).to_have_count(0)
            expect(page.get_by_text('0 of 4',exact=True)).to_be_visible()
            assert 'SYNTHETIC_PRIVATE_KEY' not in page.locator('body').inner_text()
            audit('integrations')
            page.get_by_role('link',name='Settings',exact=True).click()
            expect(page.get_by_role('heading',name='Appearance')).to_be_visible()
            page.get_by_text('Light',exact=True).click()
            expect(page.locator('html')).to_have_attribute('data-mantine-color-scheme','light')
            audit('settings light')
            page.get_by_text('System',exact=True).click()
            expect(page.get_by_text('System',exact=True)).to_be_visible()
            page.get_by_text('Dark',exact=True).click()
            expect(page.locator('html')).to_have_attribute('data-mantine-color-scheme','dark')
            print('notification permission before:',page.evaluate("typeof Notification==='undefined'?'unsupported':Notification.permission"),flush=True)
            try:
                context.grant_permissions(['notifications'],origin=url)
            except PlaywrightError as error:
                # Not every engine offers a native notification permission override.
                print(f"{engine}: permission override unavailable: {error}",flush=True)
            print('notification permission after:',page.evaluate("typeof Notification==='undefined'?'unsupported':Notification.permission"),flush=True)
            page.get_by_role('button',name='Manage notifications').click()
            expect(page.get_by_role('dialog',name='Notifications')).to_be_visible()
            actual_permission=page.evaluate("typeof Notification==='undefined'?'unsupported':Notification.permission")
            if actual_permission=='granted':
                page.get_by_role('button',name='Enable browser notifications').click(timeout=5000)
                expect(page.get_by_role('button',name='Disable browser notifications')).to_be_visible()
                page.get_by_role('button',name='Disable browser notifications').click()
            elif actual_permission=='denied':
                expect(page.get_by_text('Browser notifications are blocked. In-console notices remain active.')).to_be_visible()
                print('Native headless permission remained denied; verified in-console fallback, not granted OS delivery.',flush=True)
            elif actual_permission=='unsupported':
                expect(page.get_by_text('Browser notifications are unavailable. In-console notices remain active.')).to_be_visible()
            else:
                expect(page.get_by_role('button',name='Enable browser notifications')).to_be_visible()
                print('Native headless permission remains undecided; explicit opt-in available, not verified OS delivery.',flush=True)
            audit('notifications')
            page.keyboard.press('Escape')
            expect(page.get_by_role('dialog',name='Notifications')).to_be_hidden()
            page.get_by_role('link',name='Overview',exact=True).click()
            expect(page.get_by_text('Current snapshot',exact=True)).to_be_visible(timeout=10000)
            # Audit the real visual DOM, no change to the application's CSP.
            audit('overview')
            for width in [375,768,1440]:
                page.set_viewport_size({'width':width,'height':900})
                expect(page.get_by_text('Current snapshot',exact=True)).to_be_visible(timeout=5000)
                page.wait_for_function('() => document.documentElement.scrollWidth <= window.innerWidth + 1',timeout=3000)
            if screenshot := os.environ.get("FUSE_WEB_SCREENSHOT"):
                page.screenshot(path=screenshot, full_page=True)
            assert code not in page.locator('body').inner_text()
            stored=page.evaluate("Object.keys(sessionStorage)")
            assert stored==['fuse.console.session'],stored
            assert page.evaluate("localStorage.getItem('fuse.console.session')===null")
            # Test actual authorized read of the synthetic event without revealing its command.
            result=page.evaluate("async()=>{const r=await fetch('/api/v1/events',{headers:{Authorization:'Bearer '+sessionStorage.getItem('fuse.console.session')}}); return {status:r.status,body:await r.json()}}")
            assert result['status']==200 and len(result['body']['events'])>0
            assert 'fuse-web-fixture' not in str(result['body'])
            assert not page.evaluate('window.__violations'), 'CSP violations before reload: '+str(page.evaluate('window.__violations'))
            # Real signed pending hook fixture, never execute the shell command.
            policy=Path(env['FUSE_HOME'])/'config'/'policy.yaml'
            policy.write_text("rules: [{pattern: '^echo fuse-web-pending', action: approval}]\n");policy.chmod(0o600)
            proc=subprocess.Popen([binary,'hook','evaluate'],stdin=subprocess.PIPE,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,env=env,cwd=home)
            try:
                payload={'hook_event_name':'PreToolUse','tool_name':'Bash','tool_input':{'command':'echo fuse-web-pending-browser'},'session_id':'browser-fixture','tool_use_id':'browser-tool','cwd':str(home)}
                proc.stdin.write(json.dumps(payload).encode());proc.stdin.close()
                expect(page.get_by_role('button',name='Notifications, 1 new')).to_be_visible(timeout=5000)
                page.get_by_role('button',name='Notifications, 1 new').click()
                expect(page.get_by_text('1 verified pending request',exact=True)).to_be_visible()
                assert 'fuse-web-pending-browser' not in page.locator('body').inner_text()
                page.keyboard.press('Escape')
                expect(page.get_by_role('dialog',name='Notifications')).to_be_hidden()
                page.get_by_role('link',name=re.compile('Approvals')).click()
                expect(page.get_by_role('heading',name='Verified pending queue')).to_be_visible()
                page.get_by_role('button',name='Review request').first.click()
                page.get_by_role('button',name='Reveal operation').click()
                expect(page.get_by_text('echo fuse-web-pending-browser',exact=True)).to_be_visible(timeout=5000)
                audit('pending review')
                assert page.get_by_role('button',name='Approve',exact=True).count()==0
                page.keyboard.press('Escape')
                page.get_by_role('link',name='Overview',exact=True).click()
                expect(page.get_by_role('button',name='Notifications, 0 new')).to_be_visible()
                # Reload must not replay old pending notices.
                page.reload(wait_until='domcontentloaded')
                expect(page.get_by_text('Live updates',exact=True)).to_be_visible(timeout=10000)
                expect(page.get_by_role('button',name='Notifications, 0 new')).to_be_visible()
                # Actual network interruption and recovery (no active lease refresh).
                context.set_offline(True)
                expect(page.get_by_text('Updates: stale',exact=True)).to_be_visible(timeout=15000)
                context.set_offline(False)
                expect(page.get_by_text('Live updates',exact=True)).to_be_visible(timeout=15000)
                # A live socket without heartbeats must become stale too.
                # Suspend only this synthetic child server, always resume it.
                os.kill(server.pid, signal.SIGSTOP)
                try:
                    expect(page.get_by_text('Updates: stale',exact=True)).to_be_visible(timeout=15000)
                finally:
                    os.kill(server.pid, signal.SIGCONT)
                expect(page.get_by_text('Live updates',exact=True)).to_be_visible(timeout=15000)
                expect(page.get_by_role('button',name='Notifications, 0 new')).to_be_visible()
            finally:
                if proc.poll() is None: proc.terminate()
                proc.wait(timeout=5)
            page.reload(wait_until='domcontentloaded');expect(page.get_by_text('Connected to local service')).to_be_visible(timeout=10000)
            page.get_by_role('button',name='Log out').click();expect(page.get_by_label('Pairing code',exact=True)).to_be_visible()
            assert page.evaluate("sessionStorage.getItem('fuse.console.session')===null")
            assert not page.evaluate('window.__violations'), 'CSP violations after reload: '+str(page.evaluate('window.__violations'))
            assert not errors,errors
            assert all(x.startswith(url+'/') for x in requests), 'nonlocal request observed'
            print(f'{engine} actual compiled CLI: paired from synthetic TTY; real static host inventory, appearance and notification settings, WCAG axe, DB status, charts, activity and pending review with explicit inert reveal; live signed pending badge/drawer, no repeat notice on reload/reconnect, offline detection, logout cleared; no CSP violations or external requests.')
            browser.close()
    finally:
        if server.poll() is None:
            os.killpg(server.pid,signal.SIGINT)
            try:server.wait(timeout=5)
            except subprocess.TimeoutExpired:server.kill();server.wait()
        os.close(master)
    assert server.returncode==0, 'server did not stop gracefully'
    endpoint=urlparse(url)
    try:
        with socket.create_connection((endpoint.hostname,endpoint.port),timeout=1):
            raise AssertionError('listener still open')
    except ConnectionRefusedError:
        pass
    print('Ctrl-C stopped listener; isolated test state only.')
