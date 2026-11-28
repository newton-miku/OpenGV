import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import net from 'node:net';
import dgram from 'node:dgram';
import { once } from 'node:events';
import { setTimeout as delay } from 'node:timers/promises';
import { startFixture } from './native-fixture.mjs';
import { WIDTH, HEIGHT, FPS, codecConfig, idrForFrame, matchesPattern } from './pattern.mjs';

const local = '127.0.0.1';
function words(...values) {
  const b = Buffer.alloc(values.length * 4); values.forEach((v, i) => b.writeUInt32LE(v >>> 0, i * 4)); return b;
}
function blob(type, bytes) { return Buffer.concat([words(type, bytes.length), bytes]); }
async function waitFor(predicate) {
  const end = Date.now() + 3000;
  while (!predicate()) { assert.ok(Date.now() < end, 'timed out waiting for loopback receipt'); await delay(5); }
}
async function client(t, f) {
  assert.match(f.address, /^127\.0\.0\.1:[1-9]\d*$/);
  const s = net.connect(Number(f.address.split(':')[1]), local), connected = once(s, 'connect');
  let buf = Buffer.alloc(0); s.on('data', b => { buf = Buffer.concat([buf, b]); });
  s.on('error', () => {}); // protocol-negative cases intentionally destroy just this socket
  t.after(() => s.destroy()); await connected;
  return { s, async read(n) { await waitFor(() => buf.length >= n); const b = buf.subarray(0, n); buf = buf.subarray(n); return b; },
    async expect(...v) { assert.deepEqual(await this.read(v.length * 4), words(...v)); }, available() { return buf.length; } };
}
async function fixture(t) { const f = await startFixture(); t.after(() => f.close()); return f; }
async function waiting(t, f) {
  const i = f.sessions.length, c = await client(t, f);
  c.s.write(words(1)); await delay(5); c.s.write(words(2)); await c.expect(20, 2);
  const credential = blob(21, f.credential); c.s.write(credential.subarray(0, 5));
  await delay(5); c.s.write(credential.subarray(5)); await c.expect(20, 4);
  const n = f.sessions[i]; assert.equal(n.stage, 'waiting'); assert.deepEqual(n.trace, ['required', 'wait']);
  return { c, n };
}
async function udp(t) {
  const u = dgram.createSocket('udp4'), listening = once(u, 'listening');
  u.bind(0, local); await listening; t.after(() => new Promise(resolve => u.close(resolve))); return u;
}
async function send(u, b, port) { await new Promise((resolve, reject) => u.send(b, port, local, err => err ? reject(err) : resolve())); }

test('the two independently decoded 128×96 IDRs and the RGB oracle stay fixed', () => {
  assert.deepEqual([WIDTH, HEIGHT, FPS], [128, 96, 15]);
  const hashes = ['86761549aae6a57f96983dcbf0329ff15d13cb575f2565d0a277e29ad54dcaaf',
    '377e27f69b8bfea22b87231702ea262b2aad9e45a1291f6eb6242debb44a125b'];
  hashes.forEach((h, i) => {
    assert.equal(createHash('sha256').update(codecConfig).update(idrForFrame(i)).digest('hex'), h);
    assert.deepEqual(idrForFrame(i + 2), idrForFrame(i));
  });
  const decoded = [[253, 0, 0], [0, 254, 0], [0, 0, 254], [253, 253, 0]];
  assert.ok(matchesPattern(decoded)); assert.ok(!matchesPattern([...decoded].reverse()));
  assert.ok(!matchesPattern(decoded.slice(0, 3))); assert.ok(!matchesPattern([[256, 0, 0], ...decoded.slice(1)]));
  assert.ok(!matchesPattern(Array(4))); assert.ok(!matchesPattern(null));
});

// Optional independent decoder: OGV_QA_OPENCV=1 node --test tools/hosted-invite-qa/native-fixture.test.mjs
// Requires local Python and OpenCV with FFmpeg. Only an in-memory data URI
// enters the decoder, never a file name, external URL or device index.
test('software decoder presents 12 consecutive pictures and 48 correct pixel probes',
  { skip: process.env.OGV_QA_OPENCV !== '1' }, () => {
    const input = Buffer.concat(Array.from({ length: 12 }, (_, i) => [codecConfig, idrForFrame(i)]).flat());
    const script = [
      'import base64, json, sys, cv2',
      "uri = 'data:video/h264;base64,' + base64.b64encode(sys.stdin.buffer.read()).decode('ascii')",
      'decoder = cv2.VideoCapture(uri, cv2.CAP_FFMPEG)',
      'result = []',
      'for _ in range(12):',
      '    ok, bgr = decoder.read()',
      '    if not ok or bgr.shape[:2] != (96, 128): raise ValueError("unexpected frame")',
      '    result.append([bgr[y,x,::-1].tolist() for x,y in ((32,24),(96,24),(32,72),(96,72))])',
      'if decoder.read()[0]: raise ValueError("extra frame")',
      'decoder.release()',
      'print(json.dumps(result))',
    ].join('\n');
    const r = spawnSync('python', ['-B', '-c', script], { input, encoding: 'utf8', windowsHide: true, timeout: 8000 });
    assert.equal(r.status, 0, 'Python OpenCV/FFmpeg failed to decode the in-memory geometric source');
    const probes = JSON.parse(r.stdout); assert.equal(probes.length, 12); assert.ok(probes.every(matchesPattern));
  });

