// Private in-memory fixture: no browser, DOM injection, network, clock sleeps or native input.
import test from "node:test";
import assert from "node:assert/strict";
import { bindScreenInput } from "../../web/hosted-invite/input.mjs";

const virtual = ["left", "right", "wheel-up", "wheel-down", "tab", "enter", "backspace", "escape"];
const armed = { type: "input-mode", enabled: true };
const release = [{ type: "input", kind: "reset" }, { type: "input-mode", enabled: false }];
const key = (code, down) => ({ type: "input", kind: "key", code, down });
const mouse = (button, down, x = 32768, y = 32768) => ({ type: "input", kind: "button", button, down, x, y });
const move = (x, y) => ({ type: "input", kind: "move", x, y });
const wheel = (delta, x = 32768, y = 32768) => ({ type: "input", kind: "wheel", delta, x, y });

function fixture({ extra = true, capture = true, geometry = false } = {}) {
  const packets = [], frames = new Map(), observers = new Set(), nodes = new Map();
  let time = 0, captureId = null, doc;
  class Node {
    handlers = new Map(); attrs = {}; style = {}; disabled = false; hidden = false;
    rect = { left: 0, top: 0, width: 30, height: 30 };
    addEventListener(name, fn) { const list = this.handlers.get(name) ?? []; list.push(fn); this.handlers.set(name, list); }
    setAttribute(name, value) { this.attrs[name] = value; }
    getBoundingClientRect() { return this.rect; }
    focus() { if (doc.focusWorks && doc.activeElement !== this) { doc.activeElement?.fire("blur"); doc.activeElement = this; } }
    fire(name, fields = {}) {
      // The unit fixture models trusted AND untrusted browser observations. Its
      // events are plain records that never reach a real DOM or an OS device.
      const e = { type: name, isTrusted: true, timeStamp: ++time, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; }, ...fields };
      if (name === "pointerdown" && this !== doc) for (const fn of doc.handlers.get(name) ?? []) fn(e);
      for (const fn of this.handlers.get(name) ?? []) fn(e);
      return e;
    }
  }
  doc = new Node(); doc.focused = doc.focusWorks = true; doc.hasFocus = () => doc.focused;
  doc.getElementById = id => nodes.get(id);
  const win = new Node();
  win.requestAnimationFrame = f => { const id = ++time; frames.set(id, f); return id; };
  win.cancelAnimationFrame = id => frames.delete(id);
  win.ResizeObserver = class {
    constructor(fn) { this.fn = fn; }
    observe() { observers.add(this.fn); }
    disconnect() { observers.delete(this.fn); }
  };
  for (const id of ["screen", "enable-input", "other", ...(extra ? ["touch-mode", "touch-pointer", ...virtual.map(n => "virt-" + n)] : [])]) nodes.set(id, new Node());
  const screen = nodes.get("screen"), toggle = nodes.get("enable-input"), marker = nodes.get("touch-pointer");
  screen.tabIndex = -1; screen.videoWidth = 1600; screen.videoHeight = 900;
  screen.rect = { left: 20, top: 10, width: 160, height: 160 }; // actual picture 160x90, top=45
  if (capture) screen.setPointerCapture = id => { captureId = id; };
  screen.hasPointerCapture = id => id === captureId; screen.releasePointerCapture = () => { captureId = null; };
  if (geometry) {
    const stage = new Node(); stage.rect = { ...screen.rect }; nodes.set("stage", stage);
    win.visualViewport = Object.assign(new Node(), { offsetLeft: 0, offsetTop: 0, width: 1000, height: 700 });
  }
  const state = { approved: false, frame: false, channel: false, onSend: null };
  const ctl = bindScreenInput({ screen, toggle, doc, win, onMode() {}, gate: () => state.approved && state.frame && state.channel,
    send(m) { packets.push(m); state.onSend?.(m); return true; } });
  const ptr = (el, type, x, y, more) => el.fire(type, { pointerType: "touch", pointerId: 1, isPrimary: true,
    button: type === "pointermove" ? -1 : 0, buttons: type === "pointerup" ? 0 : 1, clientX: x, clientY: y, ...more });
  return { screen, doc, win, toggle, marker, state, ctl, nodes, take: () => packets.splice(0),
    open: () => Object.assign(state, { approved: true, frame: true, channel: true }),
    arm: more => toggle.fire("click", more),
    select: more => nodes.get("touch-mode").fire("click", more),
    image: (type, x, y, more) => ptr(screen, type, x, y, more),
    control: (n, type, more) => ptr(nodes.get("virt-" + n), type, 10, 10, more),
    tap(n, more) {
      const down = this.control(n, "pointerdown", more);
      const el = nodes.get("virt-" + n); if (!down.defaultPrevented && !el.disabled) el.focus();
      this.control(n, "pointerup", more); el.fire("click", more); return down;
    },
    frame() { const pending = [...frames.values()]; frames.clear(); pending.forEach(fn => fn()); },
    resize() { for (const fn of observers) fn(); },
  };
}
function relative() { const h = fixture(); h.open(); h.select(); h.arm(); assert.deepEqual(h.take(), [armed]); return h; }

