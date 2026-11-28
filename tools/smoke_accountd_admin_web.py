#!/usr/bin/env python3
"""Read-only HTTPS acceptance for OpenGV admin; credentials and cookies stay in memory."""
import argparse
import hashlib
import json
import math
import ssl
import sys
from datetime import datetime, timedelta, timezone
from http.cookiejar import CookieJar
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import HTTPCookieProcessor, HTTPRedirectHandler, HTTPSHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None  # Never forward a credential or cookie through a redirect.


def require(condition, message):
    if not condition:
        raise ValueError(message)


def validate_system_snapshot(s):
    """Check the public snapshot contract, including genuine zeroes and missing sensors."""
    number = lambda v: type(v) in (int, float) and math.isfinite(v)
    require(datetime.fromisoformat(s['sampledAt'].replace('Z', '+00:00')).utcoffset() is not None,
            'missing sample timezone')
    require(isinstance(s['platform'], str) and bool(s['platform'])
            and all(type(s[k]) is int and s[k] >= 0 for k in ('cpus', 'uptimeSeconds', 'goroutines', 'heapBytes'))
            and s['cpus'] > 0 and s['goroutines'] > 0, 'invalid process measurements')
    host = s['host']
    cpu, load = host['cpuPercent'], host['load']
    require(cpu is None or number(cpu) and 0 <= cpu <= 100, 'invalid CPU usage')
    require(load is None or isinstance(load, list) and len(load) == 3 and all(number(n) and n >= 0 for n in load),
            'invalid load averages')
    for key in ('memory', 'dataDisk'):
        cap = host[key]
        if cap is not None:
            require(all(type(cap[k]) is int and cap[k] >= 0 for k in ('totalBytes', 'usedBytes', 'availableBytes'))
                    and cap['totalBytes'] > 0 and cap['usedBytes'] + cap['availableBytes'] <= cap['totalBytes'],
                    'invalid ' + key + ' capacity')


ADMIN_READS = ('system', 'health', 'audit')
AUDIT_ACTIONS = {'admin.web.login', 'admin.web.logout', 'admin.api.login', 'admin.api.logout',
                 'account.create', 'config.update', 'admin.password', 'risk.create', 'risk.delete',
                 'announcement.create', 'announcement.update', 'announcement.delete'}


def timestamp(value):
    instant = datetime.fromisoformat(value.replace('Z', '+00:00'))
    require(instant.utcoffset() is not None, 'timestamp missing timezone')
    return instant


def validate_health(h):
    def counts(row):
        n, c, e, avg = (row[k] for k in ('requests', 'clientErrors', 'serverErrors', 'avgLatencyMs'))
        require(all(type(v) is int and v >= 0 for v in (n, c, e)) and c + e <= n, 'invalid HTTP counters')
        require((n == 0 and avg is None) or (n > 0 and type(avg) in (float, int) and math.isfinite(avg) and avg >= 0),
                'invalid measured request latency')
    start, end = timestamp(h['startedAt']), timestamp(h['sampledAt'])
    require(start <= end, 'invalid HTTP observation window')
    counts(h)
    buckets = h['buckets']
    require(isinstance(buckets, list) and 1 <= len(buckets) <= 60, 'invalid HTTP minute history')
    instants = []
    for row in buckets:
        counts(row)
        t = timestamp(row['at']); instants.append(t)
        require(t.second == 0 and t.microsecond == 0 and t <= end, 'invalid HTTP minute timestamp')
    require(instants == sorted(set(instants)) and sum(v['requests'] for v in buckets) <= h['requests'],
            'duplicate, unordered, or overcounted minute buckets')
    require(all(isinstance(h['build'].get(k), str) and h['build'][k] for k in ('version', 'goVersion')),
            'missing service build information')


