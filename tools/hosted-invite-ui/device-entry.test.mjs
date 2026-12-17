import test from "node:test";
import assert from "node:assert/strict";
import { createECDH, createCipheriv, hkdfSync, randomBytes } from "node:crypto";
import { setImmediate as tick } from "node:timers/promises";
import { harness, until, fragment, room, ticket, secret, mac, answer } from "./fixture.mjs";

// All DOM, HTTP, WebSocket, RTC and clocks are doubles. Only cryptography is real.
const cfg = { signalingUrl: "ws://127.0.0.1:8011/v1/viewer", deviceApiUrl: "http://127.0.0.1:8012/v1/web-id/request" };
const id = "123456789", grouped = "123 456 789";
const marker = "untrusted-directory-diagnostic";
function response(status, body) {
  return { ok: status >= 200 && status < 300, status, redirected: false, text: async () => JSON.stringify(body) };
}
function receipt(round = 1) {
  return { requestId: Buffer.alloc(16, round).toString("base64url"), accessToken: Buffer.alloc(32, round + 64).toString("base64url") };
}
function deferred() { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; }
function fill(h, value) { const field = h.nodes["remote-device-id"]; field.value = value; field.fire("input"); }
const detail = h => h.nodes.workspace.dataset.detail;
const calls = (h, action) => h.fetches.filter(x => x.url.pathname.endsWith("/" + action));
const counts = h => [h.fetches.length, h.sockets.length, h.peers.length];
function privateUI(h, ...extra) {
  const rendered = JSON.stringify(Object.values(h.nodes).map(n => [n.textContent, n.attrs, n.dataset, n.value]));
  for (const s of [room, ticket, secret, marker, ...extra]) assert.equal(rendered.includes(s), false);
}
async function viewer(handlers, options = {}) {
  return harness({ fragment: "", ...options, fetch: async (url, opts) => {
    if (opts.method !== "POST") {
      assert.ok(url.pathname.endsWith("/hosted-invite/config.json"));
      return handlers.config ? handlers.config() : response(200, cfg);
    }
    // Unrecognized URLs in either path are rejected by this fixture.
    const path = url.pathname.split("/").at(-1);
    assert.deepEqual([url.origin, url.pathname, url.search, url.hash], [new URL(cfg.deviceApiUrl).origin, "/v1/web-id/" + path, "", ""]);
    return handlers[path](JSON.parse(opts.body), opts);
  } });
}
function confirmCancel(h) {
  h.press("disconnect"); assert.equal(h.nodes["end-prompt"].hidden, false); h.press("end-confirm");
}

// Independent synthetic host; it has explicitly shared the fixture invite, not approved the viewer.
function seal(request, rid, raw = fragment) {
  const pair = createECDH("prime256v1"), hostKey = pair.generateKeys().toString("base64url");
  const shared = pair.computeSecret(Buffer.from(request.viewerKey, "base64url")), iv = randomBytes(12);
  const key = hkdfSync("sha256", shared, Buffer.from(rid, "base64url"), "OpenGV/web-id/fragment-key/v1", 32);
  const cipher = createCipheriv("aes-256-gcm", key, iv);
  cipher.setAAD(Buffer.from(["OpenGV/web-id/fragment/v1", request.deviceId, rid, hostKey].join("\n")));
  const box = Buffer.concat([cipher.update(raw, "utf8"), cipher.final(), cipher.getAuthTag()]).toString("base64url");
  shared.fill(0); new Uint8Array(key).fill(0);
  return { state: "ready", hostKey, iv: iv.toString("base64url"), box };
}