test("local selection is not consent; approved + rendered + transport + trusted enable + focus are mandatory", () => {
  const h = fixture(), mode = h.nodes.get("touch-mode");
  assert.equal(mode.attrs["aria-pressed"], "false"); assert.equal(h.marker.hidden, true);
  h.select({ isTrusted: false }); assert.equal(mode.attrs["aria-pressed"], "false");
  h.select(); assert.equal(mode.attrs["aria-pressed"], "true"); assert.equal(h.ctl.enabled, false);
  for (const n of virtual) { assert.equal(h.nodes.get("virt-" + n).disabled, true); h.tap(n); }
  for (const missing of ["approved", "frame", "channel"]) {
    h.open(); h.state[missing] = false; h.arm(); h.image("pointerdown", 70, 90); h.image("pointerup", 70, 90);
    assert.deepEqual(h.take(), []); assert.equal(h.marker.hidden, true);
  }
  h.open(); h.arm({ isTrusted: false }); h.doc.hidden = true; h.arm(); h.doc.hidden = false;
  h.doc.focused = false; h.arm(); h.doc.focused = true; h.doc.focusWorks = false; h.arm();
  assert.deepEqual(h.take(), []); assert.equal(h.ctl.enabled, false);
  h.doc.focusWorks = true; h.arm(); assert.deepEqual(h.take(), [armed]); assert.equal(h.doc.activeElement, h.screen);
  assert.equal(h.marker.hidden, false); assert.equal(h.marker.style.left, "50%"); assert.equal(h.marker.style.top, "50%");
  assert.equal(mode.fire("pointerdown", { isTrusted: true }).defaultPrevented, true);
  h.select(); assert.equal(mode.attrs["aria-pressed"], "false"); assert.equal(h.marker.hidden, true); assert.deepEqual(h.take(), []);
});

test("one-finger tap selects the local cursor, not the contact position; no hold, repeat or compatibility click", () => {
  const h = relative();
  h.image("pointerdown", 29, 50, { timeStamp: 50 }); h.image("pointermove", 31, 52, { timeStamp: 130 }); h.frame();
  assert.deepEqual(h.take(), []);
  h.image("pointerup", 31, 51, { timeStamp: 180 }); h.screen.fire("click");
  assert.deepEqual(h.take(), [mouse("left", true), mouse("left", false)]);
  for (const [sx, sy, ex, ey, ms] of [[20, 44, 20, 45, 20], [30, 46, 30, 44, 30], [41, 55, 41, 55, 301]]) {
    h.image("pointerdown", sx, sy, { timeStamp: 100 }); h.image("pointerup", ex, ey, { timeStamp: 100 + ms }); h.frame();
    assert.deepEqual(h.take(), []);
  }
  h.image("pointerdown", 40, 60, { isTrusted: false }); h.image("pointerup", 40, 60); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 40, 60); h.image("pointerup", 40, 60, { isTrusted: false }); assert.deepEqual(h.take(), []);
  h.ctl.stop(); assert.deepEqual(h.take(), release); h.image("pointerup", 40, 60); assert.deepEqual(h.take(), []);
});

