#!/usr/bin/env python3
"""Visual contract for the embedded admin assets. No service, login, real data or writes to an API.

Run: python -B tools/test_admin_bluewhite.py --chrome PATH [--out reports/ui-bluewhite]
Requires the existing admin browser test dependencies: websocket-client and cryptography.
"""
import argparse
import json
import subprocess
import threading
from contextlib import ExitStack, suppress
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.parse import urlsplit
from urllib.request import ProxyHandler, build_opener

import websocket
from test_admin_console_browser import Page, check, stop, until


ASSETS = Path(__file__).resolve().parents[1] / "internal" / "account"
STATIC = {
    "/admin/": ("admin_login.html", "text/html; charset=utf-8"),
    "/admin/dashboard": ("admin.html", "text/html; charset=utf-8"),
    "/admin/admin.css": ("admin.css", "text/css"), "/admin/admin.js": ("admin.js", "text/javascript"),
    "/admin/vendor/tabler-1.7.5.min.css": ("adminassets/tabler-1.7.5.min.css", "text/css"),
    "/admin/vendor/tabler-icons.svg": ("adminassets/tabler-icons.svg", "image/svg+xml"),
}
# Only these pre-enumerated embedded controls are served (never map a request path onto the filesystem).
for control in (ASSETS / "adminassets" / "controls").glob("*.svg"):
    STATIC["/admin/vendor/controls/" + control.name] = (control.relative_to(ASSETS), "image/svg+xml")
