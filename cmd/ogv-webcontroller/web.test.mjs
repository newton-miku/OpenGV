// node --test cmd/ogv-webcontroller/web.test.mjs
// Exercise the actual page module with an in-memory DOM, clock, transport and decoder.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { mount } from "./web/app.js";

const html = readFileSync(new URL("./web/index.html", import.meta.url), "utf8");
const keyframe = Uint8Array.of(1, 0, 0, 1, 0x67, 0x42, 0xe0, 30, 0, 0, 1, 0x68, 1, 0, 0, 1, 0x65, 1).buffer;
const flush = () => new Promise(resolve => setImmediate(resolve));

function target() {
  const handlers = new Map();
  return {
    addEventListener(name, fn) {
      if (!handlers.has(name)) handlers.set(name, []);
      handlers.get(name).push(fn);
    },
    fire(name, fields = {}) {
      for (const fn of handlers.get(name) || []) fn({ isTrusted: true, preventDefault() {}, ...fields });
    },
  };
}

async function page() {
  const doc = { ...target(), hidden: false, fullscreenEnabled: true, fullscreenElement: null };
  const nodes = new Map();
  for (const [, id] of html.matchAll(/\bid="([^"]+)"/g)) {
    nodes.set(id, {
      ...target(), dataset: {}, classList: { toggle() {} }, value: "",
      setAttribute(k, v) { this[k] = v; }, focus() { doc.activeElement = this; },
    });
  }
  const $ = doc.getElementById = id => nodes.get(id);
  const canvas = $("screen"), full = $("fullscreen"), input = $("enable-input");
  const events = [], intervals = new Set(), timeouts = new Set(), moves = new Set();
  let now = 0, socket, decoder;
  const win = {
    ...target(), isSecureContext: true, history: { replaceState() {} },
    location: { protocol: "http:", hostname: "127.0.0.1", origin: "http://127.0.0.1", hash: "#token=" + "x".repeat(43) },
    fetch: async () => ({ ok: true, json: async () => ({ host: "" }) }),
    performance: { now: () => now },
    setTimeout(fn) { timeouts.add(fn); return fn; }, clearTimeout(fn) { timeouts.delete(fn); },
    setInterval(fn) { intervals.add(fn); return fn; }, clearInterval(fn) { intervals.delete(fn); },
    requestAnimationFrame(fn) { moves.add(fn); return fn; }, cancelAnimationFrame(fn) { moves.delete(fn); },
    WebSocket: class {
      static OPEN = 1;
      constructor() { socket = this; this.readyState = 1; this.bufferedAmount = 0; }
      send(data) {
        const msg = JSON.parse(data);
        events.push(msg.type === "input-mode" ? (msg.enabled ? "on" : "off") : msg.kind || msg.type);
      }
      close() { this.readyState = 3; }
    },
    EncodedVideoChunk: class {},
    VideoDecoder: class {
      static async isConfigSupported() { return { supported: true }; }
      constructor(init) { decoder = init; }
      configure() {} decode() {} close() {}
    },
  };
  function change(element) { doc.fullscreenElement = element; doc.fire("fullscreenchange"); }
  Object.assign(canvas, {
    getContext: () => ({ drawImage() {} }),
    getBoundingClientRect: () => ({ left: 0, top: 0, width: 320, height: 180 }),
    setPointerCapture(id) { this.pointer = id; }, hasPointerCapture(id) { return this.pointer === id; },
    releasePointerCapture() { this.pointer = null; },
    async requestFullscreen() { events.push("enter"); change(this); },
  });
  doc.exitFullscreen = async () => { events.push("exit"); change(null); };
  await mount(win, doc);
  function connect(states = ["waiting", "connected"]) {
    $("host").value = "127.0.0.1"; $("password").value = "synthetic";
    $("connection-form").fire("submit"); socket.onopen();
    for (const state of states) {
      socket.onmessage({ data: JSON.stringify({ type: "state", state, fps: 120 }) });
    }
    return socket;
  }
  async function start() {
    socket.onmessage({ data: keyframe });
    await flush();
    draw();
  }
  function draw(n = 1) {
    for (let i = 0; i < n; i++) decoder.output({ displayWidth: 1280, displayHeight: 720, close() {} });
  }
  function tick(ms, runTimers = true) {
    now += ms;
    if (runTimers) for (const fn of [...intervals]) fn();
  }
  return { $, win, doc, canvas, full, input, events, intervals, timeouts, moves, connect, start, draw, tick, change };
}