test("relative deltas use the contained image, coalesce, clamp and flush a last sample without a click", () => {
  const h = relative();
  h.image("pointerdown", 40, 60); h.image("pointermove", 48, 63); h.image("pointermove", 64, 78);
  assert.deepEqual(h.take(), []); h.frame(); assert.deepEqual(h.take(), [move(42598, 45875)]);
  assert.ok(Math.abs(parseFloat(h.marker.style.left) - 65) < 1e-9);
  assert.ok(Math.abs(parseFloat(h.marker.style.top) - 61.25) < 1e-9);
  h.image("pointerup", 900, -400); h.frame(); assert.deepEqual(h.take(), [move(65535, 0)]);
  assert.equal(h.marker.style.left, "100%"); assert.equal(h.marker.style.top, "21.875%");
  h.screen.videoWidth = 900; h.screen.videoHeight = 1600; h.resize();
  assert.equal(h.marker.style.left, "78.125%"); assert.equal(h.marker.style.top, "0%"); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 60, 80); h.image("pointermove", 30, 100); h.image("pointerup", 60, 80); h.frame();
  assert.deepEqual(h.take(), [move(65535, 0)]); // out AND back is still a slide
  h.image("pointerdown", 70, 80); h.image("pointerup", 70, 80);
  assert.deepEqual(h.take(), [mouse("left", true, 65535, 0), mouse("left", false, 65535, 0)]);
});

test("more than one touch vetoes tap, pending movement and a toolbar press, including contacts outside the screen", () => {
  const h = relative(), other = h.nodes.get("other");
  const second = { pointerType: "touch", pointerId: 2, isPrimary: false };
  h.image("pointerdown", 70, 75, second); h.image("pointerup", 70, 75, second); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 72, 82); other.fire("pointerdown", second); h.image("pointerup", 72, 82); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 70, 85); h.image("pointermove", 80, 88); h.control("left", "pointerdown", second); h.frame();
  h.control("left", "pointerup", second); h.image("pointerup", 82, 88); assert.deepEqual(h.take(), []);
  h.control("enter", "pointerdown"); other.fire("pointerdown", second); h.control("enter", "pointerup"); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 81, 84); h.image("pointerup", 81, 84); assert.equal(h.take().length, 2); // a fresh primary gesture works
});

test("blur, hide, capture loss, cancel, stop and explicit off clear pending touches/frames and force a separate rearm", () => {
  for (const cancel of [h => h.nodes.get("other").focus(), h => h.win.fire("blur"), h => { h.doc.hidden = true; h.doc.fire("visibilitychange"); },
    h => h.screen.fire("lostpointercapture", { pointerId: 1 }), h => h.screen.fire("pointercancel", { pointerId: 1 }),
    h => h.win.fire("pagehide"), h => h.ctl.stop(), h => h.arm(), h => h.select()]) {
    const h = relative(); h.image("pointerdown", 80, 90); h.image("pointermove", 96, 94); cancel(h);
    assert.equal(h.ctl.enabled, false); assert.equal(h.marker.hidden, true); assert.equal(h.screen.tabIndex, -1);
    assert.equal(h.screen.hasPointerCapture(1), false); assert.equal(h.nodes.get("virt-enter").disabled, true);
    h.frame(); h.image("pointerup", 96, 94); h.control("enter", "pointerup"); h.win.fire("focus");
    assert.deepEqual(h.take(), release); h.ctl.stop(); assert.deepEqual(h.take(), []);
  }
});

// Synchronous geometric visibility is independent of document/page focus.
test("no viewport/stage picture intersection vetoes input and scrolling away releases; coming back does not rearm", () => {
  const h = fixture({ geometry: true }), vp = h.win.visualViewport, stage = h.nodes.get("stage");
  h.open(); h.select(); vp.offsetTop = 300; h.arm(); assert.deepEqual(h.take(), []);
  vp.offsetTop = 0; stage.rect.height = 30; h.arm(); // only the black top bar intersects
  assert.equal(h.marker.hidden, true); assert.deepEqual(h.take(), []);
  stage.rect.height = 160; h.screen.hidden = true; h.arm(); h.screen.hidden = false; assert.deepEqual(h.take(), []);
  h.arm(); assert.deepEqual(h.take(), [armed]); h.control("enter", "pointerdown");
  vp.offsetTop = 500; h.control("enter", "pointerup"); h.screen.fire("keydown", { code: "KeyZ" });
  assert.deepEqual(h.take(), []); vp.fire("scroll"); assert.deepEqual(h.take(), release); assert.equal(h.marker.hidden, true);
  vp.offsetTop = 0; h.win.fire("scroll"); h.screen.fire("keydown", { code: "KeyZ" }); assert.deepEqual(h.take(), []);
  h.arm(); assert.deepEqual(h.take(), [armed]);
});

