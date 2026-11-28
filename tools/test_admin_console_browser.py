#!/usr/bin/env python3
"""Exercise the embedded admin console in a fresh local service, never against production.
Requires Python with cryptography/websocket-client, a Chromium executable and built accountd.
"""
import argparse
import base64
import hashlib
import ipaddress
import json
import queue
import re
import secrets
import ssl
import subprocess
import tempfile
import threading
import time
from contextlib import ExitStack, suppress
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import HTTPSHandler, ProxyHandler, Request, build_opener

import websocket
from smoke_accountd_admin_web import (run as read_only_smoke, validate_system_snapshot, validate_audit, validate_health)
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID


def check(ok, label):
    if not ok:
        raise AssertionError(label)


def until(fn, label, timeout=12):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = fn()
        if result:
            return result
        time.sleep(0.09)
    raise TimeoutError(label)


def tls_files(root):
    key = ec.generate_private_key(ec.SECP256R1())
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, 'OpenGV loopback fixture')])
    now = datetime.now(timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(key.public_key())
            .serial_number(x509.random_serial_number()).not_valid_before(now - timedelta(minutes=2))
            .not_valid_after(now + timedelta(hours=1)).add_extension(
                x509.SubjectAlternativeName([x509.IPAddress(ipaddress.ip_address('127.0.0.1'))]), critical=False)
            .sign(key, hashes.SHA256()))
    (root / 'cert').write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    (root / 'key').write_bytes(key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8,
                                                 serialization.NoEncryption()))
    pub = key.public_key().public_bytes(serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo)
    return base64.b64encode(hashlib.sha256(pub).digest()).decode('ascii')


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


class Page:
    def __init__(self, sock):
        self.sock, self.n, self.errors = sock, 0, 0

    def call(self, method, **params):
        self.n += 1
        self.sock.send(json.dumps(dict(id=self.n, method=method, params=params)))
        while True:
            msg = json.loads(self.sock.recv())
            if msg.get('method') == 'Runtime.exceptionThrown':
                self.errors += 1
            if msg.get('id') == self.n:
                if 'error' in msg:
                    raise RuntimeError('DevTools method failed: ' + method)
                return msg.get('result', {})

    def js(self, expression):
        r = self.call('Runtime.evaluate', expression=expression, awaitPromise=True, returnByValue=True)
        if 'exceptionDetails' in r:
            raise RuntimeError('page script did not complete')
        return r['result'].get('value')

    def expect(self, expression, label):
        until(lambda: self.js('Boolean(' + expression + ')'), label)

    def click(self, selector):
        self.js('document.querySelector(' + json.dumps(selector) + ').click()')

    def set(self, id_, value, event='input'):
        self.js('((e,v)=>{e.value=v;e.dispatchEvent(new Event(' + json.dumps(event) + ',{bubbles:true}))})'
                '(document.getElementById(' + json.dumps(id_) + '),' + json.dumps(value) + ')')

    def view(self, section):
        self.expect("document.querySelector('.view:not([hidden])')?.id === 'view-" + section +
                    "' && document.querySelector('[aria-current=page]')?.dataset.section === '" + section + "'",
                    'visible section and navigation: ' + section)
        shared_refresh_hidden = section not in ('overview', 'devices', 'sessions')
        self.expect("document.getElementById('activityTools')?.hidden === " + str(shared_refresh_hidden).lower(),
                    'activity-only refresh visibility: ' + section)

    def viewport(self, width, height):
        self.call('Emulation.setDeviceMetricsOverride', width=width, height=height, deviceScaleFactor=1, mobile=False)

    def screenshot(self, dest):
        if dest:
            data = self.call('Page.captureScreenshot', format='png', captureBeyondViewport=False)
            Path(dest).write_bytes(base64.b64decode(data['data'], validate=True))