test("neither early video nor a connected state without approval unlocks viewing or control", async () => {
  for (const states of [["waiting"], ["connected"]]) {
    const { $, full, input, events, connect } = await page();
    const ws = connect(states);
    if (states[0] === "waiting") ws.onmessage({ data: keyframe });
    assert.equal($("status").dataset.state, "error");
    full.fire("click"); input.fire("click");
    assert.deepEqual(events, ["connect", "disconnect"]);
    assert.equal($("screen").dataset.ready, "false");
  }
});

test("no fullscreen or control until the first draw; measured FPS is not negotiation or packet count", async () => {
  const { $, full, input, connect, start, draw, tick, events } = await page();
  assert.equal(full.disabled, true);
  connect();
  assert.equal($("fps").textContent, "120 FPS");
  assert.equal($("draw-fps").textContent, "—");
  full.fire("click"); input.fire("click");
  assert.deepEqual(events, ["connect", "keyframe"]);
  await start();
  assert.equal($("resolution").textContent, "1280 × 720");
  assert.equal($("draw-fps").textContent, "—");
  assert.equal(full.disabled, false);
  assert.equal(input["aria-pressed"], "false");
  input.fire("click", { isTrusted: false }); full.fire("click", { isTrusted: false });
  assert.deepEqual(events, ["connect", "keyframe"]);
  draw(30); tick(1500);
  assert.equal($("draw-fps").textContent, "20.0 FPS");
  tick(1000);
  assert.equal($("draw-fps").textContent, "0.0 FPS");
  assert.equal($("fps").textContent, "120 FPS");
});

test("release pointer, queued movement and keys before entry; Esc and click exit stay read-only", async () => {
  const { $, canvas, full, input, doc, events, moves, connect, start, change } = await page();
  connect(); await start();
  full.fire("click", { isTrusted: false });
  input.fire("click");
  const pointer = { pointerId: 3, clientX: 80, clientY: 80, isPrimary: true, buttons: 1 };
  canvas.fire("keydown", { code: "KeyA" });
  canvas.fire("pointerdown", pointer); canvas.fire("pointermove", pointer);
  assert.equal(moves.size, 1);
  full.fire("click");
  assert.deepEqual(events, ["connect", "keyframe", "on", "key", "button", "reset", "off", "enter"]);
  assert.equal(moves.size, 0);
  assert.equal(canvas.pointer, null);
  assert.equal(canvas.tabIndex, -1);
  assert.equal(doc.fullscreenElement, canvas);
  assert.equal(full["aria-pressed"], "true");
  assert.equal(input.disabled, true);
  input.fire("click"); canvas.fire("keydown", { code: "Escape" }); canvas.fire("pointerdown", pointer);
  change(null); // Browser-handled Esc, no global keyboard listener.
  assert.equal(events.at(-1), "enter");
  assert.equal(input["aria-pressed"], "false");
  assert.equal(input.disabled, false);
  assert.match($("input-note").textContent, /开启键鼠/);
  full.fire("click"); canvas.fire("click");
  assert.deepEqual(events.slice(-2), ["enter", "exit"]);
  assert.equal(full["aria-pressed"], "false");
  input.fire("click");
  assert.equal(events.at(-1), "on");
  canvas.fire("keydown", { code: "Escape", shiftKey: true });
  assert.deepEqual(events.slice(-2), ["reset", "off"]);
});