test("relative selection clamps to zoomed stage and viewport crops, including a crop change before RAF; no automatic movement", () => {
  const h = fixture({ geometry: true }), stage = h.nodes.get("stage"), vp = h.win.visualViewport;
  // The visible image portion is (40,50)..(80,95); the full image still spans (20,45)..(180,135).
  stage.rect = { left: 40, top: 50, width: 90, height: 45 }; vp.width = 80;
  h.open(); h.select(); h.arm(); assert.deepEqual(h.take(), [armed]); assert.equal(h.marker.style.left, "37.5%");
  h.image("pointerdown", 50, 75); h.image("pointermove", -150, 250); h.frame();
  assert.deepEqual(h.take(), [move(8192, 36408)]); // clamp to visible left and bottom
  h.image("pointerup", -150, 250); assert.deepEqual(h.take(), []);
  h.image("pointerdown", 50, 75); h.image("pointermove", 120, -80); vp.width = 60; // before queued sample runs
  h.frame(); assert.deepEqual(h.take(), [move(16384, 3641)]); h.image("pointerup", 120, -80);
  assert.equal(h.marker.style.left, "25%"); assert.equal(h.marker.style.top, "25%");
  vp.fire("scroll"); h.resize(); assert.deepEqual(h.take(), []); // local presentation only
  h.tap("right"); assert.deepEqual(h.take(), [mouse("right", true, 16384, 3641), mouse("right", false, 16384, 3641)]);
  h.select(); h.image("pointermove", 56, 77, { pointerType: "mouse", buttons: 0 }); h.frame(); h.take();
  vp.width = 50; h.tap("left"); assert.deepEqual(h.take(), []); // last absolute point is now offscreen
  h.ctl.stop(); h.take(); vp.width = 0; h.arm(); assert.equal(h.ctl.enabled, false); assert.deepEqual(h.take(), []);
});

test("eight explicit short presses yield only existing key/button down+up or one wheel notch, without changing focus", () => {
  for (const pickRelative of [false, true]) {
    const h = fixture(); h.open(); if (pickRelative) h.select(); h.arm(); h.take();
    for (const n of virtual) {
      assert.equal(h.nodes.get("virt-" + n).disabled, false);
      const down = h.tap(n); assert.equal(down.defaultPrevented, true); assert.equal(h.doc.activeElement, h.screen);
      if (n === "left" || n === "right") assert.deepEqual(h.take(), [mouse(n, true), mouse(n, false)]);
      else if (n.startsWith("wheel")) assert.deepEqual(h.take(), [wheel(n === "wheel-up" ? 120 : -120)]);
      else { const code = n[0].toUpperCase() + n.slice(1); assert.deepEqual(h.take(), [key(code, true), key(code, false)]); }
    }
  }
});

test("virtual controls reject unsolicited click/up, script events, holds, movement, cancel, mismatched contacts and stale authorization", () => {
  const h = relative(), enter = h.nodes.get("virt-enter"), button = (name, more) => h.control("enter", name, more);
  for (const name of ["click", "keydown", "keyup", "input", "paste", "compositionend"]) enter.fire(name, { key: "Enter", data: "text" });
  button("pointerup"); button("pointerdown", { isTrusted: false }); button("pointerup");
  button("pointerdown"); button("pointerup", { isTrusted: false }); button("pointercancel");
  button("pointerdown", { isPrimary: false }); button("pointerup"); button("pointerdown", { button: 2 }); button("pointerup");
  button("pointerdown", { timeStamp: 100 }); button("pointerup", { timeStamp: 401 });
  button("pointerdown"); button("pointermove", { clientX: 20 }); button("pointerup");
  button("pointerdown", { clientX: 29 }); button("pointerup", { clientX: 31 });
  for (const cancel of ["pointercancel", "pointerleave", "lostpointercapture"]) { button("pointerdown"); button(cancel); button("pointerup"); }
  button("pointerdown"); button("pointerup", { pointerId: 9 }); h.control("backspace", "pointerup"); button("pointercancel");
  button("pointerdown"); h.state.frame = false; button("pointerup"); h.state.frame = true;
  button("pointerdown"); h.doc.hidden = true; button("pointerup"); h.doc.hidden = false;
  button("pointerdown"); h.doc.focused = false; button("pointerup"); h.doc.focused = true;
  button("pointerdown"); h.doc.activeElement = enter; button("pointerup"); h.doc.activeElement = h.screen;
  h.state.approved = false; button("pointerdown"); h.state.approved = true; button("pointerup");
  assert.deepEqual(h.take(), []); button("pointerdown"); h.ctl.stop(); button("pointerup"); assert.deepEqual(h.take(), release);
});

