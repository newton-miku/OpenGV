#!/usr/bin/env python3
"""Run with: python -B tools/device_profile_ui_test.py --chrome PATH_TO_CHROMIUM

No accountd, login, machine inventory, or external service. The disposable
browser only needs the dashboard assets and the generated loopback responses.
"""
import argparse
import json
import subprocess
import sys
import tempfile
import threading
from contextlib import ExitStack, suppress
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.request import ProxyHandler, build_opener

import websocket

sys.dont_write_bytecode = True
from test_admin_console_browser import Page, check, stop, until

ASSETS = Path(__file__).resolve().parents[1] / 'internal' / 'account'
ID, OFFLINE = '000000101', '000000303'  # Same nine digits in two namespaces.
REPORT, LOGIN = '2024-07-08T09:10:11Z', '2024-07-07T08:00:00Z'
A = '/v1/admin/device-profiles/account/' + ID
G = '/v1/admin/device-profiles/guest/' + ID
O = '/v1/admin/device-profiles/guest/' + OFFLINE
ACCOUNT_BUTTON = '[data-profile-key="account/' + ID + '"]'
GUEST_BUTTON = '[data-profile-key="guest/' + ID + '"]'


def reply(value, status=200):
    return status, 'application/json', json.dumps(value).encode()


def fixture():
    routes = {url: (200, mime, (ASSETS / name).read_bytes()) for url, name, mime in (
        ('/admin/dashboard', 'admin.html', 'text/html; charset=utf-8'),
        ('/admin/admin.js', 'admin.js', 'text/javascript; charset=utf-8'),
        ('/admin/admin.css', 'admin.css', 'text/css; charset=utf-8'))}
    vendor = ASSETS / 'adminassets'
    for asset in vendor.rglob('*'):
        mime = {'.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml'}.get(asset.suffix)
        if mime and asset.is_file():
            routes['/admin/vendor/' + asset.relative_to(vendor).as_posix()] = (200, mime, asset.read_bytes())
    routes['/admin/'] = (200, 'text/html', b'<h1 id="fixtureLogin">Fixture sign in</h1>')
    devices = [dict(id=ID, account='fixture-user', name='fixture-account-device', online=False, lastLoginAt=LOGIN,
                    profile={'uuid': 'injected-list-marker'}, lastActiveIP='192.0.2.77'),
               dict(id=ID, account='', name='fixture-guest', online=True),
               dict(id='invalid/id', account='', name='invalid-id-row', online=True)]
    def activity(rows):
        routes['/v1/admin/activity'] = reply(dict(sampledAt='2024-07-09T00:00:00Z', devices=rows,
                                                   sessions=[], onlineDevices=sum(d['online'] for d in rows)))
    activity(devices)
    profile = dict(type='desktop', os='FixtureOS', osVersion='FixtureOS 4', uuid='fixture-product-uuid',
                   motherboard='<b>fixture-board</b>', cpu='fixture-cpu', nicMAC='fixture-nic',
                   memoryMiB=12288, gpu='fixture-gpu')
    account = dict(kind='account', id=ID, lastActiveIP='192.0.2.10', reportedAt=REPORT, profile=profile)
    routes[A] = reply(account)
    routes[G] = reply(dict(kind='guest', id=ID, lastActiveIP='192.0.2.20'))
    return routes, devices, activity, account


