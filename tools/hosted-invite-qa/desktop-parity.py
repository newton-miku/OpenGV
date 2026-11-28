#!/usr/bin/env python3
"""Read-only desktop parity against an immutable hosted viewer ZIP and two pinned OpenGV desktop renders.
All browser journeys use a new headless profile and loopback synthetic H.264 fixture. No deployment.
--check-only verifies without publishing; --native-only measures the two real native PNGs offline.
"""
import argparse
import base64
import binascii
import hashlib
import io
import json
import math
import re
import runpy
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path
from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
OUT = ROOT / 'reports' / 'ui-desktop-parity'
NATIVE = (OUT / 'native-assistance.png', '3138423e63685feed4fd3017e199f586d3132316c8adae02c50e787ff48f0bd3')
HISTORICAL = (ROOT / 'reports' / 'simple-experience' / 'first-use-guide.png', 'fef414ca9845be82bec95d60c1e7464fa60464b3ee816b2ef51dc4540fbc5837')
SIGNAL = ROOT / 'dist' / 'hosted-invite' / 'ogv-invitesignal-windows-amd64.exe'
SIGNAL_SHA = '18b9f3cabbfd65b20556012e054fcec2e33b712a991a7de06db5a362315bc21a'
VIEWER_ZIP = ROOT / 'dist' / 'desktop-parity' / 'opengv-hosted-viewer.zip'
PICTURES = {
    'desktop': ('web-ready-920-dpr125', (1150, 850)), 'desktop1x': ('web-ready-1150-dpr1', (1150, 850)),
    'mobile': ('web-ready-mobile', (390, 844)), 'connected': ('web-live-readonly-tools', (1150, 850)),
    'connectedMobile': ('web-live-readonly-mobile', (390, 844)), 'publicEntry': ('web-public-no-invite', (1150, 850))}
LINE = (226, 229, 232)
NATIVE_SAMPLES = {'titlebar': (500, 25), 'rail': (190, 590), 'page': (328, 470), 'guideSurface': (1087, 152),
    'guideOutline': (960, 144), 'currentRailFill': (280, 295), 'currentRailMarker': (7, 300), 'guideBadge': (372, 175), 'guideNextButton': (1020, 254)}
NATIVE_COLORS = dict(zip(NATIVE_SAMPLES, ['#edf2f5', '#edf2f5', '#f6f9fb', '#ffffff', '#e2e5e8', '#e2e8ec', '#357ff5', '#eaf2ff', '#357ff5']))

def require(flag, why):
    if not flag:
        raise ValueError(why)

def digest(data):
    return hashlib.sha256(data).hexdigest()

def rgb_image(data, size):
    require(128 < len(data) < 2500000 and data[:8] == bytes.fromhex('89504e470d0a1a0a') and data[-8:] == bytes.fromhex('49454e44ae426082'), 'unexpected PNG container')
    with Image.open(io.BytesIO(data)) as im:
        require(im.format == 'PNG' and im.size == size, 'unexpected native/browser capture dimensions')
        im.load()
        return im.convert('RGB')

def rgbhex(im, xy):
    return '#' + bytes(im.getpixel(tuple(xy))).hex()

def px(value):
    return math.floor(value + 0.5)

def coord(rect, dpr, dx, dy):
    return (px((rect['x'] + dx) * dpr), px((rect['y'] + dy) * dpr))

def edge(im, axis, fixed, expected):
    # Local, predetermined 11-pixel transect near the native/layout edge; record the actual raw color.
    # Nearest shade allows fractional-DPR single-pixel coverage; it does not count as an exact swatch.
    xy = (lambda v: (v, fixed)) if axis == 'x' else (lambda v: (fixed, v))
    limit = im.size[0 if axis == 'x' else 1]
    vals = [(v, im.getpixel(xy(v))) for v in range(max(0, px(expected)-5), min(limit, px(expected)+6))]
    error = lambda c: max(abs(a-b) for a, b in zip(c, LINE))
    v, color = min(vals, key=lambda item: (error(item[1]), abs(item[0]-expected)))
    require(error(color) <= 14, f'no page/card border in prescribed {axis} transect at {fixed} near {expected}: {color}')
    return {'coordinatePx': v, 'samplePx': list(xy(v)), 'rgb': '#' + bytes(color).hex(), 'maxChannelDeltaFromLine': error(color)}

def title_ink(im, left, right, top, bottom):
    # Restrict to the Chinese page heading (not nav/guide). Include only dark, mostly neutral glyph pixels.
    pts = [(x, y) for y in range(top, bottom) for x in range(left, right) if max(im.getpixel((x, y))) <= 110]
    require(len(pts) > 30, 'could not measure heading ink')
    xs, ys = zip(*pts)
    return [min(xs), min(ys), max(xs), max(ys)]