CSP = ("default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; "
       "base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
HOUR = datetime(2026, 5, 1, 6, tzinfo=timezone.utc)
STAMP = HOUR.isoformat()


def day(date, count):
    return dict(date=date, count=count, partial=False, capped=False)


def activity():
    devices = [dict(id=f"{n:09d}", name=name, account=acct, online=online, lastLoginAt=STAMP)
               for n, (name, acct, online) in enumerate([("演示工作站", "demo", True),
                                                         ("访客设备", "", True),
                                                         ("备用终端", "demo", False)], start=1)]
    return dict(sampledAt=STAMP, onlineDevices=2, activeRemoteSessions=1, devices=devices,
                sessions=[dict(controller=devices[1]["id"], target=devices[0]["id"], state="admitted")],
                controllerAdmissions=dict(timezone="UTC+08:00", startedAt="2026-04-01T00:00:00Z",
                                          today=day("2026-05-01", 2), yesterday=day("2026-04-30", 4)))


def history():
    metrics = ("onlineDevices onlineAccountDevices onlineGuestDevices activeRemoteSessions signalingSessions "
               "cpuPercent memoryPercent dataDiskPercent heapBytes goroutines load1").split()
    buckets = []
    for idx in range(24):
        n = (2, 3, 4, 3, 2, 1)[idx % 6]
        bucket = dict.fromkeys(metrics)
        bucket.update(at=(HOUR - timedelta(hours=23 - idx)).isoformat(), samples=24, http=None,
                      onlineDevices=dict(avg=n, max=n + 1, last=n))
        buckets.append(bucket)
    return dict(sampledAt=STAMP, lastSampleAt=STAMP, intervalSeconds=60, bucketSeconds=3600,
                retentionHours=720, collectionError=False, buckets=buckets)


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        path = urlsplit(self.path).path
        if path in STATIC:
            name, media = STATIC[path]
            body = (ASSETS / name).read_bytes()
        elif self.path in ("/v1/admin/activity", "/v1/admin/history?hours=24"):
            media = "application/json"
            body = json.dumps(activity() if path.endswith("activity") else history()).encode()
        else:
            self.send_error(404)
            return
        self.send_response(200)
        for name, value in {"Content-Type": media, "Content-Length": str(len(body)), "Cache-Control": "no-store",
                            "X-Content-Type-Options": "nosniff", "Content-Security-Policy": CSP}.items():
            self.send_header(name, value)
        self.end_headers()
        with suppress(ConnectionResetError, BrokenPipeError):
            self.wfile.write(body)


def luminance(pixel):
    check(len(pixel) == 4 and pixel[3] == 255, "expected opaque sRGB pixel: " + str(pixel))
    vals = [channel / 255 for channel in pixel[:3]]
    return sum(weight * (v / 12.92 if v <= .04045 else ((v + .055) / 1.055) ** 2.4)
               for weight, v in zip((.2126, .7152, .0722), vals))


def contrast(page, selector):
    fg, bg = page.js("((node) => { let current = node; while(current && "
                     "getComputedStyle(current).backgroundColor === 'rgba(0, 0, 0, 0)') current = current.parentElement; "
                     "const ctx=document.createElement('canvas').getContext('2d'); "
                     "const pixel=(s)=>{ctx.clearRect(0,0,1,1);ctx.fillStyle=s;ctx.fillRect(0,0,1,1);"
                     "return Array.from(ctx.getImageData(0,0,1,1).data)}; "
                     "return [pixel(getComputedStyle(node).color),pixel(getComputedStyle(current).backgroundColor)] "
                     "})(document.querySelector(" + json.dumps(selector) + "))")
    low, high = sorted((luminance(fg), luminance(bg)))
    ratio = (high + .05) / (low + .05)
    check(ratio >= 4.5, f"{selector}: {fg} / {bg} = {ratio:.2f}:1")
    return round(ratio, 2)


def style(page, selector, prop):
    return page.js("getComputedStyle(document.querySelector(" + json.dumps(selector) + "))[" + json.dumps(prop) + "]")


def verify(page, origin, out):
    def media(theme):
        page.call("Emulation.setEmulatedMedia", features=[dict(name="prefers-color-scheme", value=theme)])

    def open_(path, ready):
        page.call("Page.navigate", url=origin + path)
        page.expect("document.readyState === 'complete' && " + ready, "ready " + path)
        page.js("document.fonts.ready.then(()=>true)")

    def shot(stem):
        if out:
            page.screenshot(out / (stem + ".png"))

    page.call("Page.enable")
    page.call("Runtime.enable")
    page.call("Emulation.setTimezoneOverride", timezoneId="Asia/Shanghai")
    page.viewport(1360, 850)
    media("light")
    open_("/admin/", "document.querySelector('#username')")
    check(page.js("document.forms[0].getAttribute('action') === '/admin/login' && document.forms[0].method === 'post' && !document.querySelector('#loginError').getClientRects().length"), "native login without submission")
    check(style(page, "#loginTitle", "fontSize") == "24px" and style(page, ".card", "borderRadius") == "4px", "login surface scale")
    check(style(page, ".btn-primary", "backgroundImage") == "none", "solid primary button, no vendor gradient")
    ratios = {"login-primary-light": contrast(page, ".btn-primary"),
              "login-secondary-light": contrast(page, ".login-brand .text-secondary")}
    shot("admin-login-desktop")
    for event in ("keyDown", "keyUp"):
        page.call("Input.dispatchKeyEvent", type=event, key="Tab", code="Tab", windowsVirtualKeyCode=9)
    page.expect("document.activeElement?.id === 'username' && document.activeElement.matches(':focus-visible')", "keyboard enters login field")
    check(style(page, "#username", "outlineWidth") == "2px" and style(page, "#username", "outlineStyle") == "solid", "visible keyboard ring")
    media("dark")
    page.expect("document.documentElement.dataset.bsTheme === 'dark'", "live system theme change")
    ratios["login-primary-dark"] = contrast(page, ".btn-primary")
    ratios["login-secondary-dark"] = contrast(page, ".login-brand .text-secondary")
    media("light")
    open_("/admin/?error=invalid", "document.querySelector('#loginError')?.getClientRects().length > 0")
    open_("/admin/dashboard", "document.querySelector('#deviceCount')?.textContent === '3' && !document.querySelector('#historyData').hidden")
    page.view("overview")
    check(page.js("[...document.querySelectorAll('[hidden]')].every(el=>!el.getClientRects().length)"), "private/inactive views hidden")
    for selector, expected in {".navbar": "rgb(242, 247, 250)", "#sidebar": "rgb(237, 242, 245)",
                               ".workspace": "rgb(246, 249, 251)", ".card": "rgb(255, 255, 255)",
                               ".nav-link.active": "rgb(234, 242, 255)"}.items():
        check(style(page, selector, "backgroundColor") == expected, selector + " native light surface")
    check(style(page, "#pageTitle", "fontSize") == "24px" and style(page, ".card", "boxShadow") == "none" and
          style(page, ".card", "borderTopWidth") == "1px", "native dashboard heading and flat border")
    for selector in (".nav-link.active", "#activityNotice", ".metric-action a", ".datagrid-title"):
        ratios[selector] = contrast(page, selector)
    shot("admin-overview-desktop")
    media("dark")
    page.expect("document.documentElement.dataset.bsTheme === 'dark' && "
                "getComputedStyle(document.querySelector('.nav-link.active')).backgroundColor === 'rgb(38, 63, 89)'",
                "dark dashboard after Tabler navigation transition")
    ratios["nav-active-dark"] = contrast(page, ".nav-link.active")
    shot("admin-overview-dark")
    media("light")
    page.viewport(390, 844)
    page.expect("!document.querySelector('#sidebar').getClientRects().length", "collapsed mobile navigation")
    page.click("#menuToggle")
    page.expect("document.querySelector('#menuToggle').getAttribute('aria-expanded') === 'true' && document.querySelector('#sidebar').getClientRects().length", "mobile menu opens")
    page.click("[data-section=devices]")
    page.view("devices")
    page.expect("document.querySelector('#devices .presence.online') && document.querySelector('#devices .presence.offline')", "online/offline status text plus icon")
    ratios["online-badge"] = contrast(page, ".presence.online")
    ratios["offline-badge"] = contrast(page, ".presence.offline")
    check(page.js("document.documentElement.scrollWidth <= innerWidth && document.querySelector('#deviceTable').parentElement.scrollWidth > document.querySelector('#deviceTable').parentElement.clientWidth"), "wide table scrolls locally on mobile")
    page.expect("performance.getEntriesByType('resource').some(r=>r.name.includes('/admin/vendor/controls/') && r.responseStatus===200)",
                "Tabler dropdown affordance loaded through the same CSP and relative vendor route")
    shot("admin-devices-mobile")
    check(page.errors == 0, "page raised an uncaught exception")
    print("PASS: GET-only admin fixture; keyboard focus, live themes, scoped table overflow, native surfaces; measured contrast:")
    print(json.dumps(ratios, ensure_ascii=False, sort_keys=True))


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--chrome", required=True, type=Path, help="installed Chromium executable")
    cli.add_argument("--out", type=Path, help="optional directory for PNG evidence")
    args = cli.parse_args()
    if args.out:
        args.out.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(prefix="opengv-admin-visual-") as profile, ExitStack() as stack:
        http = ThreadingHTTPServer(("127.0.0.1", 0), Fixture)
        stack.callback(http.server_close)
        thread = threading.Thread(target=http.serve_forever, daemon=True)
        thread.start()
        stack.callback(thread.join)
        stack.callback(http.shutdown)
        origin = "http://127.0.0.1:" + str(http.server_port)
        proc = subprocess.Popen([str(args.chrome), "--headless=new", "--no-first-run", "--no-default-browser-check",
                                 "--disable-background-networking", "--disable-sync", "--disable-component-update",
                                 "--disable-extensions", "--no-proxy-server",
                                 "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
                                 "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0",
                                 "--user-data-dir=" + profile, "about:blank"],
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        stack.callback(stop, proc)
        port_file = Path(profile) / "DevToolsActivePort"
        until(port_file.is_file, "ephemeral Chromium ready", timeout=20)
        debugger = "127.0.0.1:" + port_file.read_text(encoding="ascii").splitlines()[0]
        with build_opener(ProxyHandler({})).open("http://" + debugger + "/json/list", timeout=5) as resp:
            endpoint = next(tab["webSocketDebuggerUrl"] for tab in json.load(resp)
                            if tab["url"] == "about:blank" and tab["type"] == "page")
        check(endpoint.startswith("ws://" + debugger + "/devtools/page/"), "only use fresh isolated target")
        sock = websocket.create_connection(endpoint, suppress_origin=True, timeout=8, http_no_proxy=["127.0.0.1"])
        stack.callback(sock.close)
        page = Page(sock)
        def close_browser():
            with suppress(Exception):
                page.call("Browser.close")
            with suppress(subprocess.TimeoutExpired):
                proc.wait(timeout=4)
        stack.callback(close_browser)
        verify(page, origin, args.out)


if __name__ == "__main__":
    main()