test("letterboxed touch drags belong only to the captured pointer and recover from a missing up", async () => {
  const { canvas, input, connect, start, events, moves } = await page();
  connect(); await start(); input.fire("click");
  canvas.getBoundingClientRect = () => ({ left: 0, top: 0, width: 667, height: 221 });
  const touch = { pointerId: 3, isPrimary: true, buttons: 1, clientX: 320, clientY: 100 };
  canvas.fire("pointerdown", { ...touch, clientX: 10 }); // side bar
  assert.equal(events.at(-1), "on");
  canvas.fire("pointerdown", touch); canvas.fire("pointermove", touch);
  canvas.fire("pointercancel", { pointerId: 4, isPrimary: false });
  assert.equal(canvas.pointer, 3);
  assert.equal(moves.size, 1);
  canvas.fire("pointermove", { ...touch, clientX: -10, buttons: 0 });
  assert.equal(canvas.pointer, null);
  assert.equal(moves.size, 0);
  canvas.fire("pointerdown", { ...touch, pointerId: 5 });
  canvas.fire("pointercancel", { pointerId: 5 });
  assert.deepEqual(events.slice(3), ["button", "button", "button", "reset"]);
});

test("a silently refused pointer capture must not start a remote drag", async () => {
  const { canvas, input, connect, start, events } = await page();
  connect(); await start(); input.fire("click");
  canvas.setPointerCapture = () => {};
  canvas.fire("pointerdown", { pointerId: 1, isPrimary: true, buttons: 1, clientX: 80, clientY: 80 });
  assert.deepEqual(events, ["connect", "keyframe", "on"]);
});

test("a pointer disappearing during release cannot prevent reset and mode-off", async () => {
  const { canvas, full, input, connect, start, events } = await page();
  connect(); await start();
  input.fire("click");
  canvas.fire("pointerdown", { pointerId: 1, clientX: 80, clientY: 80, isPrimary: true, buttons: 1 });
  canvas.releasePointerCapture = () => { throw Error("pointer gone"); };
  full.fire("click");
  assert.deepEqual(events.slice(-4), ["button", "reset", "off", "enter"]);
  assert.equal(input["aria-pressed"], "false");
});

test("missing methods or disabled fullscreen do not affect windowed viewing", async () => {
  for (const missing of ["requestFullscreen", "exitFullscreen", "fullscreenEnabled"]) {
    const { doc, canvas, full, input, events, connect, start } = await page();
    if (missing === "fullscreenEnabled") doc.fullscreenEnabled = false;
    else delete (missing === "exitFullscreen" ? doc : canvas)[missing];
    connect(); await start();
    assert.equal(full.disabled, true);
    assert.match(full.textContent, /不可用/);
    assert.equal(input.disabled, false);
    full.fire("click");
    assert.deepEqual(events, ["connect", "keyframe"]);
  }
});

test("refused fullscreen never fakes success or restores control", async () => {
  const { $, canvas, full, input, events, connect, start } = await page();
  connect(); await start();
  canvas.requestFullscreen = async () => { throw Error("not for display"); };
  input.fire("click"); full.fire("click"); await flush();
  assert.deepEqual(events.slice(-3), ["on", "reset", "off"]);
  assert.equal(full["aria-pressed"], "false");
  assert.equal(full.disabled, false);
  assert.equal(input["aria-pressed"], "false");
  assert.match($("input-note").textContent, /全屏不可用.*开启键鼠/);
  assert.doesNotMatch($("input-note").textContent, /not for display/);
});

test("event-only fullscreen waits for the browser, including a failed exit", async () => {
  const { canvas, doc, full, input, change, connect, start, timeouts } = await page();
  connect(); await start();
  canvas.requestFullscreen = () => {};
  doc.exitFullscreen = () => {};
  full.fire("click"); await flush();
  assert.equal(input.disabled, true);
  change(canvas);
  assert.equal(full["aria-pressed"], "true");
  canvas.fire("click"); await flush();
  assert.equal(full.disabled, true);
  canvas.fire("fullscreenerror");
  assert.equal(input.disabled, true);
  assert.equal(full.disabled, false);
  change(null);
  assert.equal(input.disabled, false);
  assert.equal(timeouts.size, 0);
});

test("a late fullscreenerror after a rejected promise cannot cancel a new pending request", async () => {
  const { canvas, full, input, change, connect, start } = await page();
  connect(); await start();
  canvas.requestFullscreen = async () => { throw Error(); };
  full.fire("click"); await flush();
  canvas.requestFullscreen = () => new Promise(() => {});
  full.fire("click"); canvas.fire("fullscreenerror"); input.fire("click");
  assert.equal(input["aria-pressed"], "false");
  change(canvas);
  assert.equal(full["aria-pressed"], "true");
});

