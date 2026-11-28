import test from "node:test";
import assert from "node:assert/strict";
import { createViewerStats } from "../../web/hosted-invite/rtc-stats.mjs";

// All reports, clocks, peers and delayed reads live in memory. No browser or sockets.
const EMPTY = { width: null, height: null, fps: null, kbps: null, lossPct: null, rttMs: null,
  bufferMs: null, decodeMs: null, route: "unknown", transport: null };
const DIRECT = { ...EMPTY, width: 128, height: 96, rttMs: 25, route: "direct", transport: "udp" };
const FULL = { ...DIRECT, fps: 20, kbps: 100, lossPct: 2, bufferMs: 15.625, decodeMs: 6.25 };
const video = (step, extra = {}) => ({ type: "inbound-rtp", id: "private-stream", kind: "video",
  ssrc: 804, timestamp: (1 + step) * 1000, transportId: "private-transport", frameWidth: 128, frameHeight: 96,
  framesPerSecond: 999, framesDecoded: 320 + step * 20, bytesReceived: 7000 + step * 12500,
  packetsReceived: 1000 + step * 98, packetsLost: 5 + step * 2, jitterBufferDelay: 8 + step * .25,
  jitterBufferEmittedCount: 80 + step * 16, totalDecodeTime: 2 + step * .125, ...extra });