test("bare ID form is inert until one valid trusted foreground activation, never a raw submit", async () => {
  const blocked = deferred(); const h = await viewer({ config: () => blocked.promise });
  assert.equal(h.state, "idle"); assert.equal(detail(h), "deviceEntry"); assert.equal(h.nodes.workspace.dataset.entry, "device");
  assert.equal(h.nodes["device-form"].hidden, false); assert.equal(h.nodes["remote-device-id"].disabled, false);
  for (const bad of ["", "023456789", "12345678", "1234567890", "１２３４５６７８９", "123-456-789", " 123456789"]) {
    fill(h, bad); assert.equal(h.join.disabled, true); h.press("join");
    assert.equal(h.nodes["remote-device-id"].attrs["aria-invalid"], String(!!bad));
  }
  fill(h, grouped); assert.equal(h.join.disabled, false); assert.equal(h.nodes["remote-device-id"].attrs["aria-invalid"], "false");
  assert.ok(h.nodes["device-form"].fire("submit").defaultPrevented); // requestSubmit() is not user consent.
  h.press("join", { isTrusted: false }); h.press("join", { defaultPrevented: true });
  for (const parts of [{ isTrusted: false }, { isComposing: true }, { repeat: true }, { keyCode: 229 }]) {
    assert.ok(h.nodes["remote-device-id"].fire("keydown", { key: "Enter", ...parts }).defaultPrevented);
  }
  h.doc.hidden = true; h.press("join"); h.doc.hidden = false; h.doc.focused = false; h.press("join"); h.doc.focused = true;
  await tick(); assert.deepEqual(counts(h), [0, 0, 0]);
  assert.ok(h.nodes["remote-device-id"].fire("keydown", { key: "Enter" }).defaultPrevented);
  h.press("join"); assert.deepEqual(counts(h), [1, 0, 0]); assert.equal(detail(h), "deviceSending");
  h.doc.hidden = true; h.doc.fire("visibilitychange"); assert.equal(detail(h), "devicePaused"); assert.ok(h.fetches[0].opts.signal.aborted);
  blocked.resolve(response(200, cfg)); await tick(); assert.deepEqual(counts(h), [1, 0, 0]);
});

test("a damaged nonempty fragment cannot fall back to the ID form, config, or directory", async () => {
  for (const hash of ["#", "#r=", fragment + "&extra=1", "#2.bad", "#device=123456789"]) {
    const h = await viewer({}, { fragment: hash }); assert.equal(h.reason, "invalid"); assert.equal(h.state, "error");
    fill(h, id); h.nodes["device-form"].fire("submit"); h.press("join"); await tick();
    assert.ok(h.nodes["device-form"].hidden && h.nodes["remote-device-id"].disabled && h.join.disabled);
    assert.deepEqual(counts(h), [0, 0, 0]); privateUI(h);
  }
});

test("old config, invalid route and unsupported directory explain direct-link fallback without leaking server replies", async () => {
  for (const [config, status, posts] of [[{ signalingUrl: cfg.signalingUrl }, 0, 0],
    [{ ...cfg, deviceApiUrl: "http://127.0.0.1:8012/wrong" }, 0, 0], [cfg, 404, 1], [cfg, 405, 1]]) {
    const h = await viewer({ config: () => response(200, config), request: () => response(status, { error: marker }) });
    fill(h, id); h.press("join"); await until(() => detail(h) === "deviceDeployment");
    assert.equal(h.state, "idle"); assert.match(h.status.textContent, /直接发送一次性邀请链接/);
    assert.deepEqual(counts(h), [1 + posts, 0, 0]); assert.equal(h.join.disabled, false); privateUI(h);
  }
});

test("a waiting request can cancel, time out or leave foreground; withdraw once with the matching receipt", async () => {
  for (const reason of ["deviceCancelled", "deviceTimeout", "devicePaused", "closed"]) {
    const r = receipt(), h = await viewer({ request: () => response(202, r), status: () => response(200, { state: "waiting" }),
      cancel: () => response(204) }, { confirmEnd: true });
    fill(h, grouped); h.press("join"); await until(() => [...h.timers.values()].some(t => t.ms === 2_000));
    assert.equal(detail(h), "deviceWaiting"); assert.match(h.status.textContent, /仍需对方/); assert.doesNotMatch(h.status.textContent, /已同意/);
    assert.equal(h.toggle.disabled, true); assert.equal(h.sockets.length + h.peers.length, 0);
    const { opts } = calls(h, "request")[0], req = JSON.parse(opts.body);
    assert.deepEqual(Object.keys(req).sort(), ["deviceId", "viewerKey"]); assert.equal(req.deviceId, id);
    const pub = Buffer.from(req.viewerKey, "base64url"); assert.equal(pub.length, 65); assert.equal(pub[0], 4);
    assert.equal(opts.headers.Authorization, undefined); assert.equal(calls(h, "status")[0].opts.headers.Authorization === "Bearer " + r.accessToken, true);
    assert.ok(h.expire(2_000)); await until(() => calls(h, "status").length === 2 && [...h.timers.values()].some(t => t.ms === 2_000));
    if (reason === "deviceCancelled") { h.press("disconnect"); h.press("end-cancel"); assert.equal(detail(h), "deviceWaiting"); confirmCancel(h); }
    if (reason === "deviceTimeout") assert.ok(h.expire(90_000));
    if (reason === "devicePaused") { h.doc.hidden = true; h.doc.fire("visibilitychange"); h.win.fire("blur"); }
    if (reason === "closed") h.win.fire("pagehide");
    await tick(); assert.equal(detail(h), reason); assert.equal(h.timers.size, 0);
    const cancel = calls(h, "cancel"); assert.equal(cancel.length, 1); const last = cancel[0].opts;
    assert.equal(last.keepalive, true); assert.equal(last.signal, undefined); assert.equal(last.headers.Authorization === "Bearer " + r.accessToken, true);
    assert.deepEqual(JSON.parse(last.body), { requestId: r.requestId });
    for (const { opts } of h.fetches) assert.deepEqual([opts.credentials, opts.cache, opts.redirect, opts.referrerPolicy], ["omit", "no-store", "error", "no-referrer"]);
    privateUI(h, req.viewerKey, r.requestId, r.accessToken); assert.equal(h.sockets.length + h.peers.length, 0);
  }
});