test("exit rejection keeps input locked until browser exit; duplicate events do not undo manual recovery", async () => {
  const { doc, canvas, full, input, change, connect, start } = await page();
  connect(); await start();
  full.fire("click");
  doc.exitFullscreen = () => { throw Error(); };
  canvas.fire("click"); await flush();
  assert.equal(full["aria-pressed"], "true");
  assert.equal(input.disabled, true);
  input.fire("click");
  assert.equal(input["aria-pressed"], "false");
  change(null);
  assert.equal(input.disabled, false);
  doc.exitFullscreen = async () => { doc.fullscreenElement = null; };
  full.fire("click"); canvas.fire("click"); await flush();
  input.fire("click");
  change(null); // The exit promise resolved before fullscreenchange.
  assert.equal(input["aria-pressed"], "true");
});

test("an exit can start before the browser reports entry; only the exit unlocks the window", async () => {
  for (const late of ["event", "promise", "neither"]) {
    const { win, doc, canvas, full, input, events, timeouts, change, connect, start, draw } = await page();
    connect(); await start();
    let entered, exited;
    canvas.requestFullscreen = () => new Promise(resolve => { entered = resolve; });
    doc.exitFullscreen = () => new Promise(resolve => { events.push("exit"); exited = resolve; });
    full.fire("click");
    doc.fullscreenElement = canvas; // Already applied, but no notification yet.
    win.fire("blur"); win.fire("focus"); draw();
    if (late === "event") doc.fire("fullscreenchange");
    if (late === "promise") { entered(); await flush(); }
    canvas.fire("click"); input.fire("click");
    assert.deepEqual(events.slice(2), ["exit"], late);
    assert.equal(input.disabled, true);
    change(null);
    assert.equal(timeouts.size, 0, late);
    assert.equal(input.disabled, false);
    input.fire("click"); entered(); exited(); await flush();
    assert.deepEqual(events.slice(2), ["exit", "on"], late);
  }
});

test("input observing a cancelled entry before fullscreenchange releases keys and drops that event", async () => {
  const { win, doc, canvas, full, input, events, connect, start, draw, change } = await page();
  connect(); await start();
  canvas.requestFullscreen = () => new Promise(() => {});
  full.fire("click"); win.fire("blur"); win.fire("focus"); draw();
  input.fire("click"); canvas.fire("keydown", { code: "KeyA" });
  doc.fullscreenElement = canvas;
  canvas.fire("keydown", { code: "KeyB" });
  change(null); // By the time notifications arrive the window is back.
  canvas.fire("keyup", { code: "KeyA" });
  assert.deepEqual(events.slice(2), ["on", "key", "reset", "off", "exit"]);
  assert.equal(input["aria-pressed"], "false");
});

test("an unresponsive API cannot lock the window; a late change exits without touching foreign elements", async () => {
  const { $, canvas, doc, full, input, change, connect, start, timeouts, events } = await page();
  connect(); await start();
  canvas.requestFullscreen = () => new Promise(() => {});
  full.fire("click");
  assert.equal(input.disabled, true);
  for (const timeout of [...timeouts]) timeout();
  assert.equal(input.disabled, false);
  assert.equal(full["aria-pressed"], "false");
  input.fire("click");
  change(canvas);
  assert.equal(doc.fullscreenElement, null);
  assert.deepEqual(events.slice(-4), ["on", "reset", "off", "exit"]);
  change($("stage"));
  assert.equal(doc.fullscreenElement, $("stage"));
  assert.equal(input.disabled, true);
});

test("losing the connection during release cancels fullscreen and video retry", async () => {
  for (const reason of ["entry", "wait"]) {
    const { $, full, input, events, connect, start, intervals } = await page();
    const ws = connect(); await start();
    input.fire("click");
    ws.readyState = 3;
    if (reason === "entry") full.fire("click");
    else ws.onmessage({ data: new ArrayBuffer(0) });
    assert.equal(input["aria-pressed"], "false");
    assert.equal(full.disabled, true);
    assert.equal(events.includes("enter"), false);
    assert.equal(intervals.size, 0);
    assert.equal($("stream-health").textContent, "无视频流");
  }
});

