#!/usr/bin/env python3
"""Verify a frozen viewer ZIP with the complete local suite and two clean visual sessions.
Use --check-only to rerun without creating or replacing any report; default evidence names are exclusive.
No password, URL, SDP, candidate, address, account, or raw page text enters output. Local QA only.
"""
import argparse
import base64
import binascii
import hashlib
import json
import os
from pathlib import Path
import runpy
import struct
import subprocess
import sys
import tempfile
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
OUT = ROOT / 'reports' / 'ui-bluewhite'
VIEWS = {'desktop': (1280, 900), 'mobile': (390, 844)}
NAMES = {k: 'hosted-invite-' + k + '.png' for k in VIEWS}
RECEIPT = 'hosted-invite-visual.json'
sha256 = lambda value: hashlib.sha256(value).hexdigest()

def require(ok, label):
    if not ok:
        raise ValueError(label)

def run_suite(name, args, maxbytes):
    # Each driver owns and closes its loopback broker, synthetic receiver, browser profile and RTC peer.
    # Never use old suite --panel-preview. No public deployment, debug log, negotiation or browser profile.
    env = dict(os.environ, OGV_QA_ARCHIVE_PANEL='0')
    r = subprocess.run(['node', str(HERE / name), *args], cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=250, check=False)
    if r.returncode:
        # Both shipped QA drivers print fixed CheckFailure labels first. Never forward their other diagnostics.
        first = r.stderr.splitlines()[:1]
        if first and first[0].startswith(b'FAIL ') and len(first[0]) < 1200:
            print(first[0].decode('utf8', errors='replace'), file=sys.stderr)
        raise ValueError('local QA driver did not pass')
    require(0 < len(r.stdout) <= maxbytes, 'bounded QA result expected')
    result = json.loads(r.stdout)
    require(result.get('passed') is True, 'QA driver did not affirm success')
    return result

def validated_png(data, size):
    require(isinstance(data, str) and len(data) < 2800000, 'unexpected viewport encoding')
    b = base64.b64decode(data, validate=True)
    require(len(b) > 128 and b[:8] == bytes.fromhex('89504e470d0a1a0a') and b[12:16] == b'IHDR'
            and b[-8:] == bytes.fromhex('49454e44ae426082') and struct.unpack('>II', b[16:24]) == size,
            'PNG must be the actual corresponding Chromium viewport, not a resized desktop')
    return b