test('fresh printable credentials; approval wait and deny emit no media or input', async t => {
  const f = await fixture(t), other = await fixture(t);
  assert.match(f.credential.toString(), /^[A-Za-z0-9_-]{24}$/); assert.notDeepEqual(f.credential, other.credential);
  const { c, n } = await waiting(t, f); await delay(90);
  assert.equal(c.available(), 0); assert.equal(n.rx.length, 0); n.sendFrame();
  n.answer(false); await c.expect(20, 5); await waitFor(() => n.closed);
  assert.deepEqual(n.trace, ['required', 'wait', 'rejected']);
  assert.equal(n.declaredBinding, false); assert.equal(n.bound, false); assert.equal(n.frames, 0);
  assert.equal(n.packets, 0); assert.deepEqual(n.peers, { V: 0, A: 0 }); assert.deepEqual(n.events, []);
  assert.throws(() => n.answer(true)); assert.equal(f.failure, false);
});

test('a wrong code never reaches manual wait; unexpected pending input fails closed', async t => {
  const f = await fixture(t); const c = await client(t, f);
  c.s.write(words(1, 2)); await c.expect(20, 2);
  c.s.write(blob(21, Buffer.from('wrong-test-code'))); await c.expect(20, 1);
  const first = f.sessions[0]; await waitFor(() => first.closed);
  assert.deepEqual(first.trace, ['required']); assert.ok(!first.frames && !first.bound && f.failure);
  const f2 = await fixture(t), { c: c2, n } = await waiting(t, f2);
  c2.s.write(words(4, 1, 32000, 32000, 0, 0)); await waitFor(() => n.closed);
  assert.deepEqual(n.trace, ['required', 'wait']); assert.deepEqual(n.events, []);
  assert.ok(!n.bound && !n.frames && f2.failure); assert.throws(() => n.answer(true));
});

test('accepted v2 session binds both UDP lanes, emits fragmented IDRs, records virtual input and revokes', async t => {
  const f = await fixture(t), { c, n } = await waiting(t, f);
  n.answer(true); await c.expect(20, 0); assert.throws(() => n.answer(true));
  const caps = Buffer.from(JSON.stringify({ deviceName: 'test', mediaBindingV1: true, invite1080p60: true }));
  c.s.write(blob(31, caps)); await c.expect(8, 1); const desc = await c.read(60);
  assert.equal(desc.readUInt32LE(12), 128); assert.equal(desc.readUInt32LE(16), 96);
  c.s.write(words(9, 0)); await c.expect(2); const info = await c.read(24);
  const vPort = info.readUInt32LE(0), aPort = info.readUInt32LE(4);
  assert.ok(vPort > 0 && aPort > 0 && vPort !== aPort);
  assert.deepEqual([8, 12, 16].map(i => info.readUInt32LE(i)), [128, 96, 15]);
  await c.expect(37); const binding = await c.read(32); assert.notDeepEqual(binding, Buffer.alloc(32));
  await c.expect(7, codecConfig.length); assert.deepEqual(await c.read(codecConfig.length), codecConfig);
  assert.ok(n.declaredBinding && n.requested1080p60 && !n.bound && !n.frames);
  const v = await udp(t), a = await udp(t), stray = await udp(t), vData = [], aData = [];
  v.on('message', (data, peer) => { assert.equal(peer.address, local); vData.push(data); });
  a.on('message', data => aData.push(data));
  const punch = marker => Buffer.concat([Buffer.from(marker), binding]);
  const wrong = punch('V'); wrong[1] ^= 0xff; await send(stray, wrong, vPort);
  await send(a, punch('V'), aPort); await send(v, punch('V'), vPort);
  await waitFor(() => n.peers.V === v.address().port); assert.equal(n.peers.A, 0);
  assert.equal(n.bound, false); assert.equal(n.frames, 0);
  // Hold at exactly one key picture, the same seam the browser test uses.
  const original = n.sendFrame; let held = 0;
  n.sendFrame = function () { if (!this.frames) original.call(this); else held++; };
  await send(a, punch('A'), aPort); await waitFor(() => vData.length >= 14 && held > 0);
  assert.equal(n.frames, 1); assert.equal(n.packets, 14); assert.equal(aData.length, 0);
  assert.equal(n.bound, true); assert.equal(n.peers.A, a.address().port);
  await send(stray, punch('V'), vPort); await delay(25); assert.equal(n.peers.V, v.address().port);
  const ordered = vData.sort((x, y) => x.readUInt16LE(4) - y.readUInt16LE(4));
  const parts = ordered.map((p, i) => {
    assert.deepEqual([0, 2, 4, 6, 8].map(k => p.readUInt16LE(k)), [0x564f, 0, i, 14, p.length - 10]);
    assert.ok(p.length - 10 <= 1400); return p.subarray(10);
  });
  assert.deepEqual(Buffer.concat(parts), idrForFrame(0)); delete n.sendFrame;
  await waitFor(() => n.frames >= 2);
  const event = [4, -120, 0, 0, 0]; c.s.write(Buffer.concat([words(28, 5), words(4, ...event)]));
  await c.expect(6); await waitFor(() => n.events.length === 1); assert.deepEqual(n.events, [event]);
  n.revoke(); await waitFor(() => n.closed); const counters = [n.frames, n.packets, n.events.length];
  n.sendFrame(); await delay(130); assert.deepEqual([n.frames, n.packets, n.events.length], counters);
  assert.deepEqual(n.trace, ['required', 'wait', 'ok']); assert.equal(f.failure, false);
});
