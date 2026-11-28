// Focused human input only. Geometry, physical codes and event shapes are
// derived from the project's local controller; no launcher or native API is used.
// The screen content box has no border/padding. CSS object-fit: contain and
// centered object-position are part of this contract (not the stage size).
const AXIS_MAX = 65535;
const clamp = n => Math.max(0, Math.min(AXIS_MAX, n));
function containedSize(rect, width, height) {
  if (![rect.left, rect.top, rect.width, rect.height, width, height].every(Number.isFinite) ||
      Math.min(rect.width, rect.height, width, height) <= 0) return null;
  const scale = Math.min(rect.width / width, rect.height / height);
  return { w: width * scale, h: height * scale };
}
export function screenPoint(rect, width, height, clientX, clientY, captured = false) {
  const size = containedSize(rect, width, height);
  if (!size || !Number.isFinite(clientX) || !Number.isFinite(clientY)) return null;
  const { w, h } = size;
  const x = (clientX - rect.left - (rect.width - w) / 2) / w;
  const y = (clientY - rect.top - (rect.height - h) / 2) / h;
  if (!captured && (x < 0 || x > 1 || y < 0 || y > 1)) return null;
  return { x: Math.round(clamp(x * AXIS_MAX)), y: Math.round(clamp(y * AXIS_MAX)) };
}

export function wheelStep(remainder, deltaY, mode) {
  if (!Number.isFinite(deltaY) || !deltaY || ![0, 1, 2].includes(mode)) return { remainder, delta: 0 };
  // Accumulate high-resolution trackpad deltas; Windows uses positive for up.
  const distance = -deltaY * (mode === 1 ? 40 : mode === 2 ? 120 : 1.2);
  const total = distance + (Math.sign(distance) === Math.sign(remainder) ? remainder : 0);
  const steps = Math.max(-3, Math.min(3, Math.trunc(total / 120)));
  return { remainder: total % 120, delta: steps * 120 || 0 };
}