def complete_summary(full):
    cases = {c['scenario']: c for c in full['cases']}
    require(set(cases) == {'receiver-revokes', 'receiver-denies'} and len(full['cases']) == 2, 'both full E2E branches required')
    good, denied = cases['receiver-revokes'], cases['receiver-denies']
    return {'suite': full['suite'], 'startedUTC': full['startedUTC'], 'endedUTC': full['endedUTC'],
            'chromiumMajor': full['chromiumMajor'], 'assetsRequested': full['assetsRequested'],
            'receiverRevokes': {'nativeAuth': good['nativeAuth'], 'codec': good['media']['codec'], 'decoded': good['media']['decoded'],
                'direction': good['media']['direction'], 'iceServers': good['media']['iceServers'], 'nativeInputsBeforeArm': good['inputsBeforeArm'],
                'realSyntheticInputPairsVerified': bool(good['input']['keyA']) and bool(good['blur']['heldKeyB']),
                'desktopAndMobileSessionToolsExercised': bool(good['sessionTools']), 'afterReleaseInputs': good['blur']['afterDisable'],
                'terminalReason': good['revoke']['reason'], 'lateTraffic': good['terminal']['late'], 'replayReason': good['reused']['visible'],
                'replayAddedNativeSessions': good['reused']['nativeConnectionsAdded']},
            'receiverDenies': {'nativeAuth': denied['nativeAuth'], 'visibleReason': denied['denied']['visible'],
                'nativeFrames': denied['denied']['nativeFrames'], 'nativeInputs': denied['denied']['nativeInputs'], 'lateTraffic': denied['terminal']['late']}}

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--viewer-zip', required=True, type=Path)
    p.add_argument('--expect-viewer-sha256', required=True)
    p.add_argument('--signal', required=True, type=Path)
    p.add_argument('--expect-sha256', required=True)
    p.add_argument('--check-only', action='store_true', help='verify everything without writing PNG/JSON')
    args = p.parse_args()
    require(OUT.resolve() == OUT and all(not (OUT / n).exists() for n in [*NAMES.values(), RECEIPT]) or args.check_only,
            'new evidence only: output exists (use --check-only to preserve it)')
    read_archive = runpy.run_path(str(HERE / 'read-archive.py'))['read_archive']
    sha, members = read_archive(args.viewer_zip, args.expect_viewer_sha256)
    expected = {n: sha256(b) for n, b in members.items()}
    with tempfile.TemporaryDirectory(prefix='ogv-bluewhite-archive-') as temp:
        for n, b in members.items():
            (Path(temp) / n).write_bytes(b)
        opts = ['--signal', str(args.signal.resolve()), '--expect-sha256', args.expect_sha256, '--assets', temp]
        # Sequencing avoids one real-time stream perturbing the other's frame and bitrate interval checks.
        visual = run_suite('visual-bluewhite.mjs', opts, 8 * 1024 * 1024)
        require(visual['assetSHA256'] == expected and visual['assetsRequested'] == len(expected), 'visual bytes differ from archive')
        full = run_suite('run.mjs', opts, 96 * 1024)
        require(full['schema'] == 3 and full['suite'] == 'complete' and full['assetCount'] == len(expected) and full['assetsRequested'] == len(expected)
                and full['assetSHA256'] == expected and full['configInMemoryOnly'] is True, 'full E2E bytes differ from archive')
        require(full['signalSHA256'] == visual['signalSHA256'] == args.expect_sha256.lower()
                and full['peerSHA256'] == visual['peerSHA256'], 'pinned broker or worker mismatch')
    pictures, records = {}, {}
    for mode, size in VIEWS.items():
        view = visual['views'][mode]
        pictures[mode] = validated_png(view.pop('privatePNG'), size)
        require(set(view['states']) == {'ready', 'waiting', 'approved', 'network', 'confirmation', 'invalid'} and view['privacyChecked'] is True,
                'missing rendered state or privacy check')
        view['screenshot'] = {'name': NAMES[mode], 'sha256': sha256(pictures[mode]), 'bytes': len(pictures[mode]),
                              'width': size[0], 'height': size[1], 'state': 'ready', 'capture': 'private Chromium surface, viewport only, DPR 1'}
        records[mode] = view
    require(pictures['desktop'] != pictures['mobile'], 'independent mobile viewport required')
    report = {'schema': 1, 'passed': True, 'visualStartedUTC': visual['startedUTC'], 'visualEndedUTC': visual['endedUTC'],
              'chromiumMajor': visual['chromiumMajor'], 'viewerArchive': {'sha256': sha, 'assetCount': len(expected),
              'assetsRequestedInEachSuite': 9, 'originalConfigHashed': True, 'loopbackConfigInMemoryOnly': True, 'memberSHA256': expected},
              'signalSHA256': full['signalSHA256'], 'peerSHA256': full['peerSHA256'], 'completeE2E': complete_summary(full),
              'visual': records, 'scope': 'Fresh local invites issued by the real worker. Each viewport has its own Chromium context, replay context and synthetic gated H.264 stream. Only a private headless browser and loopback fixtures; no viewer DOM modifications, OS input, capture, accounts or WAN.',
              'limits': ['mobile Chromium viewport and touch emulation, not a physical phone', 'not a public CDN, NAT or TURN test', 'not a physical remote or user desktop']} 
    if not args.check_only:
        OUT.mkdir(parents=True, exist_ok=True)
        blobs = {NAMES[k]: b for k, b in pictures.items()}
        blobs[RECEIPT] = (json.dumps(report, indent=2, ensure_ascii=False) + chr(10)).encode('utf8')
        # Never replace old evidence. Roll back only files opened exclusively by this invocation.
        owned = []
        try:
            for name, blob in blobs.items():
                dest = OUT / name
                with dest.open('xb') as stream:
                    owned.append(dest)
                    stream.write(blob)
        except OSError:
            for dest in reversed(owned):
                dest.unlink(missing_ok=True)
            raise
    print(json.dumps({'passed': True, 'written': not args.check_only, 'viewerSHA256': sha, 'assets': len(expected),
                      'chromiumMajor': visual['chromiumMajor'], 'viewports': list(VIEWS.values()), 'fullCases': 2}))

if __name__ == '__main__':
    try:
        main()
    except (ValueError, OSError, binascii.Error, zipfile.BadZipFile, subprocess.TimeoutExpired, KeyError) as e:
        print('FAIL archive verification, local QA or exclusive evidence output: ' + (str(e) if isinstance(e, ValueError) else type(e).__name__), file=sys.stderr)
        sys.exit(1)