# Test-only observation of the dashboard fetch. Real data still comes from the disposable HTTPS server.
SYSTEM_PROBE = """(() => {
  const original = window.fetch.bind(window);
  const p = window.__systemProbe = {calls: 0, live: null, distinct: [], fixture: null, fail: false};
  window.fetch = async (url, opts) => {
    if (new URL(url instanceof Request ? url.url : url, location.href).pathname !== '/v1/admin/system') return original(url, opts);
    p.calls++;
    if (p.fail) return new Response(null, {status: 503});
    if (p.fixture) return new Response(JSON.stringify(p.fixture), {headers: {'Content-Type':'application/json'}});
    const r = await original(url, opts);
    if (r.ok) {
      p.live = await r.clone().json();
      if (p.distinct.at(-1) !== p.live.sampledAt) p.distinct.push(p.live.sampledAt);
    }
    return r;
  };
})();"""


def system_page(pg, args):
    check(pg.js('window.__systemProbe.calls') == 0, 'overview did not sample the system API')
    pg.click('[data-section=system]'); pg.view('system')
    pg.expect("__systemProbe.live && document.querySelector('#sysPlatform').textContent.includes(__systemProbe.live.platform)",
              'rendered the real platform and process snapshot')
    validate_system_snapshot(pg.js('__systemProbe.live'))
    pg.expect("Number(document.querySelector('#sysRoutines').textContent) > 0", 'real goroutine count')
    # Wait for the actual visible-page timer, not a synthetic click or a fixed sleep.
    until(lambda: pg.js('__systemProbe.distinct.length >= 3'), 'two fresh automatic samples', timeout=52)
    pg.expect("!document.querySelector('#systemRefresh').disabled", 'automatic sample rendered')
    check(pg.js("document.querySelector('#sysTrend')?.getBoundingClientRect().height > 0"), 'trend is visible')
    check(pg.js('document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1'), 'desktop dashboard overflow')
    pg.expect("document.querySelector('#sysCpuPlot circle, #sysMemoryPlot circle')", 'observed chart samples')
    pg.screenshot(args.system_desktop_png)
    pg.viewport(390, 844)
    check(pg.js('document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1'), 'mobile dashboard overflow')
    pg.screenshot(args.system_mobile_png)
    pg.viewport(1360, 850)

    def refresh():
        pg.expect("!document.querySelector('#systemRefresh').disabled", 'manual refresh enabled')
        pg.click('#systemRefresh')

    # Deterministic display edges after (not instead of) the live check and screenshots.
    pg.js("""(() => {const f = structuredClone(__systemProbe.live); f.sampledAt = new Date(Date.parse(f.sampledAt)+1000).toISOString();
              f.host = {load:[0.25,1,2.5], cpuPercent:0, memory:{totalBytes:100,availableBytes:75,usedBytes:25},
                        dataDisk:{totalBytes:100,availableBytes:60,usedBytes:30}};
              __systemProbe.fixture = f; return true;})()""")
    refresh()
    for id_, value in [('sysCpu', 0), ('sysMemory', 25), ('sysDisk', 30)]:
        pg.expect("(() => {const t=document.getElementById('"+id_+"').textContent;return t.includes('%') && parseFloat(t)==="+str(value)+"})()",
                  'measured percentage (disk excludes reservations): ' + id_)
    pg.expect("document.querySelector('#sysLoad').textContent.includes('0.25')", 'load is an average, not a percentage')
    pg.js("__systemProbe.fail = true"); refresh()
    pg.expect("document.querySelector('#systemStatus').classList.contains('error')", 'sample failure visible')
    pg.js("__systemProbe.fail = false; Object.assign(__systemProbe.fixture.host,{load:null,memory:null,dataDisk:null,cpuPercent:null}); __systemProbe.fixture.sampledAt=new Date(Date.parse(__systemProbe.fixture.sampledAt)+1000).toISOString()")
    refresh()
    pg.expect("!document.querySelector('#systemStatus').classList.contains('error') && ['sysCpu','sysMemory','sysDisk','sysLoad'].every(id=>!/[0-9]/.test(document.getElementById(id).textContent))", 'missing metrics are not zero or stale values')
    pg.js("__systemProbe.fixture = null")
    pg.click('[data-section=overview]'); pg.view('overview')
    check(pg.js("(() => {const n=__systemProbe.calls;document.dispatchEvent(new Event('visibilitychange'));return __systemProbe.calls===n})()"),
          'inactive section did not request system data')
    print('SYSTEM_LIVE=PASS SYSTEM_AUTO_REFRESH=PASS SYSTEM_MISSING_ZERO=PASS SYSTEM_ERROR_RECOVERY=PASS SYSTEM_RESPONSIVE=PASS', flush=True)