test("a gate closing between pulse halves fails closed; trusted Shift+Escape stays a local release even with a virtual key", () => {
  const h = relative();
  h.state.onSend = m => { if (m.kind === "key" && m.down) h.state.channel = false; };
  h.tap("enter"); assert.deepEqual(h.take(), [key("Enter", true), ...release]); assert.equal(h.ctl.enabled, false);
  h.state.onSend = null; h.open(); h.arm(); h.take();
  h.screen.fire("keydown", { code: "Tab" }); h.tap("tab"); h.screen.fire("keyup", { code: "Tab" });
  assert.deepEqual(h.take(), [key("Tab", true), key("Tab", false)]);
  h.screen.fire("keydown", { code: "ShiftLeft" }); h.tap("escape"); assert.deepEqual(h.take(), [key("ShiftLeft", true), ...release]);
  assert.equal(h.ctl.enabled, false); assert.equal(h.doc.activeElement, h.toggle);
});

test("default touch is absolute; physical mouse chording, keyboard and hover stay unchanged even with relative preference or no extra DOM", () => {
  for (const extra of [false, true]) {
    const h = fixture({ extra }); h.open(); h.arm(); h.take();
    h.image("pointerdown", 20, 45); assert.deepEqual(h.take(), [mouse("left", true, 0, 0)]);
    h.image("pointerup", 20, 45); assert.deepEqual(h.take(), [mouse("left", false, 0, 0)]);
    if (extra) { h.select(); assert.equal(h.marker.style.left, "0%"); }
    const physical = (name, x, y, buttons) => h.image(name, x, y, { pointerType: "mouse", buttons });
    physical("pointerdown", 100, 90, 1); physical("pointermove", 180, 135, 3);
    if (extra) { h.control("right", "pointerdown", { pointerId: 9 }); h.control("right", "pointerup", { pointerId: 9 }); }
    physical("pointermove", 400, 170, 2); physical("pointerup", 400, 170, 0);
    assert.deepEqual(h.take(), [mouse("left", true), mouse("right", true, 65535, 65535), mouse("left", false, 65535, 65535), mouse("right", false, 65535, 65535)]);
    physical("pointermove", 140, 90, 0); h.frame(); assert.deepEqual(h.take(), [move(49151, 32768)]);
    if (extra) { h.tap("left"); assert.deepEqual(h.take(), [mouse("left", true, 49151, 32768), mouse("left", false, 49151, 32768)]); }
    h.screen.fire("keydown", { code: "KeyQ", isTrusted: false }); h.screen.fire("keydown", { code: "KeyQ", isComposing: true });
    h.screen.fire("keydown", { code: "KeyQ" }); h.screen.fire("keydown", { code: "KeyQ", repeat: true }); h.screen.fire("keyup", { code: "KeyQ" });
    assert.deepEqual(h.take(), [key("KeyQ", true), key("KeyQ", false)]);
  }
  const unsupported = fixture({ capture: false }); unsupported.open(); unsupported.arm(); unsupported.take();
  unsupported.select(); assert.equal(unsupported.nodes.get("touch-mode").disabled, true); assert.equal(unsupported.nodes.get("virt-left").disabled, true);
  unsupported.screen.fire("keydown", { code: "KeyQ" }); unsupported.screen.fire("keyup", { code: "KeyQ" });
  assert.deepEqual(unsupported.take(), [key("KeyQ", true), key("KeyQ", false)]);
});