test("late creation after a local timeout is withdrawn, without contaminating a new explicit attempt", async () => {
  const old = deferred(), seen = [];
  const h = await viewer({ request: body => { seen.push(body); return seen.length === 1 ? old.promise : response(202, receipt(2)); },
    status: () => response(200, { state: "waiting" }), cancel: () => response(204) }, { confirmEnd: true });
  fill(h, id); h.press("join"); await until(() => seen.length === 1);
  assert.ok(h.expire(12_000)); assert.equal(detail(h), "deviceTimeout"); assert.equal(calls(h, "cancel").length, 0);
  h.press("join"); await until(() => calls(h, "status").length === 1);
  old.resolve(response(202, receipt(1))); await until(() => calls(h, "cancel").length === 1);
  assert.notEqual(seen[0].viewerKey, seen[1].viewerKey); assert.equal(detail(h), "deviceWaiting");
  const retired = calls(h, "cancel")[0].opts; assert.equal(retired.headers.Authorization === "Bearer " + receipt(1).accessToken, true);
  assert.deepEqual(JSON.parse(retired.body), { requestId: receipt(1).requestId });
  const status = calls(h, "status"); assert.equal(status.length, 1); assert.deepEqual(JSON.parse(status[0].opts.body), { requestId: receipt(2).requestId });
  confirmCancel(h); await tick(); assert.equal(calls(h, "cancel").length, 2); assert.equal(detail(h), "deviceCancelled");
  assert.equal(h.sockets.length + h.peers.length + h.timers.size, 0);
});

test("a delayed status cannot revive a hidden/cancelled page, even if it carries a valid invitation", async () => {
  const status = deferred(), r = receipt(); let request;
  const h = await viewer({ request: body => { request = body; return response(202, r); }, status: () => status.promise, cancel: () => response(204) });
  fill(h, id); h.press("join"); await until(() => calls(h, "status").length);
  h.win.fire("blur"); assert.equal(detail(h), "devicePaused"); assert.ok(calls(h, "status")[0].opts.signal.aborted);
  status.resolve(response(200, seal(request, r.requestId))); await tick(); assert.equal(calls(h, "cancel").length, 1);
  assert.equal(detail(h), "devicePaused"); assert.equal(h.sockets.length + h.peers.length + h.timers.size, 0);
});

test("a throttled request unlocks only on cooldown, never auto-retries; a final unavailable remains private", async () => {
  const seen = [], h = await viewer({ request: body => { seen.push(body); return seen.length === 1 ? response(429, marker) : response(202, receipt(2)); },
    status: () => response(200, { state: "unavailable" }), cancel: () => response(204) });
  fill(h, id); h.press("join"); await until(() => detail(h) === "deviceRate");
  fill(h, "987654321"); assert.equal(h.join.disabled, true); h.press("join"); await tick(); assert.equal(seen.length, 1);
  assert.ok(h.expire(10_000)); h.win.fire("focus"); await tick(); assert.equal(detail(h), "deviceRetry"); assert.equal(seen.length, 1);
  h.press("join"); await until(() => detail(h) === "deviceUnavailable"); assert.notEqual(seen[0].viewerKey, seen[1].viewerKey);
  assert.equal(seen[1].deviceId, "987654321"); assert.equal(calls(h, "cancel").length, 0); assert.equal(h.timers.size, 0);
  assert.equal(h.sockets.length + h.peers.length, 0); privateUI(h, receipt(2).accessToken);
});

