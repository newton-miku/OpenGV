// Entirely synthetic, in memory. No real socket, media capture, native input or other device.
import { createHmac, webcrypto } from "node:crypto";
import { setImmediate as yieldTurn, setTimeout as delay } from "node:timers/promises";
import { mount } from "../../web/hosted-invite/app.mjs";
const enc = b => Buffer.from(b).toString("base64url");
const material = n => Uint8Array.from({ length: n }, (_, i) => (i * 17 + n) & 255);
export const room = enc(material(16)), ticket = enc(material(32).map(x => x ^ 3)), secret = enc(material(32));
export const fragment = "#r=" + room + "&t=" + ticket + "&k=" + secret;
export const CRLF = String.fromCharCode(13, 10);
export const completeOffer = ["v=0", "s=synthetic complete offer", "a=end-of-candidates", ""].join(CRLF);
export const answer = ["v=0", "s=synthetic answer", "中文 SDP / preserve bytes", ""].join(CRLF);
export const mac = (kind, body, r = room) => createHmac("sha256", Buffer.from(secret, "base64url"))
  .update(["opengv-web-v1", kind, r, body].join(String.fromCharCode(10)), "utf8").digest("base64url");
export async function until(fn, label = "synthetic transition") {
  // WebCrypto runs outside the fake window clock. Hundreds of event loop
  // turns can finish before its worker is scheduled on a shared runner.
  const deadline = performance.now() + 3000;
  while (!fn()) {
    if (performance.now() >= deadline) throw Error(label + " did not settle within 3s");
    await delay(1);
  }
}
class Events {
  listeners = new Map();
  addEventListener(name, f) { const s = this.listeners.get(name) ?? new Set(); s.add(f); this.listeners.set(name, s); }
  removeEventListener(name, f) { this.listeners.get(name)?.delete(f); }
  fire(name, parts = {}) {
    const event = { isTrusted: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...parts };
    this["on" + name]?.(event); this.listeners.get(name)?.forEach(f => f(event)); return event;
  }
}
export async function harness(options = {}) {
  const win = new Events(), doc = new Events(), nodes = {}, peers = [], sockets = [], fetches = [];
  const timers = new Map(), frames = new Map(), rafs = new Map(); let next = 0;
  doc.hidden = false; doc.focused = true; doc.hasFocus = () => doc.focused;
  class Element extends Events {
    dataset = {}; attrs = {}; disabled = true; textContent = "";
    setAttribute(k, v) { this.attrs[k] = v; }
    focus() { if (doc.activeElement !== this) { doc.activeElement?.fire("blur"); doc.activeElement = this; } }
  }
  for (const id of ["join", "enable-input", "disconnect", "status", "screen", "workspace"]) nodes[id] = new Element();
  if (options.deviceForm !== false) {
    for (const id of ["device-form", "remote-device-id", "device-hint", "join-caption", "entry-context"]) nodes[id] = new Element();
    nodes["device-form"].hidden = true; nodes["remote-device-id"].value = "";
  }
  if (options.confirmEnd) {
    for (const id of ["end-prompt", "end-cancel", "end-confirm"]) nodes[id] = new Element();
    nodes["end-prompt"].hidden = true;
  }
  if (options.endPrompt) { nodes["end-prompt"] = new Element(); nodes["end-prompt"].hidden = true; }
  if (options.touchPreference) {
    nodes["touch-mode"] = new Element(); nodes["touch-pointer"] = new Element();
    nodes["touch-pointer"].style = {}; nodes["touch-pointer"].hidden = true;
  }
  doc.getElementById = k => nodes[k];
  const screen = nodes.screen; screen.dataset.ready = screen.dataset.input = "false"; screen.tabIndex = -1;
  nodes["enable-input"].setAttribute("aria-pressed", "false");
  screen.readyState = 0; screen.paused = true; screen.srcObject = null; screen.videoWidth = screen.videoHeight = 0;
  screen.getBoundingClientRect = () => ({ left: 20, top: 10, width: 160, height: 160 });
  let capture = null; screen.setPointerCapture = id => { capture = id; };
  screen.hasPointerCapture = id => capture === id; screen.releasePointerCapture = () => { capture = null; };
  screen.requestVideoFrameCallback = f => { frames.set(++next, f); return next; };
  screen.cancelVideoFrameCallback = id => frames.delete(id);
  screen.play = async () => { screen.paused = false; }; screen.pause = () => { screen.paused = true; };
  function render(w = 1600, h = 900, count = 1) {
    screen.readyState = 4; screen.videoWidth = w; screen.videoHeight = h;
    const list = [...frames.values()]; frames.clear(); list.forEach(f => f(1, { width: w, height: h, presentedFrames: count }));
  }
  function animate() { const list = [...rafs.values()]; rafs.clear(); list.forEach(f => f()); }
  win.requestAnimationFrame = f => { rafs.set(++next, f); return next; }; win.cancelAnimationFrame = id => rafs.delete(id);
  win.setTimeout = win.setInterval = (f, ms) => { timers.set(++next, { f, ms }); return next; };
  win.clearTimeout = win.clearInterval = id => timers.delete(id);
  win.location = new URL(options.address ?? "http://127.0.0.1:8010/cdn/assist/"); win.isSecureContext = options.secure ?? true;
  win.self = win; win.top = options.nested ? {} : win; win.crypto = webcrypto;
  win.fetch = async (url, opts) => {
    fetches.push({ url, opts });
    if (options.fetch) return options.fetch(url, opts);
    if (opts.method === "POST") throw Error("fixture route not configured");
    return { status: 200, ok: true, redirected: false, text: async () => JSON.stringify(options.config ?? { signalingUrl: "ws://127.0.0.1:8011/v1/viewer" }) };
  };
  win.WebSocket = class extends Events {
    readyState = 0; bufferedAmount = 0; sent = [];
    constructor(url) { super(); this.url = url; sockets.push(this); }
    open() { this.readyState = 1; this.fire("open"); }
    recv(v) { this.fire("message", { data: typeof v === "string" ? v : JSON.stringify(v) }); }
    send(raw) { if (this.readyState !== 1 || typeof raw !== "string") throw Error(); this.sent.push(JSON.parse(raw)); }
    close() { this.readyState = 3; }
  };
  win.MediaStream = class { constructor(t) { this.tracks = t; } };
  win.RTCRtpReceiver = { getCapabilities: () => ({ codecs: options.codecs ?? [{mimeType: "video/H264"}, { mimeType: "video/VP8" }] }) };
  win.RTCPeerConnection = class extends Events {
    iceGatheringState = "new"; connectionState = "new"; iceConnectionState = "new"; receivers = []; channels = []; applied = [];
    constructor(config) { super(); this.config = config; peers.push(this); }
    addTransceiver(kind, init) {
      const r = { kind, init, setCodecPreferences(codecs) { this.codecs = codecs; } }; this.receivers.push(r); return r;
    }
    createDataChannel(label, config) {
      const d = new Events(); d.label = label; d.config = config; d.sent = []; d.bufferedAmount = 0; d.readyState = "connecting";
      d.open = () => { d.readyState = "open"; d.fire("open"); }; d.close = () => { d.readyState = "closed"; };
      d.send = raw => { if (d.readyState !== "open") throw Error(); d.sent.push(JSON.parse(raw)); }; this.channels.push(d); return d;
    }
    createOffer() { return Promise.resolve({ type: "offer", sdp: "partial offer" }); }
    async setLocalDescription(desc) { this.localDescription = desc; this.iceGatheringState = "gathering"; }
    complete() {
      this.localDescription = { type: "offer", sdp: completeOffer }; this.iceGatheringState = "complete"; this.fire("icegatheringstatechange");
    }
    async setRemoteDescription(desc) {
      this.applied.push(desc); this.track = { kind: "video", muted: false, readyState: "live", stop() { this.readyState = "ended"; } };
      this.fire("track", { track: this.track, transceiver: this.receivers[0] });
    }
    connectICE() { this.connectionState = this.iceConnectionState = "connected"; this.fire("connectionstatechange"); }
    close() { this.connectionState = "closed"; }
  };
  await mount(win, doc, options.fragment ?? fragment);
  return { win, doc, nodes, peers, sockets, screen, fetches, timers, render, animate,
    join: nodes.join, toggle: nodes["enable-input"], leave: nodes.disconnect, status: nodes.status,
    get pc() { return peers[0]; }, get ws() { return sockets[0]; }, get dc() { return peers[0]?.channels[0]; },
    get state() { return nodes.status.dataset.state; }, get reason() { return nodes.status.dataset.reason; },
    press(id, args) { return nodes[id].fire("click", args); },
    expire(ms) { for (const [id, t] of timers) if (t.ms === ms) { timers.delete(id); t.f(); return true; } return false; },
  };
}
export async function join(h) { h.press("join"); await until(() => h.ws); h.ws.open(); h.ws.recv({ type: "waiting" }); }
export async function offer(h) {
  await join(h); h.ws.recv({ type: "approved", iceServers: [] });
  await until(() => h.pc?.iceGatheringState === "gathering"); h.pc.complete(); await until(() => h.ws.sent.some(p => p.type === "offer"));
}
export async function accept(h) {
  await offer(h); h.ws.recv({ type: "answer", sdp: answer, mac: mac("answer", answer) });
  await until(() => h.pc.applied.length === 1); await yieldTurn(); h.pc.connectICE(); h.dc.open();
}
export const ptr = (x, y, mask, id = 1, t = "mouse") => ({ clientX: x, clientY: y, pointerId: id, pointerType: t, isPrimary: true, buttons: mask });