def raster(im, nominal):
    row = px(nominal['guideTop']+8)
    col = px(nominal['guideRight']-138)
    marks = {k: edge(im, 'x' if k in ('pageLeft', 'pageRight', 'guideLeft', 'guideRight') else 'y',
                     row if k in ('pageLeft', 'pageRight', 'guideLeft', 'guideRight') else col, v) for k, v in nominal.items()}
    v = {k: rec['coordinatePx'] for k, rec in marks.items()}
    ink = title_ink(im, v['guideLeft']-1, v['guideLeft']+192, v['pageTop']+10, v['guideTop']-3)
    dims = {'titlebarHeight': v['pageTop'], 'railWidth': v['pageLeft'], 'pageBlankLeft': v['guideLeft']-v['pageLeft']-1,
        'pageBlankRight': v['pageRight']-v['guideRight']-1, 'guideTop': v['guideTop'], 'guideWidth': v['guideRight']-v['guideLeft']+1,
        'guideHeight': v['guideBottom']-v['guideTop']+1, 'gapGuideToSecond': v['secondTop']-v['guideBottom']-1,
        'secondTop': v['secondTop'], 'secondHeaderHeight': v['secondDivider']-v['secondTop'],
        'secondHeight': v['secondBottom']-v['secondTop']+1, 'gapSecondToThird': v['thirdTop']-v['secondBottom']-1,
        'thirdTop': v['thirdTop'], 'headingInkFromPageTop': ink[1]-v['pageTop'], 'gapInkToGuide': v['guideTop']-ink[3]-1}
    return {'borderTransects': marks, 'dimensionsPx': dims, 'headingInkInclusiveBoxPx': ink}

def native_record(spec, historical):
    path, expected = spec
    data = path.read_bytes()
    require(digest(data) == expected, 'pinned real native reference changed')
    im = rgb_image(data, (1150, 850))
    nominal = {'pageLeft': 300, 'pageRight': 1149, 'pageTop': 60, 'guideLeft': 351, 'guideRight': 1098, 'guideTop': 144,
        'guideBottom': 301, 'secondTop': 322, 'secondDivider': 407, 'secondBottom': 546 if historical else 668, 'thirdTop': 567 if historical else 689}
    geo = raster(im, nominal)
    require(all(geo['borderTransects'][k]['coordinatePx'] == v for k, v in nominal.items()), 'pinned native probe geometry changed')
    samples = {role: {'pointPx': p, 'rgb': rgbhex(im, p)} for role, p in NATIVE_SAMPLES.items()}
    require(all(s['rgb'] == NATIVE_COLORS[role] for role, s in samples.items()), 'pinned native flat swatch changed')
    return im, {'path': path.relative_to(ROOT).as_posix(), 'sha256': expected, 'bytes': len(data), 'dimensionsPx': [1150, 850],
                'surfaceDIP': [920, 680], 'scale': 1.25, 'flatSamples': samples, 'geometry': geo}

def web_raster(im, rec):
    d = rec['viewport']['dpr']
    e = rec['elements']
    p, g, i, h, t = [e[k] for k in ('page', 'guide', 'invite', 'divider', 'display')]
    lo = lambda r, a: r[a] * d
    end = lambda r, a: (r[a]+r['height' if a == 'y' else 'width']) * d - 1
    nominal = {'pageLeft': lo(p, 'x'), 'pageRight': end(p, 'x'), 'pageTop': lo(p, 'y'), 'guideLeft': lo(g, 'x'), 'guideRight': end(g, 'x'),
        'guideTop': lo(g, 'y'), 'guideBottom': end(g, 'y'), 'secondTop': lo(i, 'y'), 'secondDivider': end(h, 'y'), 'secondBottom': end(i, 'y'), 'thirdTop': lo(t, 'y')}
    geo = raster(im, nominal)
    c, b, n = e['current'], e['badge'], e['next']
    coords = {'titlebar': (500, 25), 'rail': (190, 590), 'page': (328, 470), 'guideSurface': coord(g, d, g['width']-9, 6.4),
        'guideOutline': geo['borderTransects']['guideTop']['samplePx'], 'currentRailFill': coord(c, d, c['width']-12, c['height']/2),
        'currentRailMarker': coord(c, d, 1.5, c['height']/2), 'guideBadge': coord(b, d, 3, b['height']/2), 'guideNextButton': coord(n, d, 6, 6)}
    return geo, {k: {'pointPx': xy, 'rgb': rgbhex(im, xy)} for k, xy in coords.items()}