test("bad receipts, unrecognized messages and corrupt envelopes fail closed without displaying raw data", async () => {
  const r = receipt();
  for (const mode of ["untrusted-receipt", "unknown-message", "bad-tag", "non-invite", "network"]) {
    let body;
    const h = await viewer({ request: x => { body = x; return response(202, mode === "untrusted-receipt" ? { ...r, href: marker } : r); },
      status: () => {
        if (mode === "network") throw Error(marker);
        if (mode === "unknown-message") return response(200, { state: "waiting", message: marker });
        if (mode === "non-invite") return response(200, seal(body, r.requestId, "x".repeat(117)));
        const env = seal(body, r.requestId); env.box = (env.box[0] === "A" ? "B" : "A") + env.box.slice(1); return response(200, env);
      }, cancel: () => response(204) });
    fill(h, id); h.press("join"); await until(() => detail(h) === "deviceNetwork", mode);
    assert.equal(calls(h, "status").length, mode === "untrusted-receipt" ? 0 : 1);
    assert.equal(calls(h, "cancel").length, ["network", "unknown-message"].includes(mode) ? 1 : 0);
    assert.equal(h.join.disabled, false); assert.equal(h.sockets.length + h.peers.length + h.timers.size, 0); privateUI(h, r.accessToken);
  }
});

test("ready delivers the explicit shared link, never consent: ordinary proof/join, host approval, first frame and input gate still apply", async () => {
  const r = receipt(); let body, envelope;
  const h = await viewer({ request: x => { body = x; return response(202, r); }, status: () => { envelope = seal(body, r.requestId); return response(200, envelope); } });
  fill(h, id); h.press("join"); await until(() => h.ws);
  assert.equal(detail(h), "deviceAccepted"); assert.match(h.status.textContent, /仍需对方在本机同意/); assert.doesNotMatch(h.status.textContent, /已同意/);
  assert.deepEqual(counts(h), [3, 1, 0]); assert.equal(h.nodes["remote-device-id"].value, ""); h.press("enable-input");
  assert.equal(h.ws.sent.length, 0); h.ws.open();
  const first = h.ws.sent[0]; assert.deepEqual(Object.keys(first).sort(), ["proof", "room", "ticket", "type"]);
  assert.ok(first.type === "join" && first.room === room && first.ticket === ticket && first.proof === mac("join", ""));
  assert.equal(JSON.stringify(first).includes(secret), false); h.ws.recv({ type: "waiting" });
  assert.equal(detail(h), "waiting"); assert.equal(h.peers.length, 0); assert.equal(h.toggle.disabled, true);
  h.ws.recv({ type: "approved", iceServers: [] }); await until(() => h.pc?.iceGatheringState === "gathering");
  assert.equal(detail(h), "preparing"); assert.equal(h.toggle.disabled, true);
  h.pc.complete(); await until(() => h.ws.sent.some(p => p.type === "offer"));
  h.ws.recv({ type: "answer", sdp: answer, mac: mac("answer", answer) }); await until(() => h.pc.applied.length); await tick();
  h.pc.connectICE(); h.dc.open(); h.press("enable-input"); assert.deepEqual(h.dc.sent, []);
  h.render(); assert.equal(h.toggle.disabled, false); assert.deepEqual(h.dc.sent, []);
  h.press("enable-input"); assert.deepEqual(h.dc.sent, [{ type: "input-mode", enabled: true }]);
  h.press("disconnect"); privateUI(h, r.requestId, r.accessToken, body.viewerKey, envelope.hostKey, envelope.iv, envelope.box);
  assert.deepEqual(h.ws.sent.at(-1), { type: "end", reason: "closed" }); assert.equal(h.timers.size, 0);
});

test("foreground loss cancels the device handoff before join/approval, even before its visibility event dispatches", async () => {
  for (const when of ["not-yet-joined", "event-before-approval", "focus-before-approval"]) {
    const r = receipt(); let req;
    const h = await viewer({ request: b => { req = b; return response(202, r); }, status: () => response(200, seal(req, r.requestId)) });
    fill(h, id); h.press("join"); await until(() => h.ws);
    if (when === "not-yet-joined") { h.doc.hidden = true; h.ws.open(); assert.deepEqual(h.ws.sent, []); }
    else {
      h.ws.open(); h.ws.recv({ type: "waiting" });
      if (when === "event-before-approval") { h.doc.hidden = true; h.doc.fire("visibilitychange"); }
      else h.doc.focused = false;
      h.ws.recv({ type: "approved", iceServers: [] });
      assert.deepEqual(h.ws.sent.at(-1), { type: "end", reason: "closed" });
    }
    assert.equal(h.state, "closed"); assert.equal(h.ws.readyState, 3);
    assert.equal(h.peers.length + h.timers.size, 0); assert.equal(calls(h, "cancel").length, 0);
  }
});