test("a closing socket blocks fullscreen and late frames before the close event", async () => {
  for (const trigger of ["entry", "draw", "meter", "input"]) {
    const { $, doc, input, full, events, connect, start, draw, tick, intervals } = await page();
    const ws = connect(); await start();
    const lateClose = ws.onclose;
    draw(10); tick(1000);
    if (trigger === "draw" || trigger === "meter") full.fire("click");
    ws.readyState = 2;
    if (trigger === "entry") full.fire("click");
    if (trigger === "input") input.fire("click");
    if (trigger === "draw") draw();
    if (trigger === "meter") tick(1000);
    assert.equal(doc.fullscreenElement, null, trigger);
    assert.equal(events.includes("on"), false);
    assert.equal(full.disabled, true);
    assert.equal(input.disabled, true);
    assert.equal(intervals.size, 0);
    assert.equal($("screen").dataset.frames, "0");
    assert.equal($("draw-fps").textContent, "—");
    connect(); lateClose(); await start();
    assert.equal(full.disabled, false);
  }
});

test("a failed canvas focus must not grant even a temporary input mode", async () => {
  const { canvas, input, events, connect, start } = await page();
  connect(); await start();
  canvas.focus = () => {};
  input.fire("click");
  assert.deepEqual(events.slice(2), []);
  assert.equal(canvas.tabIndex, -1);
  assert.equal(input["aria-pressed"], "false");
});

test("actual document focus gates queued moves and fresh frames before window blur arrives", async () => {
  const { doc, canvas, full, input, events, moves, connect, start, draw } = await page();
  doc.hasFocus = () => true;
  connect(); await start(); input.fire("click");
  const pointer = { pointerId: 1, isPrimary: true, buttons: 1, clientX: 80, clientY: 80 };
  canvas.fire("pointerdown", pointer); canvas.fire("pointermove", pointer);
  doc.hasFocus = () => false; // activeElement is still the canvas.
  for (const fn of moves) fn();
  assert.deepEqual(events.slice(2), ["on", "button", "reset", "off"]);
  assert.equal(canvas.pointer, null);
  draw(); doc.hasFocus = () => true;
  input.fire("click");
  assert.equal(input.disabled, true);
  assert.equal(full.disabled, true);
  draw();
  assert.equal(input.disabled, false);
  assert.equal(input["aria-pressed"], "false");
});

test("losing focus mid-drag releases keys, capture and queued movement without auto-resuming", async () => {
  const { win, canvas, input, moves, connect, start, draw, events } = await page();
  connect(); await start(); input.fire("click");
  const pointer = { pointerId: 1, isPrimary: true, buttons: 1, clientX: 80, clientY: 80 };
  canvas.fire("keydown", { code: "ShiftLeft" });
  canvas.fire("pointerdown", pointer); canvas.fire("pointermove", pointer);
  win.fire("blur"); draw(); win.fire("focus");
  assert.equal(input.disabled, true);
  assert.equal(moves.size, 0);
  assert.equal(canvas.pointer, null);
  draw(); canvas.fire("pointerup", pointer); canvas.fire("keyup", { code: "ShiftLeft" });
  assert.deepEqual(events.slice(2), ["on", "key", "button", "reset", "off"]);
  assert.equal(input["aria-pressed"], "false");
});

test("stale frames cannot keep input on even when the next draw beats a delayed sampling timer", async () => {
  const { $, canvas, input, events, connect, start, draw, tick } = await page();
  connect(); await start();
  draw(12); tick(1000);
  input.fire("click");
  tick(5100, false);
  canvas.fire("keydown", { code: "KeyA" });
  assert.equal(input["aria-pressed"], "false"); // do not wait for a timer or another frame to release
  draw();
  assert.deepEqual(events.slice(2), ["on", "reset", "off"]);
  assert.equal(input["aria-pressed"], "false");
  assert.equal($("draw-fps").textContent, "—");
  draw(8); tick(1000);
  assert.equal($("draw-fps").textContent, "8.0 FPS");
});