def moderation_pages(pg, args):
    pg.click('[data-section="risk-rules"]'); pg.view("risk-rules")
    pg.expect("!document.getElementById('riskFields').disabled", "risk list loaded")
    expires = pg.js("""(() => {
        const d = new Date(Date.now() + 900000), pad = n => String(n).padStart(2, "0");
        const local = `${d.getFullYear()}-${pad(d.getMonth()+1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
        return {local, utc: Date.parse(local), zone: Intl.DateTimeFormat().resolvedOptions().timeZone};
    })()""")
    check(expires["zone"] == "Asia/Shanghai", "moderation local timezone")
    for kind, value, shown in [("ip", "192.0.2.93/24", "192.0.2.0/24"), ("account", "fixture-blocked", "fixture-blocked"),
                               ("device", "000000101", "000000101")]:
        pg.set("riskKind", kind, "change"); pg.set("riskValue", value)
        pg.set("riskReason", "仅测试记录"); pg.set("riskExpiry", expires["local"] if kind == "ip" else "")
        pg.click("#riskSubmit")
        pg.expect("!document.getElementById('riskFields').disabled && [...document.querySelectorAll('#riskRows td')].some(c => c.textContent === "
                  + json.dumps(shown) + ")", "risk creation visible: " + kind)
    rules = pg.js("fetch('/v1/admin/risk-rules').then(r=>r.json()).then(r=>r.rules)")
    check(len(rules) == 3 and any(r["kind"] == "ip" and r["value"] == "192.0.2.0/24" and
                                 int(datetime.fromisoformat(r["expiresAt"].replace("Z", "+00:00")).timestamp()*1000) == expires["utc"] for r in rules),
          "risk local expiry round-trip")
    pg.screenshot(args.risk_png)
    pg.set("riskKind", "ip", "change"); pg.set("riskValue", "192.0.2.18/24"); pg.click("#riskSubmit")
    pg.expect("document.getElementById('riskNotice').textContent.includes('已存在') && !document.getElementById('riskFields').disabled", "canonical duplicate logged")
    pg.js("window.confirm = () => false")
    pg.click('#riskRows [aria-label="解除规则：000000101"]')
    check(pg.js("fetch('/v1/admin/risk-rules').then(r=>r.json()).then(r=>r.rules.length)") == 3, "cancel keeps the rule")
    pg.js("window.confirm = () => true")
    pg.click('#riskRows [aria-label="解除规则：000000101"]')
    pg.expect("document.getElementById('riskNotice').textContent.includes('规则已解除') && !document.querySelector('#riskRows [aria-label=\"解除规则：000000101\"]')", "rule removed")

    pg.click('[data-section="announcements"]'); pg.view("announcements")
    pg.expect("!document.getElementById('announcementFields').disabled", "announcement list loaded")
    initial = pg.js("fetch('/v1/announcements', {credentials:'omit'}).then(r=>r.headers.get('ETag'))")
    title, body = "维护公告（测试）", "第一行\n第二行 <示例>"
    pg.set("announcementTitle", title); pg.set("announcementBody", body); pg.set("announcementExpiry", expires["local"])
    pg.click("#announcementSubmit")
    pg.expect("!document.getElementById('announcementFields').disabled && document.getElementById('announcementRows').querySelector('strong')?.textContent === " + json.dumps(title),
              "announcement published")
    pg.click("#announcementRows summary")
    check(pg.js("document.querySelector('#announcementRows .notice-body').textContent") == body, "announcement text and newlines preserved")
    check(pg.js("document.querySelector('#announcementRows .notice-body').children.length") == 0, "announcement rendered as plain text")
    pg.screenshot(args.announcement_png)
    feed = pg.js("fetch('/v1/announcements', {credentials:'omit'}).then(async r=>({tag:r.headers.get('ETag'), rows:(await r.json()).announcements}))")
    n = feed["rows"][0]
    check(feed["tag"] != initial and len(feed["rows"]) == 1 and n["version"] == 1 and n["body"] == body and
          int(datetime.fromisoformat(n["expiresAt"].replace("Z", "+00:00")).timestamp()*1000) == expires["utc"], "public announcement and expiry")
    pg.click('#announcementRows [aria-label="编辑公告：' + title + '"]')
    pg.set("announcementTitle", "维护公告（已更新）"); pg.click("#announcementSubmit")
    pg.expect("!document.getElementById('announcementFields').disabled && document.querySelector('#announcementRows strong')?.textContent === '维护公告（已更新）'", "normal update visible")
    pg.click('#announcementRows [aria-label="编辑公告：维护公告（已更新）"]')
    pg.set("announcementBody", "应保留的旧版本草稿")
    edit = dict(title="维护公告（另一管理员）", body=body, version=2, expiresAt=None)
    status = pg.js("fetch(" + json.dumps("/v1/admin/announcements/" + n["id"]) +
                   ", {method:'PUT',headers:{'Content-Type':'application/json'},body:" + json.dumps(json.dumps(edit)) + "}).then(r=>r.status)")
    check(status == 200, "independent authorized edit")
    pg.click("#announcementSubmit")
    pg.expect("document.getElementById('announcementNotice').textContent.includes('版本冲突') && document.getElementById('announcementSubmit').disabled && document.getElementById('announcementBody').value === '应保留的旧版本草稿'",
              "stale editor preserves draft and locks submit")
    pg.click("#announcementCancel")
    pg.click('#announcementRows [aria-label="撤回公告：维护公告（另一管理员）"]')
    pg.expect("document.getElementById('announcementNotice').textContent.includes('公告已撤回') && !document.querySelector('#announcementRows strong')", "withdrawal visible")
    check(pg.js("fetch('/v1/announcements', {credentials:'omit'}).then(r=>r.json()).then(r=>r.announcements.length)") == 0, "withdrawn public feed empty")
    audit = pg.js("fetch('/v1/admin/audit').then(r=>r.json())")
    actions = {e["action"] for e in audit["events"] if e["result"] == "success"}
    check({"risk.create", "risk.delete", "announcement.create", "announcement.update", "announcement.delete"} <= actions, "audited moderation operations")
    print("RISK_FORM=PASS ANNOUNCEMENT_LIFECYCLE=PASS LOCAL_TIME=Asia/Shanghai MODERATION_AUDIT=PASS", flush=True)

