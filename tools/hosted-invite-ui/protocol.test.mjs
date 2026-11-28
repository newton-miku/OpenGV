import test from "node:test";
import assert from "node:assert/strict";
import { webcrypto } from "node:crypto";
import { readFile, readdir } from "node:fs/promises";
import { runInNewContext } from "node:vm";
import { pageMode, parseInvite, resolveInvite, brokerURL, iceList, wirePacket, importSecret, sign, verifyAnswer, boundedSDP, MAX_SDP, MAX_SIGNAL } from "../../web/hosted-invite/protocol.mjs";
import { allowedCode, screenPoint, wheelStep } from "../../web/hosted-invite/input.mjs";
import { answer, fragment, room, ticket, secret, mac, CRLF } from "./fixture.mjs";
const asset = name => readFile(new URL("../../web/hosted-invite/" + name, import.meta.url), "utf8");

 test("fragment bootstrap scrubs synchronously before resolving other assets and drops malformed/query values", async () => {
  const boot = await asset("boot.js");
  for (const hash of [fragment, '#2.' + 'A'.repeat(43), "", "#bad"]) for (const fails of [true, false]) {
    const seq = [], location = { hash, search: "?signalingUrl=bad", pathname: "/cdn/sub/" }, listeners = {}, link = {};
    const hist = { replaceState: (s, t, to) => { seq.push("scrub"); if (fails) throw Error(); assert.equal(s, null); assert.equal(to, location.pathname); location.hash = location.search = ""; } };
    runInNewContext(boot, { location, history: hist, URL, window: { addEventListener: k => seq.push(k) },
      document: { createElement: () => link, currentScript: { src: "https://cdn.invalid/cdn/sub/boot.js" },
        head: { append: () => seq.push("style") }, addEventListener: (k, f) => { listeners[k] = f; seq.push(k); } } });
    assert.equal(seq[0], "scrub"); assert.ok(listeners.DOMContentLoaded); assert.equal(seq.includes("style"), !fails);
    if (!fails) assert.equal(link.href, "https://cdn.invalid/cdn/sub/style.css");
  }
});

 test("static assets are relative, script-only self, no inline execution, runtime storage, capture or beacon", async () => {
  const names = await readdir(new URL("../../web/hosted-invite/", import.meta.url));
  const [html, cfg, ...code] = await Promise.all(["index.html", "config.json", ...names.filter(n => /[.]m?js$/.test(n))].map(asset));
  assert.deepEqual(JSON.parse(cfg), {signalingUrl:""});
  assert.match(html, /script-src 'self'/); assert.match(html, /name="referrer" content="no-referrer"/);
  assert.match(html, /<script src="[.]\/boot[.]js" referrerpolicy="no-referrer"><\/script>/);
  // CSP origins are permissions, not links/resources. Narrowly exempt the observed meta tag only.
  const policies = html.match(/<meta http-equiv="Content-Security-Policy" content="[^"]*">/gi) ?? [];
  assert.equal(policies.length, 1); assert.match(policies[0], /form-action 'none'/);
  assert.ok(policies[0].includes("connect-src 'self' wss: ws://127.0.0.1:* https://ogv.hb.ddxnb.cn http://127.0.0.1:*;"));
  assert.doesNotMatch(html.replace(policies[0], ""), /https?:/i);
  assert.doesNotMatch(html, /<iframe|\son[a-z]+\s*=|unsafe-inline|<style\b/i);
  assert.deepEqual(html.match(/<form\b[^>]*>/gi), ['<form id="device-form" autocomplete="off" hidden>']);
  for (const control of html.match(/<(?:form|input|button|select|textarea)\b[^>]*>/gi) ?? []) {
    assert.doesNotMatch(control, /\s(?:action|formaction|method|formmethod|target|formtarget|name)\s*=/i);
  }
  assert.ok(!/(?:getUserMedia|getDisplayMedia|addTrack\(|localStorage|sessionStorage|indexedDB|document\.cookie|sendBeacon|\/api\/|console\.)/.test(code.join(" ")));
  assert.equal((html.match(/<script/g) ?? []).length, 1);
});

 test("strict canonical fragment: no pad bits, duplicate/missing keys, query secrets or extras", () => {
  const good = parseInvite(fragment); assert.equal(good?.room === room && good.ticket === ticket, true);
  assert.equal(Buffer.from(good.rawKey).toString("base64url") === secret, true);
  const noncanon = "A".repeat(21) + "B";
  for (const h of ["", fragment.replace("#r", "?r"), fragment + "&x=1", fragment.replace(room, noncanon),
    fragment.replace(ticket, "A".repeat(42) + "B"), fragment.replace(secret, "-".repeat(43)),
    fragment + "=", fragment + String.fromCharCode(10), fragment.replace("&t=", "&r="),
    fragment.replace("&t=", "%26t="), fragment.replace("&k=", "&token=")]) assert.equal(parseInvite(h) === null, true);
});

test("compact fragment derives the shared Go vector, with no network or endpoints in the seed", async () => {
  const v = JSON.parse(await readFile(new URL("./compact-vector.json", import.meta.url), "utf8"));
  assert.equal(v.fragment.length, 46);
  const legacy = `#r=${v.room}&t=${v.ticket}&k=${v.key}`;
  for (const h of [v.fragment, legacy]) {
    const parts = await resolveInvite(h, webcrypto.subtle);
    assert.ok(parts?.room === v.room && parts.ticket === v.ticket && Buffer.from(parts.rawKey).toString("base64url") === v.key);
    parts.rawKey.fill(0);
  }
  for (const h of [v.fragment + "=", v.fragment.slice(0, -1), v.fragment.slice(0, -1) + "x", v.fragment + "\n",
    v.fragment.replace(".", "%2E"), v.fragment.replace("#2", "#3"), v.fragment.replace("#", "?"), v.fragment + "&k=extra",
    "https://fixture.invalid/" + v.fragment]) assert.equal(await resolveInvite(h, webcrypto.subtle), null);
});

 test("only HTTPS/WSS deployment or literal loopback development, exact endpoint and config", () => {
  for (const h of ["localhost", "127.0.0.2", "[::1]", "10.2.3.4"]) assert.equal(pageMode(new URL("http://" + h), true), null);
  assert.equal(pageMode(new URL("https://cdn.invalid/sub/"), true), "tls"); assert.equal(pageMode(new URL("http://127.0.0.1:8000"), true), "loopback");
  assert.equal(pageMode(new URL("https://cdn.invalid/"), false), null);
  const valid = (raw, mode = "tls") => brokerURL({ signalingUrl: raw }, mode);
  assert.equal(valid("wss://signal.invalid:8443/v1/viewer"), "wss://signal.invalid:8443/v1/viewer");
  assert.equal(valid("ws://127.0.0.1:8002/v1/viewer", "loopback"), "ws://127.0.0.1:8002/v1/viewer");
  for (const s of ["", " ws://127.0.0.1/v1/viewer", "ws://127.0.0.1/v1/viewer", "wss://u:p@x.invalid/v1/viewer",
    "wss://x.invalid:0/v1/viewer", "wss://x.invalid:99999/v1/viewer", "wss://x.invalid/v1/viewer?", "wss://x.invalid/v1/viewer#x",
    "wss://x.invalid/v1/host", "wss://x.invalid/a/../v1/viewer", "/v1/viewer", "wss://x.invalid/v1/viewer/"]) assert.equal(valid(s), null);
  for (const h of ["localhost", "127.1", "2130706433", "0x7f000001", "127.0.0.1:0", "127.0.0.1.evil.invalid"])
    assert.equal(valid("ws://" + h + "/v1/viewer", "loopback"), null);
  assert.equal(brokerURL({ signalingUrl: "wss://signal.invalid/v1/viewer", extra: 1 }, "tls"), null);
});

 test("bounded approved ICE list, no STUN/TURN off-loopback in tests; bounded JSON", () => {
  const valid = [{urls:["stun:stun.example.invalid:3478"]}, {urls:["turns:[2001:db8::17]:5349?transport=tcp"], username:"fixture", credential:"synthetic"}];
  assert.deepEqual(iceList(valid, false), valid); assert.deepEqual(iceList([], true), []); assert.throws(() => iceList(valid, true));
  for (const l of [null, new Array(9).fill(valid[0]), [{}], [{urls:["http://x.invalid"]}], [{urls:["stun:x.invalid:0"]}],
    [{urls:["turns:user@relay.invalid"]}], [{urls:["stun:x.invalid?transport=tcp"]}], [{urls:["stun:x.invalid"], password:"x"}],
    [{urls:["turn:relay.invalid"], username:"x"}]]) assert.throws(() => iceList(l, false));
  const invalid = [{urls:["turn:relay.invalid"]}, {urls:["turns:relay.invalid?transport=udp"],username:"u",credential:"p"},
    {urls:["stun:relay..invalid"]}, {urls:["stun:[::::]"]}, {urls:["stun:255.255.255.255"], username:"u", credential:"p"},
    {urls:["turn:relay.invalid"], username:"u", credential:"bad space"}];
  for (const row of invalid) assert.throws(() => iceList([row], false));
  assert.throws(() => iceList([{urls:Array(8).fill("stun:a.invalid")}, {urls:["stun:b.invalid"]}], false));
  for (const s of [new Uint8Array(16), "not json", "[]", "null", JSON.stringify({type:0}), " ".repeat(MAX_SIGNAL+1),
    JSON.stringify({type:"x",s:"邀".repeat(MAX_SIGNAL/3)})]) assert.throws(() => wirePacket(s));
  assert.equal(boundedSDP("a".repeat(MAX_SDP)), true); assert.equal(boundedSDP("a".repeat(MAX_SDP + 1)), false);
  assert.equal(boundedSDP("邀".repeat(Math.ceil(MAX_SDP / 3))), false);
  assert.deepEqual(wirePacket('{"type":"waiting"}'), {type:"waiting"});
});

 test("HMAC interoperates with independent implementation, preserves role/room/CRLF and erases key bytes", async () => {
  const raw = parseInvite(fragment).rawKey, subtle = webcrypto.subtle, key = await importSecret(subtle, raw);
  assert.ok(raw.every(n => n === 0)); assert.equal(key.extractable, false);
  for (const [kind, body] of [["join", ""], ["offer", answer], ["answer", answer]]) assert.equal(await sign(subtle, key, kind, room, body) === mac(kind, body), true);
  assert.equal(await verifyAnswer(subtle, key, room, answer, mac("answer", answer)), true);
  for (const wrong of [mac("offer", answer), mac("answer", answer, "A".repeat(22)), mac("answer", answer.replaceAll(CRLF, String.fromCharCode(10))),
    "A".repeat(42)+"B", "A".repeat(43)+"=", null]) assert.equal(await verifyAnswer(subtle, key, room, answer, wrong), false);
  assert.equal(await verifyAnswer(subtle, key, room, "x".repeat(MAX_SDP+1), "A".repeat(43)), false);
});

 test("contain coordinates, bounded wheel notches, physical ordinary DOM code allowlist", () => {
  const r={left:20,top:10,width:160,height:160}; const p=(x,y,d=false)=>screenPoint(r,1600,900,x,y,d);
  assert.deepEqual(p(20,45),{x:0,y:0}); assert.deepEqual(p(180,135),{x:65535,y:65535}); assert.deepEqual(p(100,90),{x:32768,y:32768});
  assert.equal(p(100,44),null); assert.equal(p(181,90),null); assert.deepEqual(p(400,30,true),{x:65535,y:0});
  assert.equal(screenPoint(r,0,1,100,100),null); assert.equal(screenPoint(r,900,1600,54,90),null);
  const a=wheelStep(0,50,0); assert.equal(a.delta,0); assert.equal(wheelStep(a.remainder,50,0).delta,-120); assert.equal(wheelStep(0,-50,2).delta,360);
  for (const k of ["KeyQ", "Digit2", "Numpad8", "ShiftRight", "ArrowLeft", "F12"]) assert.equal(allowedCode(k),true);
  for (const k of ["q", "KeyQ!", "Shift", "F13", "BrowserBack", "AudioVolumeUp", "Unidentified"]) assert.equal(allowedCode(k),false);
});