def validate_history(history, hours):
    def number(v):
        return type(v) in (int, float) and math.isfinite(v) and v >= 0

    sampled = timestamp(history['sampledAt'])
    require(history['intervalSeconds'] == 60 and history['bucketSeconds'] == 3600
            and history['retentionHours'] == 720 and type(history['collectionError']) is bool,
            'invalid history timing or collection status')
    if history['lastSampleAt'] is not None:
        timestamp(history['lastSampleAt'])
    if 'collecting' in history:
        require(type(history['collecting']) is bool, 'invalid history collector flag')
    if 'unreadableHours' in history:
        require(type(history['unreadableHours']) is int and history['unreadableHours'] >= 0,
                'invalid unreadable history hour count')
    buckets = history['buckets']
    require(isinstance(buckets, list) and len(buckets) == hours, 'wrong number of hourly history buckets')
    last_hour = sampled.astimezone(timezone.utc).replace(minute=0, second=0, microsecond=0)
    for i, row in enumerate(buckets):
        at = timestamp(row['at'])
        require(at.utcoffset() == timedelta(0) and at == last_hour - timedelta(hours=hours - 1 - i),
                'history buckets must be consecutive UTC hours, ending at the current hour')
        samples = row['samples']
        require(type(samples) is int and 0 <= samples <= 60, 'invalid history sample count')
        for metric in ('onlineDevices', 'onlineAccountDevices', 'onlineGuestDevices', 'activeRemoteSessions',
                       'signalingSessions', 'cpuPercent', 'memoryPercent', 'dataDiskPercent', 'heapBytes', 'goroutines', 'load1'):
            stat = row[metric]
            if stat is not None:
                require(samples > 0 and isinstance(stat, dict) and all(number(stat[k]) for k in ('avg', 'max', 'last'))
                        and stat['avg'] <= stat['max'] and stat['last'] <= stat['max']
                        and (not metric.endswith('Percent') or stat['max'] <= 100), 'invalid history gauge: ' + metric)
        http = row['http']
        if http is not None:
            require(isinstance(http, dict) and type(http['minutes']) is int and 1 <= http['minutes'] <= samples,
                    'invalid historical HTTP coverage')
            n, c, e, avg = (http[k] for k in ('requests', 'clientErrors', 'serverErrors', 'avgLatencyMs'))
            require(all(type(v) is int and v >= 0 for v in (n, c, e)) and c + e <= n,
                    'invalid historical HTTP counters')
            require((avg is None if n == 0 else number(avg)), 'invalid historical HTTP latency')


def validate_audit(a):
    timestamp(a['startedAt']); timestamp(a['sampledAt'])
    require(a['capacity'] == 128 and isinstance(a['events'], list) and len(a['events']) <= a['capacity'],
            'invalid audit retention')
    for event in a['events']:
        require(set(event) == {'at','action','result','status'} and event['action'] in AUDIT_ACTIONS
                and event['result'] in ('success','denied','failed') and type(event['status']) is int
                and 100 <= event['status'] <= 599, 'unexpected audit event fields')
        timestamp(event['at'])


def validate_business(a):
    sample = timestamp(a['sampledAt'])
    for d in a['devices']:
        if 'lastLoginAt' in d:
            require(bool(d['account']) and timestamp(d['lastLoginAt']) <= sample, 'invalid known account login')
    daily = a['controllerAdmissions']
    require(daily['timezone'] == 'UTC+08:00', 'incorrect admission day boundary')
    timestamp(daily['startedAt'])
    for k in ('today', 'yesterday'):
        day = daily[k]
        datetime.strptime(day['date'], '%Y-%m-%d')
        require((day['count'] is None or type(day['count']) is int and day['count'] >= 0)
                and all(type(day[f]) is bool for f in ('partial','capped')), 'invalid admission day coverage')