def parity(im, rec, native, historic):
    geo, swatches = web_raster(im, rec)
    matched = {k: {'native': sample, 'web': swatches[k], 'exactRGB': swatches[k]['rgb'] == sample['rgb']} for k, sample in native['flatSamples'].items()}
    require(all(v['exactRGB'] for k, v in matched.items() if k != 'guideOutline'), 'one or more shared solid shell/guide/nav/button fills differs from current native render')
    wp, np, hp = geo['dimensionsPx'], native['geometry']['dimensionsPx'], historic['geometry']['dimensionsPx']
    delta = {k: wp[k]-np[k] for k in wp}
    # Structural edges only. Role-specific sections or differences in Chinese glyph runs are reported, not judged equal.
    tolerances = {'titlebarHeight': 1, 'railWidth': 1, 'pageBlankLeft': 2, 'pageBlankRight': 2, 'guideTop': 4, 'guideWidth': 3,
                  'guideHeight': 4, 'gapGuideToSecond': 3, 'secondTop': 5, 'secondHeaderHeight': 4, 'gapSecondToThird': 3}
    for k, limit in tolerances.items():
        require(abs(delta[k]) <= limit, f'structural edge {k} delta {delta[k]}px exceeds {limit}px tolerance against real native render')
    return {'nativeCurrent': native['path'], 'nativeHistorical': historic['path'], 'comparedWebView': 'desktop',
        'unit': 'physical pixels in two uncropped 1150x850 surfaces, not CSS px; coordinates are zero-based',
        'nativeRole': '被协助者/协助者：本设备信息、允许与分享、创建网页邀请，以及伙伴设备/ID 入口。',
        'webRole': '受邀协助者：邀请信息、加入与确认状态、远端画面（默认只读）；没有本机设备 ID、密码、主机开关。',
        'differences': '顶栏平台标识与可用图标、导航项、引导文案和第二张卡的操作行因角色不同。不能将创建邀请等同于加入邀请，卡高与文字包围盒分别记录。',
        'method': 'Real PNG point samples, short orthogonal edge transects, dark heading ink bounds and actual browser element bounds. No image resize, warping, full-image score or perceptual similarity estimate.',
        'flatSwatches': matched, 'exactPointCount': sum(v['exactRGB'] for v in matched.values()), 'pointCount': len(matched),
        'webGeometry': geo, 'physicalDimensionComparison': {k: {'nativeCurrent': np[k], 'web': wp[k], 'webMinusNative': delta[k], 'historicalNative': hp[k],
              'absoluteTolerancePx': tolerances.get(k)} for k in wp}}

def decoded_pixels(im, view, decoded):
    rect, d = view['elements']['video'], view['viewport']['dpr']
    iw, ih = decoded['width'], decoded['height']
    scale = min(rect['width']/iw, rect['height']/ih)
    w, h = iw*scale, ih*scale
    out = []
    for (fx, fy), src in zip([(0.25,0.25), (0.75,0.25), (0.25,0.75), (0.75,0.75)], decoded['rgb']):
        xy = coord(rect, d, (rect['width']-w)/2+fx*w, (rect['height']-h)/2+fy*h)
        require(0 <= xy[0] < im.width and 0 <= xy[1] < im.height, 'a live quadrant was outside the recorded viewport')
        actual = im.getpixel(xy)
        diff = max(abs(a-b) for a, b in zip(actual, src))
        require(diff <= 35, f'live screenshot is not compositing the decoded quadrant at {xy} (max channel difference {diff})')
        out.append({'pointPx': xy, 'rgb': list(actual), 'decoderRGB': src, 'maxChannelDifference': diff})
    require(len(out) == 4, 'four synthetic painted quadrants required')
    return out