def serve(routes, stack):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            status, mime, body = routes.get(self.path, (404, 'text/plain', b'Fixture not found'))
            self.send_response(status)
            self.send_header('Content-Type', mime)
            self.send_header('Content-Length', str(len(body)))
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Referrer-Policy', 'no-referrer')
            self.send_header('Content-Security-Policy', "default-src 'none'; script-src 'self'; style-src 'self'; "
                             "img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'")
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass
    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    stack.callback(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return 'http://127.0.0.1:' + str(server.server_port)


# Hold an actual fixture response past cancellation to model a late transport.
# Drive the actual auto-refresh callback explicitly instead of flaky sleeps.
PROBE = """(() => {
  const p = window.probe = {calls: [], tick: null, hold: false, release: null, late: 0, logs: 0};
  const fetch_ = window.fetch.bind(window), createURL = URL.createObjectURL.bind(URL);
  window.fetch = async (url, opts = {}) => {
    if (!String(url).startsWith('/v1/admin/device-profiles/')) return fetch_(url, opts);
    p.calls.push([url, opts.method || 'GET', opts.credentials, opts.cache]);
    if (!p.hold) return fetch_(url, opts);
    p.hold = false;
    const res = await fetch_(url, {...opts, signal: undefined}), body = await res.text();
    await new Promise(resolve => { p.release = resolve; });
    p.release = null; if (opts.signal?.aborted) p.late++;
    return new Response(body, {status: res.status, headers: res.headers});
  };
  window.setInterval = fn => { p.tick = fn; return 0; };
  URL.createObjectURL = blob => { p.exported = blob.text().then(JSON.parse); return createURL(blob); };
  for (const key of ['debug', 'info', 'log', 'warn', 'error']) console[key] = () => p.logs++;
  p.fact = label => [...document.querySelectorAll('#deviceProfileFacts dt')]
    .find(dt => dt.textContent === label)?.nextElementSibling.textContent;
})()"""


def browser(exe, root, stack, *, observe=True):
    proc = subprocess.Popen([exe, '--headless=new', '--incognito', '--no-first-run', '--no-default-browser-check',
        '--disable-background-networking', '--disable-component-update', '--disable-sync', '--disable-extensions',
        '--no-proxy-server', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
        '--remote-debugging-address=127.0.0.1', '--remote-debugging-port=0',
        '--user-data-dir=' + str(root), 'about:blank'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    stack.callback(stop, proc)
    portfile = root / 'DevToolsActivePort'
    until(portfile.is_file, 'disposable Chromium ready', 18)
    port = int(portfile.read_text(encoding='ascii').splitlines()[0]); base = 'http://127.0.0.1:' + str(port)
    with build_opener(ProxyHandler({})).open(base + '/json/list', timeout=5) as response:
        target = next(p for p in json.load(response) if p['type'] == 'page' and p['url'] == 'about:blank')
    endpoint = target['webSocketDebuggerUrl']
    check(endpoint.startswith('ws://127.0.0.1:' + str(port) + '/devtools/page/'), 'fixture browser endpoint')
    sock = websocket.create_connection(endpoint, timeout=8, suppress_origin=True, http_no_proxy=['127.0.0.1'])
    stack.callback(sock.close); pg = Page(sock)
    def close():
        with suppress(Exception):
            pg.call('Browser.close')
        with suppress(subprocess.TimeoutExpired):
            proc.wait(timeout=4)
    stack.callback(close)
    pg.call('Runtime.enable'); pg.call('Page.enable'); pg.call('Browser.setDownloadBehavior', behavior='deny')
    if observe:
        pg.call('Page.addScriptToEvaluateOnNewDocument', source=PROBE)
    return pg


def run(exe):
    routes, devices, activity, account = fixture()
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as stack:
        origin = serve(routes, stack); pg = browser(exe, Path(tmp) / 'browser', stack)
        pg.call('Page.navigate', url=origin + '/admin/dashboard#devices'); pg.view('devices')
        pg.expect("document.querySelectorAll('#devices tr').length === 3", 'old-style activity rows')
        check(pg.js("probe.calls.length === 0 && deviceProfile.hidden && "
                    "document.querySelectorAll('#devices button').length === 2"), 'on-demand only; invalid row has no action')
        pg.set('guestProfileId', '123x'); pg.click('#guestProfileLookup button')
        check(pg.js('!guestProfileId.validity.valid && probe.calls.length === 0'), 'invalid manual lookup made no request')
        pg.set('guestProfileId', '')

        pg.click(ACCOUNT_BUTTON); pg.expect("probe.fact('总物理内存') === '12288 MiB'", 'total physical memory in MiB')
        check(pg.js('JSON.stringify(probe.calls[0]) === ' + json.dumps(json.dumps([A, 'GET', 'same-origin', 'no-store'], separators=(',', ':')))), 'scoped no-store read')
        check(pg.js("deviceProfileTitle.textContent.includes('账号设备') && probe.fact('设备形态') === '台式机' && "
                    "probe.fact('设备档案 UUID') === 'fixture-product-uuid' && probe.fact('操作系统') === 'FixtureOS' && "
                    "probe.fact('操作系统版本') === 'FixtureOS 4' && probe.fact('主板') === '<b>fixture-board</b>' && "
                    "!deviceProfileFacts.querySelector('b') && probe.fact('网卡 MAC') === 'fixture-nic' && "
                    "probe.fact('CPU') === 'fixture-cpu' && probe.fact('GPU') === 'fixture-gpu' && "
                    "probe.fact('最近活动 IP') === '192.0.2.10' && deviceProfileFacts.querySelector('time').dateTime === " + json.dumps(REPORT)),
              'all fields, literal DOM text, independent report timestamp')
        routes[A] = reply(dict(kind='account', id=ID, registeredAt=LOGIN, lastLoginAt=LOGIN))
        pg.click('#deviceProfileReload'); pg.expect("probe.fact('档案上报时间（本地）') === '未上报'", 'legacy registration is not a report or heartbeat')
        check(pg.js("devices.querySelector('time').dateTime === " + json.dumps(LOGIN) + " && !deviceProfileFacts.querySelector('time')"), 'keep known account login only in the directory')
        for value, label in [('laptop','笔记本电脑'), ('server','服务器'), ('tablet','平板电脑'), ('phone','手机'),
                             ('vm','虚拟机'), ('other','其他')]:
            account['profile']['type'] = value; routes[A] = reply(account); pg.click('#deviceProfileReload')
            pg.expect('probe.fact("设备形态") === ' + json.dumps(label), 'device form factor: ' + value)

        before = pg.js('probe.calls.length'); activity(list(reversed(devices))); pg.js('probe.tick()')
        pg.expect("devices.rows[0].cells[0].textContent === 'invalid/id'", 'automatic poll replaced list')
        check(pg.js("probe.calls.length === " + str(before) + " && probe.fact('设备档案 UUID') === 'fixture-product-uuid' && "
                    "devices.querySelector('[aria-expanded=true]').dataset.profileKey.startsWith('account/')"), 'poll preserves open selection without detail GET')
        pg.set('deviceQuery', 'fixture-account-device'); pg.click('#exportDevices')
        check(pg.js("probe.exported.then(x => x.devices.length === 1 && Object.keys(x.devices[0]).sort().join(',') === "
                    "'account,id,lastLoginAt,name,online' && !JSON.stringify(x).includes('injected-list-marker'))"), 'existing summary export whitelist')
        check(pg.js("[devices, historyRows].every(e => !e.textContent.includes('fixture-product-uuid') && !e.textContent.includes('192.0.2.10'))"),
              'no profile values in list or hour history')
        pg.set('deviceQuery', ''); pg.click(GUEST_BUTTON)
        pg.expect("probe.fact('最近活动 IP') === '192.0.2.20'", 'guest IP returned without profile')
        check(pg.js("probe.calls.at(-1)[0] === " + json.dumps(G) + " && [...deviceProfileFacts.querySelectorAll('dd')].slice(1).every(dd => dd.textContent === '未上报')"),
              'same row ID in guest namespace; no registration/login/heartbeat fallback')
        activity([devices[0]]); pg.js('probe.tick()'); pg.expect('devices.rows.length === 1', 'guest lease expired')
        check(pg.js("probe.fact('最近活动 IP') === '192.0.2.20'"), 'opened guest panel survives disappearance')
        pg.click('#deviceProfileClose'); check(pg.js('deviceProfile.hidden && !deviceProfileFacts.childElementCount && document.activeElement === deviceQuery'), 'close scrubs panel; missing row focus fallback')

        pg.set('guestProfileId', OFFLINE); pg.click('#guestProfileLookup button')
        pg.expect("deviceProfileNotice.textContent.includes('未找到') && !deviceProfileReload.disabled", '404 or old service without endpoint')
        check(pg.js('probe.calls.at(-1)[0] === ' + json.dumps(O) + ' && !deviceProfileFacts.childElementCount'), 'no stale data on 404')
        routes[O] = reply(dict(kind='guest', id=OFFLINE))
        pg.click('#deviceProfileReload'); pg.expect("deviceProfileFacts.childElementCount === 11 && [...deviceProfileFacts.querySelectorAll('dd')].every(e => e.textContent === '未上报')", 'bare 200 means a binding exists without reported fields')
        routes[O] = reply({}, 403); pg.click('#deviceProfileReload')
        pg.expect("deviceProfileNotice.textContent.includes('无权') && !deviceProfileFacts.childElementCount", 'forbidden read clears fields, stays on dashboard')
        routes[O] = reply(dict(kind='guest', id=OFFLINE, profile=dict(type='vm', os=' ', memoryMiB=0)))
        pg.click('#deviceProfileReload'); pg.expect("probe.fact('设备形态') === '虚拟机'", 'offline guest by exact ID')
        check(pg.js("probe.fact('操作系统') === '未上报' && probe.fact('总物理内存') === '未上报' && probe.fact('最近活动 IP') === '未上报'"), 'partial profile without IP')
        pg.viewport(390, 844); check(pg.js('deviceProfile.getBoundingClientRect().right <= innerWidth + 1 && document.documentElement.scrollWidth <= innerWidth + 1'), 'narrow profile layout')
        pg.viewport(1360, 850); routes[O] = reply(dict(kind='account', id=OFFLINE, profile=account['profile']))
        pg.click('#deviceProfileReload'); pg.expect("deviceProfileNotice.textContent.includes('不符') && !deviceProfileFacts.childElementCount", 'mismatched envelope never rendered')
        pg.click('#deviceProfileClose'); check(pg.js('document.activeElement === guestProfileId'), 'lookup focus restored')

        activity(devices); pg.js('probe.tick()'); pg.expect('devices.rows.length === 3', 'refreshed fixture directory')
        routes[A] = reply({}, 401); pg.js('probe.hold = true'); pg.click(ACCOUNT_BUTTON)
        pg.expect('probe.release', 'old fetch held'); pg.click(GUEST_BUTTON)
        pg.expect("probe.fact('最近活动 IP') === '192.0.2.20'", 'new selection won')
        pg.js('probe.release()'); pg.expect("probe.late === 1 && !deviceProfile.hidden && location.pathname === '/admin/dashboard' && probe.fact('最近活动 IP') === '192.0.2.20'", 'late obsolete 401 did not redirect')
        routes[A] = reply(account); pg.js('probe.hold = true'); pg.click(ACCOUNT_BUTTON); pg.expect('probe.release', 'held read before leaving')
        pg.click('[data-section=sessions]'); pg.view('sessions'); pg.js('probe.release()')
        pg.expect("probe.late === 2 && deviceProfile.hidden && !deviceProfileFacts.childElementCount && guestProfileId.value === ''", 'leave cancels, scrubs and ignores late success')
        pg.click('[data-section=devices]'); pg.view('devices'); pg.click(ACCOUNT_BUTTON)
        pg.expect("probe.fact('设备档案 UUID') === 'fixture-product-uuid'", 'explicit re-open after leaving')
        pg.js("window.dispatchEvent(new Event('pagehide'))"); check(pg.js('deviceProfile.hidden && !deviceProfileFacts.childElementCount'), 'pagehide scrubs transient data')
        check(pg.js('probe.logs === 0 && localStorage.length === 0 && sessionStorage.length === 0') and pg.errors == 0,
              'no console output, web storage or browser exceptions')
        routes[A] = reply({}, 401); pg.click(ACCOUNT_BUTTON)
        pg.expect("location.pathname === '/admin/' && document.querySelector('#fixtureLogin')", 'current 401 returns to login')
    print('PASS: isolated Chromium; on-demand rows/offline lookup, seven form factors, partial data, refresh, privacy, races, 404 and 401')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--chrome', required=True, help='Local Chromium/Chrome/Edge executable')
    run(parser.parse_args().chrome)