def run(args):
    history = not getattr(args, 'without_history', False)
    moderation = getattr(args, 'expect_moderation', False)
    origin = args.origin.rstrip('/')
    url = urlsplit(origin)
    require(url.scheme == 'https' and url.hostname and not url.username and not url.password
            and not url.path and not url.query and not url.fragment, 'expected a plain HTTPS origin')
    jar = CookieJar()
    client = build_opener(ProxyHandler({}), NoRedirect(), HTTPCookieProcessor(jar),
                          HTTPSHandler(context=ssl.create_default_context(cafile=args.ca_file)))

    def fetch(path, status, form=None):
        headers = {'Accept-Encoding': 'identity', 'Cache-Control': 'no-cache'}
        data = None
        if form is not None:
            data = urlencode(form).encode('ascii')
            headers.update({'Content-Type': 'application/x-www-form-urlencoded', 'Origin': origin,
                            'Sec-Fetch-Site': 'same-origin'})
        req = Request(origin + path, data=data, headers=headers)
        try:
            resp = client.open(req, timeout=8)
        except HTTPError as e:
            resp = e
        with resp:
            require(resp.status == status, f'{req.method if hasattr(req, "method") else req.get_method()} {path}: HTTP {resp.status}; expected {status}')
            body = resp.read((2 << 20) + 1)
            require(len(body) <= 2 << 20, 'unexpected response size')
            return resp.headers, body

    _, raw = fetch('/v1/client-config', 200)
    digest = hashlib.sha256(raw).hexdigest()
    if args.config_sha256:
        require(digest == args.config_sha256, 'public configuration changed')
    public = json.loads(raw)
    headers, page = fetch('/admin/', 200)
    require(headers.get_content_type() == 'text/html' and b'action="/admin/login"' in page,
            'public entry is not the expected login form')
    headers, _ = fetch('/admin/dashboard', 303)
    require(headers.get('Location') == '/admin/', 'anonymous dashboard did not lead to login')
    fetch('/v1/admin/activity', 401)
    fetch('/v1/admin/accounts', 401)
    for endpoint in ADMIN_READS:
        fetch('/v1/admin/' + endpoint, 401)
    fetch('/v1/admin/history', 401 if history else 404)
    password = Path(args.password_file).read_bytes().removesuffix(b'\n').removesuffix(b'\r').decode('utf-8')
    require(bool(password) and '\r' not in password and '\n' not in password, 'invalid credential file')
    logged_in = False
    try:
        headers, body = fetch('/admin/login', 303, {'username': args.username, 'password': password})
        logged_in = True
        del password
        cookies = list(jar)
        require(headers.get('Location') == '/admin/dashboard' and len(cookies) == 1, 'login did not establish one dashboard session')
        c = cookies[0]
        require(c.name == '__Host-opengv-admin' and not c.domain_specified and c.path == '/' and c.secure
                and c.has_nonstandard_attr('HttpOnly') and c.get_nonstandard_attr('SameSite', '').lower() == 'strict'
                and c.expires and len(c.value) == 64 and c.value.encode() not in body, 'cookie contract mismatch')
        headers, _ = fetch('/admin/', 303)
        require(headers.get('Location') == '/admin/dashboard', 'authenticated entry looped back to login')
        for _ in range(2):
            _, page = fetch('/admin/dashboard', 200)
            require(b'action="/admin/logout"' in page and b'action="/admin/login"' not in page,
                    'dashboard refresh did not retain the session')
        sections = ('overview', 'devices', 'accounts', 'sessions', 'system', 'health', 'audit', 'security', 'settings')
        if moderation:
            sections += ('risk-rules', 'announcements')
        for section in sections:
            require(f'data-section="{section}"'.encode() in page and f'id="view-{section}"'.encode() in page,
                    f'missing navigation or workspace for {section}')
        require(b'id="createAccount"' in page and b'id="config"' in page, 'missing management forms')
        if history:
            require(all(f'id="{control}"'.encode() in page for control in
                        ('historyHours', 'historyMetric', 'historyRows', 'activeRemoteCount')),
                    'missing history or realtime reporting controls')
        for path, dest in [('/admin/admin.css', 'text/css'), ('/admin/admin.js', 'text/javascript')]:
            headers, body = fetch(path, 200)
            require(headers.get_content_type() == dest and bool(body), 'unexpected asset type or empty asset')
        if moderation:
            headers, css = fetch('/admin/vendor/tabler-1.7.5.min.css', 200)
            require(headers.get_content_type() == 'text/css' and len(css) > 500_000, 'Tabler stylesheet missing')
            for endpoint, key in (('risk-rules', 'rules'), ('announcements', 'announcements')):
                hdr, payload = fetch('/v1/admin/' + endpoint, 200)
                require(hdr.get('Cache-Control') == 'no-store' and isinstance(json.loads(payload)[key], list), 'invalid authorized moderation list')
            print('TABLER=200 RISK_WEB_SESSION=200 ANNOUNCEMENT_WEB_SESSION=200')
        _, raw_config = fetch('/v1/admin/config', 200)
        cfg = json.loads(raw_config)
        require(cfg['revision'] == public['revision'] and cfg['ice'] == public['ice'], 'admin and published config disagree')
        _, raw_activity = fetch('/v1/admin/activity', 200)
        activity = json.loads(raw_activity)
        require(isinstance(activity['devices'], list) and isinstance(activity['sessions'], list)
                and type(activity['onlineDevices']) is int and 0 <= activity['onlineDevices'] <= len(activity['devices']),
                'invalid device/signaling snapshot')
        validate_business(activity)
        if history:
            active = activity['activeRemoteSessions']
            require(type(active) is int and active >= 0 and all(type(row['active']) is bool for row in activity['sessions'])
                    and active == sum(row['active'] for row in activity['sessions']), 'invalid active remote session count')
            for hours in (24, 168, 720):
                hdr, payload = fetch(f'/v1/admin/history?hours={hours}', 200)
                require(hdr.get_content_type() == 'application/json' and hdr.get('Cache-Control') == 'no-store',
                        'history response cache or content type mismatch')
                validate_history(json.loads(payload), hours)
            fetch('/v1/admin/history?hours=721', 400)
        else:
            fetch('/v1/admin/history', 404)
        for endpoint, validator in [('health', validate_health), ('audit', validate_audit)]:
            hdr, payload = fetch('/v1/admin/' + endpoint, 200)
            require(hdr.get_content_type() == 'application/json' and hdr.get('Cache-Control') == 'no-store', 'uncached admin JSON required')
            validator(json.loads(payload))
        sys_headers, raw_system = fetch('/v1/admin/system', 200)
        require(sys_headers.get_content_type() == 'application/json' and sys_headers.get('Cache-Control') == 'no-store',
                'system response cache or content type mismatch')
        validate_system_snapshot(json.loads(raw_system))
        _, raw_directory = fetch('/v1/admin/accounts', 200)
        accounts = json.loads(raw_directory)['accounts']
        require(isinstance(accounts, list) and all(isinstance(row, dict)
                and set(row) == {'username', 'enrolledDevices', 'signedInDevices'}
                and isinstance(row['username'], str) and type(row['enrolledDevices']) is int
                and type(row['signedInDevices']) is int and 0 <= row['signedInDevices'] <= row['enrolledDevices']
                for row in accounts), 'invalid account directory')
        names = [row['username'] for row in accounts]
        require(names == sorted(set(names)), 'directory not sorted and unique')
        print(f'LOGIN=303 COOKIE_FLAGS=PASS DASHBOARD=200 REFRESH=200 CSS=200 JS=200 CONFIG=200 ACTIVITY=200 NAV_SECTIONS={len(sections)} SYSTEM=200 HEALTH=200 AUDIT=200 ACCOUNTS=200 DIRECTORY_COUNT={len(accounts)}')
        print(f"CONFIG_REVISION={cfg['revision']} CONFIG_SHA256={digest} DEVICES={len(activity['devices'])} ONLINE={activity['onlineDevices']} SIGNALING={len(activity['sessions'])}")
    finally:
        if logged_in:
            headers, _ = fetch('/admin/logout', 303, {})
            require(headers.get('Location') == '/admin/' and not list(jar), 'logout failed to clear the cookie')
    headers, _ = fetch('/admin/dashboard', 303)
    require(headers.get('Location') == '/admin/', 'dashboard remained accessible after logout')
    fetch('/v1/admin/activity', 401)
    fetch('/v1/admin/accounts', 401)
    for endpoint in ADMIN_READS:
        fetch('/v1/admin/' + endpoint, 401)
    fetch('/v1/admin/history', 401 if history else 404)
    if moderation:
        fetch('/v1/admin/risk-rules', 401)
        fetch('/v1/admin/announcements', 401)
    if history:
        print('HISTORY=200 HISTORY_RANGES=24,168,720 HISTORY_OVER_LIMIT=400 POST_LOGOUT_HISTORY=401')
    else:
        print('HISTORY=404 POST_LOGOUT_HISTORY=404')
    print('LOGOUT=303 POST_LOGOUT_DASHBOARD=303 POST_LOGOUT_ACTIVITY=401 POST_LOGOUT_ACCOUNTS=401 POST_LOGOUT_SYSTEM=401 POST_LOGOUT_HEALTH=401 POST_LOGOUT_AUDIT=401 ADMIN_WEB_SMOKE=PASS')


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--origin', required=True)
    p.add_argument('--username', required=True)
    p.add_argument('--password-file', required=True)
    p.add_argument('--config-sha256')
    p.add_argument('--without-history', action='store_true', help='expect the known pre-history release')
    p.add_argument('--expect-moderation', action='store_true', help='verify Tabler and moderation endpoints')
    p.add_argument('--ca-file', help='trusted CA file for a local or private HTTPS deployment')
    try:
        run(p.parse_args())
    except (OSError, ValueError, TypeError, KeyError) as exc:
        sys.exit(f'ADMIN_WEB_SMOKE=FAIL ({type(exc).__name__}): {exc}')