def montage(a, b, prefix):
    require(a.size == b.size == (1150, 850), 'side-by-side must be original 1150x850 views')
    # Only draw labels/margins outside the bitmaps. Each original pixel maps to one output pixel.
    try:
        headline, detail, legend = (ImageFont.truetype('msyh.ttc', n) for n in (30, 19, 20))
        labels = [('桌面端  |  OpenGV 原生', '当前桌面源码 · 协助首页 · 920 × 680 DIP，系统缩放 125%'),
                  ('网页端  |  加入协助前', '冻结的静态邀请页面 · 920 × 680 CSS px，DPR 1.25 · SHA-256 ' + prefix)]
        foot = '两侧均为原始 1150 × 850 像素，全幅等比例。左侧可创建网页邀请，右侧需加入并等待对方同意；内容按角色区分。'
    except OSError:
        headline, detail, legend = (ImageFont.load_default(size=n) for n in (30, 19, 20))
        labels = [('Desktop | Native OpenGV', 'Current assistance page / 920 x 680 DIP at 125%'),
                  ('Web | Before joining', 'Frozen invite viewer / 920 x 680 CSS px / DPR 1.25 / SHA-256 ' + prefix)]
        foot = 'Original 1150 x 850 pixels on both sides, no crop or resampling. Native creates invites; Web joins with local consent.'
    canvas = Image.new('RGB', (2360, 1004), '#142333'); draw = ImageDraw.Draw(canvas)
    for x, src, (title, caption) in zip([20, 1190], [a, b], labels):
        draw.text((x, 13), title, font=headline, fill='white'); draw.text((x, 56), caption, font=detail, fill='#c3d5e5')
        canvas.paste(src, (x, 91)); require(canvas.crop((x, 91, x+1150, 941)).tobytes() == src.tobytes(), 'comparison resampled or altered input')
    draw.text((20, 958), foot, font=legend, fill='#c3d5e5')
    out = io.BytesIO(); canvas.save(out, format='PNG', optimize=False)
    return out.getvalue(), {'dimensionsPx': list(canvas.size), 'placementBoxesHalfOpenPx': [[20, 91, 1170, 941], [1190, 91, 2340, 941]], 'bothBitmapsIdenticalToSources': True}

def run_viewer(args, assets):
    cli = ['node', str(HERE / 'desktop-parity.mjs'), '--signal', str(args.signal.resolve()), '--expect-sha256', args.expect_sha256.lower(), '--assets', assets]
    task = subprocess.run(cli, cwd=ROOT, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=240, check=False)
    if task.returncode:
        for line in task.stderr.splitlines()[:2]:
            if line.startswith(b'FAIL ') and len(line) < 500:
                print(line.decode('utf-8', 'replace'), file=sys.stderr)
        raise ValueError('private browser capture failed')
    require(0 < len(task.stdout) < 15*1024*1024, 'browser capture result exceeded budget')
    return json.loads(task.stdout)