function path({ transport, pair, local, remote } = {}) {
  return [
    { type: "transport", id: "private-transport", selectedCandidatePairId: "private-pair", ...transport },
    { type: "candidate-pair", id: "private-pair", transportId: "private-transport", state: "succeeded",
      currentRoundTripTime: .025, localCandidateId: "private-local", remoteCandidateId: "private-remote", ...pair },
    { type: "local-candidate", id: "private-local", transportId: "private-transport", protocol: "udp", candidateType: "host", ...local },
    { type: "remote-candidate", id: "private-remote", transportId: "private-transport", protocol: "udp", candidateType: "srflx", ...remote },
  ];
}
const report = (...rows) => new Map(rows.map(row => [row.id, row]));
const sample = (step, extra) => report(video(step, extra), ...path());
function queue(...reports) {
  return { calls: 0, getStats() {
    const result = reports[this.calls++];
    if (result instanceof Error) throw result;
    return result;
  } };
}
function rig(initialPeer, onPublish) {
  let serial = 0;
  const holder = { peer: initialPeer }, timers = new Map(), views = [];
  const win = Object.freeze({
    setTimeout(fn, ms) { timers.set(++serial, { fn, ms }); return serial; },
    clearTimeout(id) { timers.delete(id); },
  });
  const stats = createViewerStats({ win, getPeer: () => holder.peer, publish(view) {
    views.push(view); onPublish?.(view);
  } });
  return { holder, timers, views, stats, async open() { stats.setActive(true); await Promise.resolve(); },
    tick() {
      assert.equal(timers.size, 1, "one scheduled read per active panel");
      const [id, { fn, ms }] = timers.entries().next().value;
      assert.equal(ms, 1000); timers.delete(id); return fn();
    }, last: () => views.at(-1) };
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

test("no read before open; first sample has no rates; repeated open/pause and a fresh baseline", async () => {
  const peer = queue(sample(0), sample(1), sample(2)), h = rig(peer);
  assert.equal(peer.calls, 0); assert.deepEqual(h.views, []); assert.equal(h.timers.size, 0);
  const ready = h.open(); assert.equal(peer.calls, 1); await ready;
  assert.deepEqual(h.last(), DIRECT); h.stats.setActive(true); assert.equal(peer.calls, 1);
  await h.tick(); assert.deepEqual(h.last(), FULL);
  h.stats.setActive(false); assert.equal(h.timers.size, 0); assert.deepEqual(h.last(), EMPTY);
  h.stats.setActive(false); assert.equal(peer.calls, 2);
  await h.open(); assert.deepEqual(h.last(), DIRECT); assert.equal(peer.calls, 3);
  h.stats.close(); assert.deepEqual(h.last(), EMPTY); assert.equal(h.timers.size, 0);
});

for (const [name, local, remote, route, transport] of [
  ["ICE/TCP direct", { candidateType: "prflx", protocol: "tcp" }, { protocol: "tcp" }, "direct", "tcp"],
  ["direct protocol absent", { protocol: undefined }, {}, "direct", null],
  ["contradictory direct protocols", { protocol: "tcp" }, { protocol: "udp" }, "direct", null],
  ["local TURN/UDP", { candidateType: "relay", relayProtocol: "udp" }, {}, "relay", "udp"],
  ["local TURN/TCP despite UDP ICE", { candidateType: "relay", relayProtocol: "tcp" }, {}, "relay", "tcp"],
  ["both relay: use viewer TURN/TLS", { candidateType: "relay", relayProtocol: "tls" }, { candidateType: "relay", relayProtocol: "tcp" }, "relay", "tls"],
  ["local relay without TURN protocol", { candidateType: "relay", protocol: "tcp" }, {}, "relay", null],
  ["remote relay only: never claim remote TURN/TCP", { protocol: "tcp", relayProtocol: "tcp" }, { candidateType: "relay", relayProtocol: "tcp" }, "relay", null],
  ["unlisted TURN protocol", { candidateType: "relay", relayProtocol: "private-protocol-marker" }, {}, "relay", null],
  ["unlisted candidate type", {}, { candidateType: "private-type-marker" }, "unknown", null],
]) test(name, async () => {
  const rows = path({ local, remote });
  for (const row of rows) for (const forbidden of ["address", "ip", "url", "usernameFragment", "privateKey"]) {
    Object.defineProperty(row, forbidden, { enumerable: true, get() { throw new Error("private fixture value read"); } });
  }
  const h = rig(queue(report(video(0), ...rows))); await h.open();
  assert.deepEqual(h.last(), { ...DIRECT, route, transport }); // Exact output schema; no raw IDs/fields.
  h.stats.close();
});

test("only the selected pair of this video transport, never a busy, nominated or successful alternative", async () => {
  const extras = [
    { id: "other-transport", type: "transport", selectedCandidatePairId: "other-pair" },
    { id: "other-pair", type: "candidate-pair", transportId: "other-transport", selected: true, nominated: true,
      state: "succeeded", bytesReceived: 9999999, currentRoundTripTime: 1.5, localCandidateId: "other-local" },
    { id: "other-local", type: "local-candidate", candidateType: "relay", relayProtocol: "tcp" },
    video(8, { kind: "audio", id: "audio-ssrc", transportId: "other-transport" }),
    video(8, { type: "outbound-rtp", id: "sending-video" }),
  ];
  const make = (options, overrides) => report(...extras, video(0, overrides), ...path(options));
  const h = rig(queue(make(),
    make({ transport: { selectedCandidatePairId: undefined } }),
    make({ transport: { selectedCandidatePairId: "other-pair" } }),
    make({ pair: { state: "failed" } }),
    make({}, { transportId: "missing-transport" }),
    make({}, { transportId: undefined }), // Two transports: cannot infer which one.
    make({ pair: { remoteCandidateId: "absent" } }),
    make({ remote: { transportId: "other-transport" } }),
    make({ pair: { localCandidateId: "private-remote", remoteCandidateId: "private-local" } })
  ));
  await h.open(); assert.deepEqual(h.last(), DIRECT);
  for (let i = 0; i < 8; i++) {
    await h.tick(); assert.deepEqual(h.last(), { ...DIRECT, route: "unknown", transport: null, rttMs: i < 5 ? null : 25 });
  }
  h.stats.close();
});

test("use actual RTP elapsed time and discard a previous route when the transport changes its selected pair", async () => {
  const direct = path(), relay = path({
    transport: { selectedCandidatePairId: "now-selected" }, pair: { id: "now-selected", localCandidateId: "relay-now", currentRoundTripTime: .04 },
    local: { id: "relay-now", candidateType: "relay", relayProtocol: "tls" }
  });
  const h = rig(queue(sample(0), report(video(1, { timestamp: 2600 }), ...direct, ...relay),
    report(video(2, { timestamp: 3600 }), ...direct, ...relay, { ...relay[0], selectedCandidatePairId: undefined })));
  await h.open(); await h.tick();
  assert.deepEqual(h.last(), { ...FULL, fps: 12.5, kbps: 62.5, rttMs: 40, route: "relay", transport: "tls" });
  await h.tick(); assert.deepEqual(h.last(), { ...FULL, rttMs: null, route: "unknown", transport: null });
  h.stats.close();
});

test("missing dimensions, counters, signed loss or nonfinite values never become zero", async () => {
  const h = rig(queue(sample(0, { bytesReceived: undefined, jitterBufferEmittedCount: null }),
    report(video(1, { frameWidth: 0, frameHeight: "96", framesDecoded: NaN, packetsLost: -1 }), ...path({ pair: { currentRoundTripTime: Infinity } })),
    sample(2, { jitterBufferDelay: -1 }), sample(3, { packetsLost: 1 }), sample(4)));
  await h.open(); await h.tick(); assert.deepEqual(h.last(), { ...EMPTY, route: "direct", transport: "udp" });
  await h.tick(); assert.deepEqual(h.last(), { ...FULL, fps: null, decodeMs: null, lossPct: null, bufferMs: null });
  await h.tick(); assert.deepEqual(h.last(), { ...FULL, lossPct: null, bufferMs: null }); // A loss correction is not zero loss.
  await h.tick(); assert.equal(h.last().fps, 20); assert.equal(h.last().bufferMs, 15.625);
  h.stats.close();
});

test("valid zero deltas vs quantities undefined without packets, emitted frames or decoded frames", async () => {
  const paused = video(0, { timestamp: 2000 });
  const h = rig(queue(sample(0), report(paused, ...path({ pair: { currentRoundTripTime: 0 } })),
    report({ ...paused, timestamp: 3000, packetsReceived: paused.packetsReceived + 5,
      jitterBufferEmittedCount: paused.jitterBufferEmittedCount + 1, framesDecoded: paused.framesDecoded + 2 }, ...path())));
  await h.open(); await h.tick();
  assert.deepEqual(h.last(), { ...DIRECT, fps: 0, kbps: 0, rttMs: 0 });
  await h.tick(); assert.deepEqual(h.last(), { ...DIRECT, fps: 2, kbps: 0, lossPct: 0, bufferMs: 0, decodeMs: 0 });
  h.stats.close();
});

test("one reset monotonic counter invalidates the interval; fresh same-source counters recover", async () => {
  const h = rig(queue(sample(0), sample(1, { bytesReceived: 1 }), sample(2, { bytesReceived: 12501 })));
  await h.open(); await h.tick(); assert.deepEqual(h.last(), DIRECT);
  await h.tick(); assert.deepEqual(h.last(), FULL); h.stats.close();
});

test("discard ambiguous or different sources, missing SSRC/timestamp, tiny or suspended intervals", async () => {
  for (const changed of [sample(1, { ssrc: 900 }), sample(1, { id: "replacement" }), sample(1, { ssrc: undefined }),
    sample(1, { timestamp: undefined }), sample(1, { timestamp: 1005 }), sample(1, { timestamp: 7100 })]) {
    const h = rig(queue(sample(0), changed)); await h.open(); await h.tick(); assert.deepEqual(h.last(), DIRECT); h.stats.close();
  }
  const multi = report(video(1), video(1, { id: "other-video", ssrc: 908 }), ...path());
  const h = rig(queue(sample(0), multi, sample(2))); await h.open(); await h.tick();
  assert.deepEqual(h.last(), { ...DIRECT, width: null, height: null });
  await h.tick(); assert.deepEqual(h.last(), DIRECT); h.stats.close();
});

test("cached timestamps do not invent rates; time reversal or counters moving at the same time cannot poison the next rate", async () => {
  const a = rig(queue(sample(0), sample(0), sample(1))); await a.open(); await a.tick();
  assert.deepEqual(a.last(), DIRECT); await a.tick(); assert.deepEqual(a.last(), FULL); a.stats.close();
  for (const badTime of [1000, 999]) {
    const h = rig(queue(sample(0), sample(20, { timestamp: badTime }), sample(1), sample(2)));
    await h.open(); await h.tick(); assert.deepEqual(h.last(), DIRECT); await h.tick(); assert.deepEqual(h.last(), DIRECT);
    await h.tick(); assert.deepEqual(h.last(), FULL); h.stats.close();
  }
});

test("missing peer, malformed report or rejected reads clear measurements and do not leak browser errors", async () => {
  const failure = deferred();
  const h = rig(null); await h.open(); assert.deepEqual(h.last(), EMPTY);
  h.holder.peer = {}; await h.tick(); assert.deepEqual(h.last(), EMPTY);
  h.holder.peer = queue(sample(0), failure.promise, sample(2), null, sample(3), sample(4));
  await h.tick(); assert.deepEqual(h.last(), DIRECT);
  const late = h.tick(); assert.equal(h.timers.size, 0); failure.reject(new Error("private fixture error")); await late;
  assert.deepEqual(h.last(), EMPTY); await h.tick(); assert.deepEqual(h.last(), DIRECT);
  await h.tick(); assert.deepEqual(h.last(), EMPTY); await h.tick(); assert.deepEqual(h.last(), DIRECT);
  await h.tick(); assert.deepEqual(h.last(), FULL); h.stats.close();
});

test("replaced peer ignores its outstanding report and never mixes counters between peer objects", async () => {
  const stale = deferred(), a = queue(sample(0), stale.promise), b = queue(sample(2), sample(3)), h = rig(a);
  await h.open(); const late = h.tick(); h.holder.peer = b; stale.resolve(sample(1)); await late;
  assert.deepEqual(h.last(), EMPTY); await h.tick(); assert.deepEqual(h.last(), DIRECT);
  await h.tick(); assert.deepEqual(h.last(), FULL); h.stats.close();
});

test("collapse, reopen and permanent close make prior asynchronous reads and queued callbacks inert", async () => {
  const old = deferred(), final = deferred(), peer = queue(old.promise, sample(3), final.promise);
  const h = rig(peer); h.stats.setActive(true); h.stats.setActive(true);
  assert.equal(peer.calls, 1); assert.equal(h.timers.size, 0); assert.deepEqual(h.views, []);
  h.stats.setActive(false); assert.deepEqual(h.views, [EMPTY]); await h.open(); assert.deepEqual(h.views, [EMPTY, DIRECT]);
  old.resolve(sample(0)); await Promise.resolve(); assert.deepEqual(h.views, [EMPTY, DIRECT]); assert.equal(h.timers.size, 1);
  const late = h.tick(); h.stats.close(); h.stats.close(); h.stats.setActive(true);
  final.reject(new Error("private late error")); await late;
  assert.deepEqual(h.views, [EMPTY, DIRECT, EMPTY]); assert.equal(h.timers.size, 0); assert.equal(peer.calls, 3);
  const h2 = rig(queue(sample(0))); await h2.open(); const queued = [...h2.timers.values()][0].fn;
  h2.stats.setActive(false); await queued(); assert.deepEqual(h2.views, [DIRECT, EMPTY]); assert.equal(h2.timers.size, 0);
  h2.stats.close();
});

test("a renderer closing from inside publish cannot revive the timer", async () => {
  const h = rig(queue(sample(0)), view => { if (view.width !== null) h.stats.close(); });
  await h.open(); assert.deepEqual(h.views, [DIRECT, EMPTY]); assert.equal(h.timers.size, 0);
});