test("an async exit settling at the stale deadline retires FPS without retrying a refused exit", async () => {
  for (const refused of [false, true]) {
    const { $, doc, canvas, full, input, events, intervals, connect, start, draw, tick } = await page();
    connect(); await start(); draw(10); tick(1000);
    full.fire("click"); await flush();
    doc.exitFullscreen = async () => {
      events.push("exit"); await flush();
      if (refused) throw Error();
      doc.fullscreenElement = null;
    };
    canvas.fire("click");
    tick(4000, false); await flush(); // Exit completes before the next meter callback.
    assert.deepEqual(events.slice(2), ["enter", "exit"]);
    assert.equal($("draw-fps").textContent, "—");
    assert.equal($("stream-health").textContent, "等待新帧");
    assert.equal(intervals.size, 0);
    assert.equal(input.disabled, true);
    draw();
    assert.equal(input.disabled, refused);
    assert.equal(input["aria-pressed"], "false");
  }
});

test("missing browser exit event is reconciled with actual fullscreen state", async () => {
  const { doc, full, input, connect, start, tick } = await page();
  connect(); await start();
  full.fire("click"); await flush();
  doc.fullscreenElement = null;
  tick(1000);
  assert.equal(full["aria-pressed"], "false");
  assert.equal(input.disabled, false);
  assert.equal(input["aria-pressed"], "false");
});

for (const reason of ["blur", "hidden", "stall", "wait", "disconnect", "pagehide"]) {
  test(`${reason} exits fullscreen and invalidates the sample until fresh video`, async () => {
    const { $, win, doc, full, input, connect, start, draw, tick, events, intervals } = await page();
    const ws = connect(); await start();
    draw(20); tick(1000); full.fire("click");
    if (reason === "blur") win.fire("blur");
    if (reason === "hidden") { doc.hidden = true; doc.fire("visibilitychange"); }
    if (reason === "stall") tick(5000);
    if (reason === "wait") ws.onmessage({ data: new ArrayBuffer(0) });
    if (reason === "disconnect") ws.onclose();
    if (reason === "pagehide") win.fire("pagehide");
    assert.equal(doc.fullscreenElement, null);
    const expected = reason === "pagehide" ? ["enter", "disconnect", "exit"] : ["enter", "exit"];
    if (reason === "wait") expected.push("keyframe");
    assert.deepEqual(events.slice(2), expected);
    assert.equal($("draw-fps").textContent, "—");
    assert.equal(full.disabled, true);
    assert.equal(input.disabled, true);
    if (reason === "disconnect" || reason === "pagehide") {
      assert.equal(intervals.size, 0);
      assert.equal($("fps").textContent, "—");
      assert.equal($("resolution").textContent, "—");
      assert.equal($("screen").dataset.frames, "0");
      connect();
    }
    if (reason === "blur" || reason === "hidden") {
      draw(5); tick(2000);
      doc.hidden = false; doc.fire("visibilitychange"); win.fire("focus");
      assert.equal(full.disabled, true);
    }
    await start();
    assert.equal(full.disabled, false);
    assert.equal(input["aria-pressed"], "false");
    assert.equal($("draw-fps").textContent, "—");
    draw(4); tick(1000);
    assert.equal($("draw-fps").textContent, "4.0 FPS");
  });
}

test("pending entry is gated; completion after blur or disconnect must exit even after new video", async () => {
  for (const reason of ["blur", "disconnect"]) {
    const { win, doc, canvas, full, input, events, connect, start } = await page();
    const ws = connect(); await start();
    let finish;
    canvas.requestFullscreen = () => new Promise(resolve => {
      events.push("request");
      finish = () => { doc.fullscreenElement = canvas; resolve(); };
    });
    input.fire("click"); full.fire("click"); full.fire("click"); input.fire("click");
    assert.equal(input.disabled, true);
    assert.deepEqual(events.slice(2), ["on", "reset", "off", "request"]);
    if (reason === "blur") { win.fire("blur"); win.fire("focus"); }
    else { ws.onclose(); connect(); }
    await start();
    finish(); await flush();
    assert.equal(doc.fullscreenElement, null);
    assert.equal(events.at(-1), "exit");
    assert.equal(input["aria-pressed"], "false");
    assert.equal(full.disabled, false);
  }
});