def write_exclusive(blobs):
    require(OUT.resolve() == OUT and OUT.is_dir(), 'evidence path must already be a regular directory')
    require(all((OUT / n).parent == OUT and not (OUT / n).exists() for n in blobs), 'evidence already exists; pass --check-only to verify in memory')
    owned = []
    try:
        for name, data in blobs.items():
            dst = OUT / name
            with dst.open('xb') as f:
                owned.append(dst); f.write(data)
    except OSError:
        for dst in reversed(owned):
            dst.unlink(missing_ok=True)
        raise

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--viewer-zip', type=Path, default=VIEWER_ZIP)
    p.add_argument('--expect-viewer-sha256')
    p.add_argument('--signal', type=Path, default=SIGNAL)
    p.add_argument('--expect-sha256', default=SIGNAL_SHA)
    p.add_argument('--check-only', action='store_true')
    p.add_argument('--native-only', action='store_true')
    args = p.parse_args()
    native_img, native = native_record(NATIVE, False)
    _, historical = native_record(HISTORICAL, True)
    if args.native_only:
        print(json.dumps({'nativeOnly': True, 'references': [{k: s[k] for k in ('path','sha256')} | {'geometryPx': s['geometry']['dimensionsPx']} for s in [native, historical]]})); return
    require(re.fullmatch(r'[A-Fa-f0-9]{64}', args.expect_viewer_sha256 or '') and re.fullmatch(r'[A-Fa-f0-9]{64}', args.expect_sha256), 'two valid artifact pin values required')
    read_archive = runpy.run_path(str(HERE / 'read-archive.py'))['read_archive']
    sha, members = read_archive(args.viewer_zip, args.expect_viewer_sha256)
    member_hashes = {n: digest(b) for n, b in members.items()}
    prefix = sha[:12]
    names = {k: base+'-'+prefix+'.png' for k, (base, _) in PICTURES.items()}
    comparison_name, receipt_name = 'native-vs-web-'+prefix+'.png', 'desktop-parity-'+prefix+'.json'
    if not args.check_only:
        require(all(not (OUT / n).exists() for n in [*names.values(), comparison_name, receipt_name]), 'pinned evidence already published; use --check-only')
    with tempfile.TemporaryDirectory(prefix='ogv-desktop-parity-') as temp:
        for name, data in members.items():
            (Path(temp) / name).write_bytes(data)
        result = run_viewer(args, temp)
    require(result['passed'] is True and result['suite'] == 'desktop-parity-readonly' and result['assetSHA256'] == member_hashes and len(member_hashes) == result['assetsRequested'] and result['signalSHA256'] == args.expect_sha256.lower(), 'capture did not verify frozen release')
    require(result['receiverGestures'] == ['create', 'allow'] and result['viewerJoined'] == result['approvedPackets'] == 1 and result['nativeInputs'] == 0, 'consent/read-only counters differ')
    encoded, views = result.pop('png'), result.pop('views')
    require(set(encoded) == set(views) == set(PICTURES), 'unexpected screenshot/layout case set')
    rgb, blobs, captures = {}, {}, {}
    for key, (_, size) in PICTURES.items():
        require(isinstance(encoded[key], str) and len(encoded[key]) < 2800000, 'oversized screenshot')
        raw = base64.b64decode(encoded[key], validate=True); im = rgb_image(raw, size)
        rgb[key] = im; blobs[names[key]] = raw
        view = views[key]; require((px(view['viewport']['width']*view['viewport']['dpr']), px(view['viewport']['height']*view['viewport']['dpr'])) == size, 'DPR geometry not equal to real PNG size')
        boxes = {k: {'xywhCSS': [v['x'],v['y'],v['width'],v['height']], 'visible': v['visible'], 'inViewport': v['inViewport'], 'insideViewport': v['insideViewport'], **({'disabled': v['disabled']} if 'disabled' in v else {})} for k,v in view['elements'].items() if v is not None}
        outline = {k: {'topBorderCss': view['elements'][k]['borderPx'], 'topLeftRadiusCss': view['elements'][k]['topLeftRadius'], 'paddingCSS_TRBL': view['elements'][k]['padding']} for k in ('page','inner','guide','invite','display')}
        captures[key] = {'name': names[key], 'sha256': digest(raw), 'bytes': len(raw), 'dimensionsPx': size, 'viewport': view['viewport'], 'geometry': boxes, 'boxStyle': outline,
             'state': 'closed to joining (no invite)' if key == 'publicEntry' else 'connected, synthetic media, not armed' if key.startswith('connected') else 'valid invite, before user joins'}
    compare = parity(rgb['desktop'], views['desktop'], native, historical)
    require(views['desktop1x']['elements']['rail']['width'] == views['desktop']['elements']['rail']['width'] and views['desktop1x']['elements']['brand']['height'] == views['desktop']['elements']['brand']['height'], 'rail or titlebar enlarged with browser width')
    for k in ('connected','connectedMobile'):
        captures[k]['compositedQuadrants'] = decoded_pixels(rgb[k], views[k], result['states']['connected']['decodedPattern'])
    side, meta = montage(native_img, rgb['desktop'], prefix); blobs[comparison_name] = side
    report = {'schema': 1, 'passed': True, 'suite': 'independent-desktop-parity', 'viewerArchive': {'name':args.viewer_zip.name, 'sha256':sha, 'frozenMemberSHA256':member_hashes,
        'memberCount': len(member_hashes), 'allRequested': True, 'configHashedBeforeInMemoryLoopbackOverride': True},
        'primaryReference':native, 'historicalAnchorOnly':historical, 'comparison':compare, 'sideBySide': {'name':comparison_name, 'sha256':digest(side), 'bytes':len(side), **meta},
        'screenshots':captures, 'session': {k:v for k,v in result.items() if k not in ('assetSHA256','suite','passed')},
        'scope': 'Private headless Chromium; allowlisted local broker, receiver fixture and real WebRTC worker. Real trusted synthetic create / join / allow / close gestures; no DOM patching, stream injection, permission bypass, user desktop, arm action or WAN.',
        'limits': ['Native is an offscreen render of the OpenGV desktop client, not capture of a person’s running desktop.', 'Mobile is Chromium touch/viewport emulation, not a physical phone.', 'No public host/CDN, NAT/TURN or real cross-network coverage. No full-image similarity percentage.']}
    blobs[receipt_name] = (json.dumps(report, indent=2, ensure_ascii=False) + chr(10)).encode('utf-8')
    if not args.check_only:
        write_exclusive(blobs)
    print(json.dumps({'passed': True, 'written': not args.check_only, 'sha256': sha, 'pair': comparison_name, 'receipt': receipt_name, 'views': sorted(captures), 'exactSwatches': compare['exactPointCount'], 'totalSwatches': compare['pointCount'], 'nativeInputs': result['nativeInputs']}))

if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, binascii.Error, KeyError, subprocess.TimeoutExpired, zipfile.BadZipFile) as err:
        # No raw signaling, URL, account, browser log, session credential or failed screenshot is published.
        print('FAIL desktop parity: ' + (str(err) if isinstance(err, ValueError) else type(err).__name__), file=sys.stderr); sys.exit(1)