def run(args):
    with tempfile.TemporaryDirectory(prefix='opengv-console-') as directory, ExitStack() as stack:
        root = Path(directory)
        pin = tls_files(root)
        admin, initial, replacement = (secrets.token_urlsafe(24) for _ in range(3))
        (root / 'admin').write_text(admin, encoding='ascii')
        (root / 'turn').write_text(secrets.token_hex(32), encoding='ascii')
        def start_accountd():
            proc = subprocess.Popen([str(Path(args.accountd).resolve()), 'serve', '-listen', '127.0.0.1:0',
                                     '-data-dir', str(root / 'db'), '-tls-cert', str(root / 'cert'), '-tls-key', str(root / 'key'),
                                     '-admin-user', 'fixture-admin', '-admin-password-file', str(root / 'admin'),
                                     '-turn-secret-file', str(root / 'turn')], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
            stack.callback(stop, proc)
            lines = queue.Queue()
            threading.Thread(target=lambda: lines.put(proc.stderr.readline()), daemon=True).start()
            ready = re.fullmatch(rb'OpenGV account listening on (https://127\.0\.0\.1:[0-9]+)', lines.get(timeout=12).strip())
            check(ready, 'fixture service ready'); origin = ready.group(1).decode('ascii')
            return proc, origin
        proc, origin = start_accountd()
        client = build_opener(ProxyHandler({}), HTTPSHandler(context=ssl.create_default_context(cafile=str(root / 'cert'))))
        def post(path, fields, token=None):
            headers = {'Content-Type': 'application/json'}
            if token:
                headers['Authorization'] = 'Bearer ' + token
            with client.open(Request(origin + path, json.dumps(fields).encode(), headers), timeout=6) as resp:
                return resp.read(64 << 10)

        profile = root / 'browser'
        chrome = subprocess.Popen([args.chrome, '--headless=new', '--no-first-run', '--no-default-browser-check',
                                   '--disable-background-networking', '--disable-sync', '--disable-component-update',
                                   '--remote-debugging-address=127.0.0.1', '--remote-debugging-port=0',
                                   '--user-data-dir=' + str(profile), '--ignore-certificate-errors-spki-list=' + pin,
                                   'about:blank'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        stack.callback(stop, chrome)
        portfile = profile / 'DevToolsActivePort'
        until(portfile.is_file, 'isolated Chromium ready', 18)
        port = int(portfile.read_text(encoding='ascii').splitlines()[0])
        with client.open('http://127.0.0.1:' + str(port) + '/json/list', timeout=5) as resp:
            target = next(r for r in json.load(resp) if r['type'] == 'page' and r['url'] == 'about:blank')
        endpoint = target['webSocketDebuggerUrl']
        check(endpoint.startswith('ws://127.0.0.1:' + str(port) + '/devtools/page/'), 'isolated browser endpoint')
        sock = websocket.create_connection(endpoint, timeout=8, suppress_origin=True, http_no_proxy=['127.0.0.1'])
        stack.callback(sock.close)
        pg = Page(sock)
        def close_browser():
            with suppress(Exception):
                pg.call('Browser.close')
            with suppress(subprocess.TimeoutExpired):
                chrome.wait(timeout=4)
        stack.callback(close_browser)
        pg.call('Runtime.enable'); pg.call('Page.enable'); pg.viewport(1360, 850)
        pg.call('Emulation.setTimezoneOverride', timezoneId='Asia/Shanghai')
        downloads = root / 'exports'; downloads.mkdir()
        pg.call('Browser.setDownloadBehavior', behavior='allow', downloadPath=str(downloads))
        pg.call('Page.addScriptToEvaluateOnNewDocument', source=SYSTEM_PROBE)
        pg.call('Page.navigate', url=origin + '/admin/')
        pg.expect("document.querySelector('#username')", 'login form')
        pg.set('username', 'fixture-admin'); pg.set('password', admin)
        pg.click('form[action="/admin/login"] button')
        pg.view('overview')
        pg.expect("document.querySelector('#deviceCount')?.textContent === '0'", 'empty snapshot')
        check(pg.js("document.querySelector('#sidebar').getBoundingClientRect().right <= document.querySelector('.workspace').getBoundingClientRect().left + 1"), 'desktop sidebar geometry')
        print('FORM_LOGIN=PASS OVERVIEW=PASS DESKTOP_LAYOUT=PASS', flush=True)
        system_page(pg, args)

        pg.click('[data-section=accounts]'); pg.view('accounts')
        pg.expect("document.querySelector('#accountNotice').textContent.includes('共 0 个账号')", 'empty directory')
        pg.set('newUsername', 'lab-user'); pg.set('newPassword', initial); pg.click('#createUser')
        pg.expect("document.querySelector('#accounts a') && !document.querySelector('#createUser').disabled", 'account created')
        pg.set('newUsername', 'lab-user'); pg.set('newPassword', replacement); pg.click('#createUser')
        pg.expect("document.querySelector('#accountNotice').textContent.includes('已存在')", 'duplicate preserved')
        for label in ['Console-A', 'Console-B']:
            data = json.loads(post('/v1/login', dict(username='lab-user', password=initial, deviceName=label,
                                                     installation=secrets.token_urlsafe(32))))
            if label == 'Console-B':
                try:
                    with client.open(Request(origin + '/v1/admin/system', headers={'Authorization': 'Bearer ' + data['token']}), timeout=6):
                        raise AssertionError('regular device credentials read system metrics')
                except HTTPError as err:
                    with err:
                        check(err.code == 401, 'ordinary device token cannot read dashboard metrics')
                post('/v1/logout', {}, data['token'])
        pg.click('#reloadAccounts')
        pg.expect("document.querySelector('#accounts td:nth-child(2)')?.textContent === '2' && document.querySelector('#accounts td:nth-child(3)')?.textContent === '1'", 'enrolled versus signed in')
        pg.click('#accounts a'); pg.view('devices')
        pg.expect("!document.querySelector('#deviceScope').hidden && document.querySelectorAll('#devices .presence').length === 2", 'account scoped devices')
        pg.set('deviceStatus', 'offline', 'change'); pg.expect("document.querySelectorAll('#devices tr').length === 1 && document.querySelector('#devices .offline')", 'offline filter')
        pg.expect("!document.querySelector('#exportDevices').disabled", 'filtered export enabled')
        pg.click('#exportDevices')
        saved = until(lambda: next(downloads.glob('*.json'), None), 'local filtered JSON download')
        exported = json.loads(saved.read_text(encoding='utf-8-sig'))
        records = exported['devices']
        check(len(records) == 1 and records[0]['name'] == 'Console-B' and records[0]['online'] is False
              and set(records[0]) == {'id','name','account','online','lastLoginAt'}, 'filtered export content and privacy')
        pg.set('deviceQuery', 'no-match'); pg.expect("!document.querySelector('#devices .presence')", 'search without matches')
        pg.click('#deviceClear'); pg.expect("document.querySelectorAll('#devices .presence').length === 2", 'clear filters')
        pg.click('[data-section=overview]'); pg.view('overview'); pg.expect("document.querySelector('#onlineDevices').textContent === '1'", 'overview totals')
        pg.expect("['onlineAccountDevices','onlineGuests','offlineEnrolled','recentLoginDevices'].every((id,i) => document.getElementById(id)?.textContent.trim() === ['1','0','1','2'][i])", 'business counters count known enrollment and guest states')
        pg.expect("document.querySelector('#admissionsToday').textContent.includes('0') && !/[0-9]/.test(document.querySelector('#admissionsYesterday').textContent)", 'no admission vs. no prior day coverage')
        pg.screenshot(args.desktop_png)
        pg.click('a[href="#devices?status=online"]'); pg.view('devices')
        pg.expect("document.querySelectorAll('#devices tr').length === 1 && document.querySelector('#devices .online')", 'online metric shortcut')
        pg.click('[data-section=overview]'); pg.click('.metric-action a[href="#devices"]'); pg.view('devices')
        pg.expect("document.querySelector('#deviceStatus').value === 'all' && document.querySelectorAll('#devices .presence').length === 2", 'all devices shortcut resets status')
        print('ACCOUNT_CREATE=PASS DUPLICATE=PASS DIRECTORY=PASS DEVICE_FILTERS=PASS', flush=True)

        pg.click('[data-section=sessions]'); pg.view('sessions'); pg.set('signalFilter', 'admitted', 'change')
        pg.expect("document.querySelector('#signalNote').textContent.includes('媒体') && document.querySelector('#sessions').textContent.includes('没有')", 'signaling empty and definition')
        pg.click('[data-section=settings]'); pg.view('settings'); pg.expect("!document.querySelector('#save').disabled", 'config loaded')
        pg.set('stun', 'draft.example.test:3478')
        pg.click('[data-section=health]'); pg.view('health')
        pg.expect("Number(document.querySelector('#healthRequests').textContent.replace(/[^0-9]/g,'')) > 0", 'HTTP requests measured')
        validate_health(pg.js("fetch('/v1/admin/health').then(r=>r.json())"))
        pg.screenshot(args.health_png)
        pg.click('[data-section=audit]'); pg.view('audit')
        pg.expect("document.querySelector('#auditEvents').textContent.includes('201')", 'account creation recorded')
        audit = pg.js("fetch('/v1/admin/audit').then(r=>r.json())"); validate_audit(audit)
        check(any(e['action'] == 'account.create' and e['result'] == 'success' and e['status'] == 201 for e in audit['events']), 'real successful creation')
        check(any(e['action'] == 'account.create' and e['result'] == 'failed' and e['status'] == 409 for e in audit['events']), 'duplicate not reported as success')
        pg.set('auditAction', 'account.create', 'change'); pg.set('auditResult', 'failed', 'change')
        pg.expect("document.querySelector('#auditEvents').textContent.includes('409') && !document.querySelector('#auditEvents').textContent.includes('201')", 'audit filters isolate failed operations')
        pg.click('[data-section=settings]'); pg.view('settings')
        check(pg.js("document.querySelector('#stun').value === 'draft.example.test:3478'"), 'draft preserved on navigation')
        code = pg.js("(async()=>{const url='/v1/admin/config', c=await (await fetch(url)).json(); c.ice.stun='other.example.test:3478'; return (await fetch(url,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({revision:c.revision,ice:c.ice})})).status})()")
        check(code == 200, 'parallel edit in local fixture')
        pg.click('#save'); pg.expect("document.querySelector('#notice').textContent.includes('草稿已保留') && document.querySelector('#save').disabled && document.querySelector('#stun').value === 'draft.example.test:3478'", 'config conflict preserves draft')
        pg.call('Page.reload'); pg.view('settings'); pg.expect("document.querySelector('#stun').value === 'other.example.test:3478'", 'refreshed session and published config')
        print('SIGNALING=PASS CONFIG_CONFLICT=PASS REFRESH=PASS', flush=True)
        moderation_pages(pg, args)

        pg.viewport(390, 844)
        pg.expect("getComputedStyle(document.querySelector('#menuToggle')).display !== 'none' && getComputedStyle(document.querySelector('#sidebar')).display === 'none'", 'closed mobile navigation')
        pg.click('#menuToggle')
        pg.expect("document.querySelector('#menuToggle').getAttribute('aria-expanded') === 'true' && getComputedStyle(document.querySelector('#sidebar')).display !== 'none'", 'open mobile drawer')
        check(pg.js('document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1'), 'mobile horizontal overflow')
        pg.screenshot(args.mobile_png)
        pg.click('[data-section=accounts]'); pg.view('accounts')
        pg.expect("document.querySelector('#menuToggle').getAttribute('aria-expanded') === 'false'", 'drawer closes after navigation')
        pg.click('form[action="/admin/logout"] button'); pg.expect("location.pathname === '/admin/' && document.querySelector('#username')", 'logout')
        check(pg.js("fetch('/v1/admin/accounts').then(r=>r.status)") == 401, 'directory after logout')
        check(pg.js("fetch('/v1/admin/system').then(r=>r.status)") == 401, 'metrics after logout')
        check(pg.js("Promise.all(['/v1/admin/risk-rules','/v1/admin/announcements'].map(u=>fetch(u).then(r=>r.status)))") == [401, 401], 'moderation after logout')
        check(pg.errors == 0, 'no uncaught page exceptions')
        print('MOBILE_DRAWER=PASS LOGOUT=PASS JS_ERRORS=0 CONSOLE_BROWSER_SMOKE=PASS', flush=True)
        read_only_smoke(argparse.Namespace(origin=origin, username='fixture-admin', password_file=root / 'admin',
                                           ca_file=str(root / 'cert'), config_sha256=None))
        # Destructive checks below exist only in this program's disposable HTTPS/database fixture.
        pg.viewport(1360, 850)
        pg.set('username', 'fixture-admin'); pg.set('password', admin)
        pg.click('form[action="/admin/login"] button'); pg.view('overview')
        old_api = json.loads(post('/v1/admin/login', dict(username='fixture-admin', password=admin)))['token']
        rotated = secrets.token_urlsafe(24)
        pg.click('[data-section=security]'); pg.view('security')
        pg.expect("!document.querySelector('#passwordSubmit').disabled && ['adminCurrentPassword','adminNewPassword','adminConfirmPassword'].every(id=>{const f=document.getElementById(id);return f?.type==='password' && !f.value})",
                  'initial security form is enabled and contains no passwords')
        pg.screenshot(args.security_png)
        def fields(old, new, repeat):
            for id_, value in [('adminCurrentPassword', old), ('adminNewPassword', new), ('adminConfirmPassword', repeat)]:
                pg.set(id_, value)
        fields(admin, rotated, rotated + 'x'); pg.click('#passwordSubmit')
        pg.expect("document.querySelector('#passwordNotice').classList.contains('error') || !document.querySelector('#changeAdminPassword').checkValidity()", 'mismatched confirmation prevented')
        fields(secrets.token_urlsafe(20), rotated, rotated); pg.click('#passwordSubmit')
        pg.expect("document.querySelector('#passwordNotice').classList.contains('error') && !document.querySelector('#passwordSubmit').disabled", 'wrong current credential rejected without logout')
        check(pg.js("fetch('/v1/admin/health').then(r=>r.status)") == 200, 'failed change kept session')
        fields(admin, rotated, rotated); pg.click('#passwordSubmit')
        pg.expect("location.pathname === '/admin/' && document.querySelector('#username')", 'rotation requires login')
        check(pg.js("fetch('/v1/admin/audit').then(r=>r.status)") == 401, 'former web session gone')
        def expect_error(req, status, label):
            try:
                with client.open(req, timeout=6):
                    raise AssertionError(label)
            except HTTPError as err:
                with err:
                    check(err.code == status, label)
        expect_error(Request(origin + '/v1/admin/health', headers={'Authorization':'Bearer ' + old_api}), 401, 'former management token revoked')
        pg.set('username', 'fixture-admin'); pg.set('password', rotated); pg.click('form[action="/admin/login"] button'); pg.view('overview')
        pg.click('[data-section=audit]'); pg.view('audit')
        live_audit = pg.js("fetch('/v1/admin/audit').then(r=>r.json())"); validate_audit(live_audit)
        check(any(e['action']=='admin.password' and e['result']=='success' and e['status']==204 for e in live_audit['events']), 'rotation event recorded')
        check(pg.errors == 0, 'no uncaught page exceptions in rotation flow')
        stop(proc)
        _, origin = start_accountd()  # same directory/cert/arguments and untouched original bootstrap file
        expect_error(Request(origin + '/v1/admin/login', json.dumps({'username':'fixture-admin','password':admin}).encode(),
                             headers={'Content-Type':'application/json'}), 401, 'bootstrap did not reactivate on restart')
        # Feed the read-only release smoke the current secret, never the superseded bootstrap.
        current_pw_path = root / 'fixture-current'; current_pw_path.write_text(rotated, encoding='ascii')
        read_only_smoke(argparse.Namespace(origin=origin, username='fixture-admin', password_file=current_pw_path,
                                           ca_file=str(root / 'cert'), config_sha256=None))
        print('BUSINESS=PASS FILTERED_EXPORT=PASS HEALTH=PASS AUDIT_FILTERS=PASS ROTATION=PASS OLD_API_REVOKED=PASS RESTART_NEW_PASSWORD_ONLY=PASS', flush=True)


if __name__ == '__main__':
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--accountd', required=True); ap.add_argument('--chrome', required=True)
    ap.add_argument('--desktop-png'); ap.add_argument('--mobile-png')
    ap.add_argument('--system-desktop-png'); ap.add_argument('--system-mobile-png'); ap.add_argument('--health-png')
    ap.add_argument('--security-png', help='capture the empty password form, never entered credentials')
    ap.add_argument('--risk-png'); ap.add_argument('--announcement-png')
    run(ap.parse_args())