const namedCodes = new Set([
  "Enter", "NumpadEnter", "Escape", "Backspace", "Tab", "Space", "Minus", "Equal", "BracketLeft", "BracketRight",
  "Backslash", "IntlBackslash", "Semicolon", "Quote", "Backquote", "Comma", "Period", "Slash", "CapsLock", "ScrollLock",
  "PrintScreen", "Pause", "Insert", "Delete", "Home", "End", "PageUp", "PageDown", "ArrowLeft", "ArrowUp", "ArrowRight",
  "ArrowDown", "NumLock", "NumpadDivide", "NumpadMultiply", "NumpadSubtract", "NumpadAdd", "NumpadDecimal", "ControlLeft",
  "ControlRight", "ShiftLeft", "ShiftRight", "AltLeft", "AltRight", "MetaLeft", "MetaRight", "ContextMenu",
]);
export function allowedCode(code) {
  return typeof code === "string" && (/^(?:Key[A-Z]|Digit[0-9]|F(?:[1-9]|1[0-2])|Numpad[0-9])$/.test(code) || namedCodes.has(code));
}
// A tap must end promptly without a slide (allow a little contact jitter).
const TAP_SLOP = 6, TAP_MS = 300;
const stamp = e => Number.isFinite(e.timeStamp) ? e.timeStamp : Date.now();
const contact = e => ({ id: e.pointerId, x: e.clientX, y: e.clientY, at: stamp(e), moved: false, cancelled: false });
const exceedsSlop = (c, e) => Math.hypot(e.clientX - c.x, e.clientY - c.y) > TAP_SLOP;
function shortTap(c, e) {
  const elapsed = stamp(e) - c.at;
  return !c.cancelled && !c.moved && !exceedsSlop(c, e) && elapsed >= 0 && elapsed <= TAP_MS;
}
// Only the focused screen and explicit momentary buttons can originate input.
// Document/window listeners only cancel gestures or update local presentation.
export function bindScreenInput({ screen, toggle, gate, send, onMode, doc, win }) {
  let enabled = false, pointer = null, held = 0, move = null, raf = null, wheel = 0;
  const keys = new Set();
  const buttons = [["left", 1], ["right", 2], ["middle", 4]];
  const byId = id => doc.getElementById?.(id);
  const touchMode = byId("touch-mode"), marker = byId("touch-pointer"), stage = byId("stage");
  const captureOK = typeof screen.setPointerCapture === "function";
  const controls = [
    ["virt-left", "button", "left"], ["virt-right", "button", "right"],
    ["virt-wheel-up", "wheel", 120], ["virt-wheel-down", "wheel", -120],
    ["virt-tab", "key", "Tab"], ["virt-enter", "key", "Enter"],
    ["virt-backspace", "key", "Backspace"], ["virt-escape", "key", "Escape"],
  ].map(([id, kind, value]) => [byId(id), kind, value]).filter(([el]) => el);
  let relative = false, finger = null, press = null;
  // Local selected point, not a readback of the native cursor. Preserve
  // sub-pixel movement between samples; round only for the wire format.
  let cursor = { x: AXIS_MAX / 2, y: AXIS_MAX / 2 };
  const selected = () => ({ x: Math.round(cursor.x), y: Math.round(cursor.y) });
  // Visible *picture*, excluding letterbox, scroll-container crop and browser
  // viewport. Do not dispatch blind input just because a decoded frame exists.
  function picture() {
    if (screen.hidden) return null;
    const rect = screen.getBoundingClientRect(), size = containedSize(rect, screen.videoWidth, screen.videoHeight);
    if (!size) return null;
    const { w, h } = size;
    const x0 = rect.left + (rect.width - w) / 2, y0 = rect.top + (rect.height - h) / 2;
    let l = x0, r = x0 + w, t = y0, b = y0 + h;
    function clip(x, y, width, height) {
      l = Math.max(l, x); r = Math.min(r, x + width); t = Math.max(t, y); b = Math.min(b, y + height);
    }
    if (stage?.getBoundingClientRect) {
      const box = stage.getBoundingClientRect();
      clip(box.left + (stage.clientLeft ?? 0), box.top + (stage.clientTop ?? 0),
        stage.clientWidth ?? box.width, stage.clientHeight ?? box.height);
    }
    const vp = win.visualViewport;
    if (vp) clip(vp.offsetLeft, vp.offsetTop, vp.width, vp.height);
    else if (Number.isFinite(win.innerWidth) && Number.isFinite(win.innerHeight)) clip(0, 0, win.innerWidth, win.innerHeight);
    if (!(l < r && t < b)) return null;
    return { rect, w, h, loX: (l - x0) / w * AXIS_MAX, hiX: (r - x0) / w * AXIS_MAX,
      loY: (t - y0) / h * AXIS_MAX, hiY: (b - y0) / h * AXIS_MAX };
  }
  const within = (p, g) => ({ x: Math.min(g.hiX, Math.max(g.loX, p.x)), y: Math.min(g.hiY, Math.max(g.loY, p.y)) });
  const focused = () => gate() && !doc.hidden && doc.hasFocus() && doc.activeElement === screen;
  const ready = () => focused() && picture() !== null;
  const active = () => enabled && ready();
  const input = (kind, fields) => active() && send({ type: "input", kind, ...fields });
  function paintCursor() {
    if (!marker) return;
    const size = relative && enabled && focused() && picture();
    if (!size) { marker.hidden = true; return; }
    const { rect } = size; cursor = within(cursor, size);
    const percent = (axis, image, box) => (((box - image) / 2 + image * axis / AXIS_MAX) / box * 100) + "%";
    marker.style.left = percent(cursor.x, size.w, rect.width);
    marker.style.top = percent(cursor.y, size.h, rect.height);
    marker.hidden = false;
  }
  const observer = marker && typeof win.ResizeObserver === "function" ? new win.ResizeObserver(layoutChanged) : null;
  function updateControls() {
    if (touchMode) {
      touchMode.disabled = !captureOK || !marker?.style;
      touchMode.setAttribute("aria-pressed", String(relative));
      touchMode.title = relative ? "当前为相对触控板，点按恢复绝对定位" : "当前为绝对定位，点按切换相对触控板";
    }
    for (const [el] of controls) el.disabled = !enabled || !captureOK;
    if (enabled && relative) observer?.observe(screen); else observer?.disconnect();
    paintCursor();
  }
  function forgetMove() {
    if (raf !== null) win.cancelAnimationFrame(raf);
    raf = null; move = null;
  }
  function releaseCapture() {
    const id = pointer; pointer = finger = null;
    try { if (id !== null && screen.hasPointerCapture(id)) screen.releasePointerCapture(id); } catch { /* Cleanup is best effort. */ }
  }
  function clearLocal() {
    forgetMove(); keys.clear(); held = 0; wheel = 0; press = null; releaseCapture();
  }
  function setMode(value) {
    if (value === enabled) return;
    if (value) {
      if (!gate() || doc.hidden || !doc.hasFocus()) return;
      screen.tabIndex = 0;
      screen.focus({ preventScroll: true });
      if (!ready() || !send({ type: "input-mode", enabled: true })) { screen.tabIndex = -1; return; }
      enabled = true;
    } else {
      // Set local state first, even if a send fails and ends the socket.
      enabled = false; clearLocal(); screen.tabIndex = -1;
      send({ type: "input", kind: "reset" }); send({ type: "input-mode", enabled: false });
    }
    updateControls(); onMode(enabled);
  }
  function point(e, captured = false) {
    return screenPoint(screen.getBoundingClientRect(), screen.videoWidth, screen.videoHeight, e.clientX, e.clientY, captured);
  }
  function syncButtons(mask, p) {
    // Pointer events encode mouse chording in pointermove (there is no
    // second pointerdown until *all* buttons have been released).
    for (const [button, bit] of buttons) {
      if (!((held ^ mask) & bit)) continue;
      if (!input("button", { button, down: Boolean(mask & bit), ...p })) return;
      held ^= bit;
    }
  }
  function sendMove(latest) {
    if (!latest || !active()) return;
    if (latest.local) { paintCursor(); input("move", selected()); }
    else input("move", latest.point); // physical pointer keeps its original absolute position
  }
  function queueMove(p, local = false) {
    move = { point: p, local };
    if (raf === null) raf = win.requestAnimationFrame(() => {
      const latest = move; move = null; raf = null; sendMove(latest);
    });
  }
  function remember(p) { cursor = p; paintCursor(); }
  // Atomic human tap: never leave a virtual key/button held or repeat it.
  // Recheck the gate before *each* packet; loss between halves gets cleanup.
  function pulse(kind, fields) {
    if (active() && (!input(kind, { ...fields, down: true }) || !input(kind, { ...fields, down: false }))) setMode(false);
  }
  function sampleFinger(e) {
    if (finger.cancelled) return;
    const size = picture();
    if (!size || !Number.isFinite(e.clientX) || !Number.isFinite(e.clientY)) {
      finger.cancelled = true; forgetMove(); return;
    }
    // Jitter within the tap radius does not move the selected point. Once
    // crossed, even an out-and-back stroke can never turn into a click.
    if (!finger.moved && !exceedsSlop(finger, e)) {
      if (!point(e)) finger.cancelled = true;
      return;
    }
    finger.moved = true;
    const dx = e.clientX - finger.lastX, dy = e.clientY - finger.lastY;
    finger.lastX = e.clientX; finger.lastY = e.clientY;
    if (dx || dy) {
      remember(within({ x: cursor.x + dx / size.w * AXIS_MAX, y: cursor.y + dy / size.h * AXIS_MAX }, size));
      queueMove(selected(), true);
    }
  }
  function cancelOtherContact(e) {
    if (!e.isTrusted || e.pointerType !== "touch") return;
    if (finger && finger.id !== e.pointerId) { finger.cancelled = true; forgetMove(); }
    if (press && press.id !== e.pointerId) press.cancelled = true;
  }
  // Observe a *second* contact even outside the screen (e.g. on a toolbar).
  // This listener only vetoes an in-flight tap. It never originates input.
  if (touchMode || controls.length) doc.addEventListener("pointerdown", cancelOtherContact, true);
  // Keep focus on the image until the explicit disarm click is processed.
  toggle.addEventListener("pointerdown", e => { if (e.isTrusted && enabled) e.preventDefault(); });
  toggle.addEventListener("click", e => { if (e.isTrusted && !toggle.disabled) setMode(!enabled); });
  touchMode?.addEventListener("pointerdown", e => { if (e.isTrusted && enabled) e.preventDefault(); });
  touchMode?.addEventListener("click", e => {
    if (!e.isTrusted || touchMode.disabled || doc.hidden || !doc.hasFocus()) return;
    if (enabled && (!active() || pointer !== null || keys.size)) setMode(false);
    forgetMove(); press = null; relative = !relative; updateControls(); // local preference, never an arm
  });
  function layoutChanged() { if (enabled && !ready()) setMode(false); else paintCursor(); }
  if (marker) {
    screen.addEventListener("resize", layoutChanged); win.addEventListener("resize", layoutChanged);
    win.addEventListener("scroll", layoutChanged, true);
    win.visualViewport?.addEventListener("resize", layoutChanged); win.visualViewport?.addEventListener("scroll", layoutChanged);
  }
  screen.addEventListener("pointerdown", e => {
    cancelOtherContact(e);
    if (!e.isTrusted || !e.isPrimary || !active() || pointer !== null) return;
    const p = point(e), mask = e.buttons & 7;
    if (!p || !mask) return; // never begin a gesture in letterboxing
    e.preventDefault(); forgetMove();
    try { screen.setPointerCapture(e.pointerId); pointer = e.pointerId; } catch { return; }
    if (relative && e.pointerType === "touch") {
      finger = { ...contact(e), lastX: e.clientX, lastY: e.clientY };
    } else { remember(p); syncButtons(mask, p); }
  });
  screen.addEventListener("pointermove", e => {
    if (!e.isTrusted || !e.isPrimary || !active() || (pointer !== null && pointer !== e.pointerId)) return;
    if (relative && e.pointerType === "touch") {
      if (finger && pointer === e.pointerId) { e.preventDefault(); sampleFinger(e); }
      return;
    }
    const captured = pointer === e.pointerId;
    if (!captured && e.buttons) return; // drag started outside the image
    const p = point(e, captured);
    if (!p) return;
    e.preventDefault(); remember(p);
    if (captured && held !== (e.buttons & 7)) { forgetMove(); syncButtons(e.buttons & 7, p); }
    else queueMove(p);
  });
  screen.addEventListener("pointerup", e => {
    if (!e.isTrusted || pointer !== e.pointerId) return;
    const p = point(e, true);
    if (!active() || !p) { setMode(false); return; }
    e.preventDefault();
    if (finger) {
      sampleFinger(e);
      const tap = e.isPrimary && shortTap(finger, e) && point(e);
      const last = !finger.cancelled && finger.moved ? move : null;
      forgetMove(); releaseCapture();
      if (last) sendMove(last); // lift before the next animation frame
      if (tap) { paintCursor(); pulse("button", { button: "left", ...selected() }); }
    } else { forgetMove(); remember(p); syncButtons(0, p); releaseCapture(); }
  });
  screen.addEventListener("pointercancel", e => { if (e.isTrusted && enabled) setMode(false); });
  screen.addEventListener("lostpointercapture", e => { if (e.isTrusted && pointer === e.pointerId) setMode(false); });
  screen.addEventListener("wheel", e => {
    if (!e.isTrusted || !active()) return;
    const p = point(e);
    if (!p || !e.deltaY) return;
    e.preventDefault(); forgetMove(); remember(p);
    const next = wheelStep(wheel, e.deltaY, e.deltaMode); wheel = next.remainder;
    if (next.delta) input("wheel", { ...p, delta: next.delta });
  }, { passive: false });
  for (const name of ["contextmenu", "auxclick"]) screen.addEventListener(name, e => {
    if (e.isTrusted && active() && point(e)) e.preventDefault();
  });
  screen.addEventListener("keydown", e => {
    if (!e.isTrusted || !active() || e.isComposing || !allowedCode(e.code)) return;
    e.preventDefault();
    if (e.shiftKey && e.code === "Escape") { setMode(false); toggle.focus({ preventScroll: true }); return; }
    if (!e.repeat && !keys.has(e.code) && input("key", { code: e.code, down: true })) keys.add(e.code);
  });
  screen.addEventListener("keyup", e => {
    if (!e.isTrusted || !active() || !keys.delete(e.code)) return;
    e.preventDefault(); input("key", { code: e.code, down: false });
  });
  for (const [el, kind, value] of controls) {
    el.addEventListener("pointerdown", e => {
      cancelOtherContact(e);
      if (!e.isTrusted || el.disabled || !active()) return;
      e.preventDefault(); // suppress compatibility mousedown focus; do not arm/refocus
      if (e.isPrimary && e.button === 0 && pointer === null) press = { ...contact(e), el };
    });
    el.addEventListener("pointermove", e => {
      if (e.isTrusted && press?.el === el && press.id === e.pointerId && exceedsSlop(press, e)) press.moved = true;
    });
    el.addEventListener("pointerup", e => {
      if (!e.isTrusted || press?.el !== el || press.id !== e.pointerId) return;
      const start = press; press = null;
      if (!active() || el.disabled || !e.isPrimary || pointer !== null || !shortTap(start, e)) return;
      const b = el.getBoundingClientRect(); // touch may have implicit capture outside the button
      if (!(e.clientX >= b.left && e.clientX <= b.left + b.width && e.clientY >= b.top && e.clientY <= b.top + b.height)) return;
      e.preventDefault();
      if (kind === "key") {
        if (value === "Escape" && (e.shiftKey || keys.has("ShiftLeft") || keys.has("ShiftRight"))) {
          setMode(false); toggle.focus({ preventScroll: true });
        } else if (!keys.has(value)) pulse("key", { code: value }); // do not release a physical hold
      } else {
        if (relative) paintCursor();
        const size = picture(), p = selected(); if (!size) return;
        const visible = within(cursor, size);
        if (p.x !== Math.round(visible.x) || p.y !== Math.round(visible.y)) return;
        forgetMove();
        if (kind === "button") pulse(kind, { button: value, ...p });
        else input("wheel", { ...p, delta: value });
      }
    });
    for (const name of ["pointerleave", "pointercancel", "lostpointercapture"]) el.addEventListener(name, e => {
      if (e.isTrusted && press?.el === el && press.id === e.pointerId) press = null;
    });
    // A compatibility click after pointerup is deliberately NOT another action.
  }
  screen.addEventListener("blur", e => { if (e.isTrusted) setMode(false); });
  win.addEventListener("blur", e => { if (e.isTrusted) setMode(false); });
  win.addEventListener("pagehide", e => { if (e.isTrusted) setMode(false); });
  doc.addEventListener("visibilitychange", e => { if (e.isTrusted && doc.hidden) setMode(false); });
  updateControls();
  return { stop: () => setMode(false), get enabled() { return enabled; } };
}
