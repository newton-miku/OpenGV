// The page has no external dependencies. Secrets stay in the page closure, not
// in storage, attributes, URLs, logs or the decoder. No media is recorded.
const MAX_UNIT = 6 * 1024 * 1024; // same limit as the gateway; prefix not included
const QUEUE_FRAMES = 8;
const QUEUE_BYTES = 10 * 1024 * 1024;
const KEY_INTERVAL_MS = 800;
const FRAME_STALE_MS = 5000;
const FULLSCREEN_TIMEOUT_MS = 5000;

export function launchMode(location, secure) {
  if (!secure) return null;
  if (location.protocol === "https:") return "lan";
  return location.protocol === "http:" && location.hostname === "127.0.0.1" ? "local" : null;
}

export function takeLaunchToken(location, history) {
  const match = /^#token=([A-Za-z0-9_-]{43})$/.exec(location.hash);
  // Remove even malformed fragments and never interpret a query as credentials.
  try { history.replaceState(null, "", location.pathname); } catch { return ""; }
  return match?.[1] || "";
}

export function targetAddress(raw) {
  if (typeof raw !== "string") return null;
  const m = /^([0-9]{1,3}(?:[.][0-9]{1,3}){3})(?::([0-9]{1,5}))?$/.exec(raw.trim());
  if (!m) return null;
  const octets = m[1].split(".");
  if (octets.some(v => Number(v) > 255 || String(Number(v)) !== v)) return null;
  const [a, b] = octets.map(Number);
  if (!(m[1] === "127.0.0.1" || a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168))) return null;
  const port = Number(m[2] ?? "47000");
  return port >= 1 && port <= 65535 ? `${m[1]}:${port}` : null;
}

export function validPassword(value) {
  return typeof value === "string" && value.length > 0 && value.length <= 63 &&
    value !== "-" && !value.includes(String.fromCharCode(0)) && new TextEncoder().encode(value).length <= 63;
}

// The canvas content box has no border/padding. CSS object-fit: contain and
// centered object-position are part of this contract (not the stage size).
export function screenPoint(rect, width, height, clientX, clientY, captured = false) {
  if (![rect.left, rect.top, rect.width, rect.height, width, height, clientX, clientY].every(Number.isFinite) ||
      Math.min(rect.width, rect.height, width, height) <= 0) return null;
  const scale = Math.min(rect.width / width, rect.height / height);
  const w = width * scale, h = height * scale;
  const x = (clientX - rect.left - (rect.width - w) / 2) / w;
  const y = (clientY - rect.top - (rect.height - h) / 2) / h;
  if (!captured && (x < 0 || x > 1 || y < 0 || y > 1)) return null;
  const axis = v => Math.round(Math.max(0, Math.min(1, v)) * 65535);
  return { x: axis(x), y: axis(y) };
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

function annexStart(bytes) {
  let i = 0;
  while (i < bytes.length && bytes[i] === 0) i++;
  return i >= 2 && bytes[i] === 1 && i + 1 < bytes.length ? i + 1 : -1;
}

// Without a description WebCodecs expects Annex B. RFC 6381 uses exactly
// profile_idc, profile_compatibility and level_idc (after the SPS NAL header).
export function keyCodec(bytes) {
  let start = annexStart(bytes);
  if (start < 0) return null;
  let codec = "", pps = false, idr = false;
  function visit(end) {
    if (end <= start || (bytes[start] & 0x80)) return false;
    switch (bytes[start] & 31) {
      case 7:
        if (end - start < 4) return false;
        codec = "avc1." + Array.from(bytes.subarray(start + 1, start + 4), b => b.toString(16).padStart(2, "0")).join("");
        break;
      case 8: if (end - start < 2) return false; pps = true; break;
      case 5: if (end - start < 2) return false; idr = true; break;
    }
    return true;
  }
  let zeros = 0;
  for (let i = start; i < bytes.length; i++) {
    if (bytes[i] === 0) { zeros++; continue; }
    if (bytes[i] === 1 && zeros >= 2) {
      if (!visit(i - zeros)) return null;
      start = i + 1;
    }
    zeros = 0;
  }
  return visit(bytes.length - zeros) && pps && idr && codec ? codec : null;
}

// One async drain, one decoder, bounded retained bytes and access units.
// Dropping any reference frame invalidates the whole GOP, not just that frame.
export class FramePump {
  constructor({ Decoder, Chunk, onFrame, onWait, onFatal, askKey, clock }) {
    Object.assign(this, { Decoder, Chunk, onFrame, onWait, onFatal, askKey, clock });
    this.queue = []; this.queuedBytes = 0; this.epoch = 0; this.lastAsk = -Infinity;
    this.needKey = true; this.failures = 0; this.timestamp = 0; this.busy = false; this.closed = false;
    this.decoder = null; this.codec = "";
  }
  requestKey() {
    if (this.closed || this.clock() - this.lastAsk < KEY_INTERVAL_MS) return;
    this.lastAsk = this.clock(); this.askKey();
  }
  retireDecoder() {
    const old = this.decoder;
    this.decoder = null; this.codec = "";
    if (old && old.state !== "closed") old.close();
  }
  discard() {
    this.epoch++; this.queue.length = 0; this.queuedBytes = 0; this.needKey = true;
    this.retireDecoder();
  }
  close() { this.closed = true; this.discard(); }
  recover(reason, decodeError = false) {
    if (this.closed) return;
    this.discard();
    if (decodeError && ++this.failures >= 3) {
      this.onFatal("连续多次无法解码关键帧。请检查被控端的 H.264 编码设置，然后重新连接。"); return;
    }
    this.onWait(reason); this.requestKey();
  }
  push(packet) {
    if (this.closed) return;
    if (!(packet instanceof ArrayBuffer) || packet.byteLength < 5 || packet.byteLength > MAX_UNIT + 1) {
      this.recover("视频包无效，正在请求关键帧。"); return;
    }
    const bytes = new Uint8Array(packet), data = bytes.subarray(1), key = bytes[0] === 1;
    if ((!key && bytes[0] !== 0) || annexStart(data) < 0) { this.recover("视频格式异常，正在重新同步。"); return; }
    if (!key && this.needKey) { this.requestKey(); return; }
    const codec = key ? keyCodec(data) : "";
    if (key && !codec) { this.recover("关键帧缺少有效的 SPS、PPS 或 IDR，正在重新请求。"); return; }
    if (this.queue.length + (this.decoder?.decodeQueueSize || 0) >= QUEUE_FRAMES || this.queuedBytes + data.length > QUEUE_BYTES) {
      this.recover("解码未跟上画面，正在等待新的关键帧。");
      if (!key || this.closed) return;
    }
    if (key) this.needKey = false;
    this.queue.push({ data, key, codec }); this.queuedBytes += data.length;
    void this.drain();
  }
  async configure(codec, epoch) {
    this.retireDecoder();
    const config = { codec, optimizeForLatency: true }; // omit description: Annex B, not avcC
    let supported = false;
    try { supported = (await this.Decoder.isConfigSupported(config)).supported; } catch { /* unsupported */ }
    if (this.closed || this.epoch !== epoch) return false;
    if (!supported) { this.onFatal("浏览器不支持被控端使用的 H.264 配置。请更换浏览器或调整被控端编码设置。"); return false; }
    const decoder = new this.Decoder({
      output: frame => {
        try {
          if (!this.closed && this.decoder === decoder) { this.onFrame(frame); this.failures = 0; }
        } catch { this.onFatal("浏览器无法绘制远端画面，请断开后重新连接。"); }
        finally { frame.close(); }
      },
      error: () => { if (this.decoder === decoder) this.recover("解码器正在恢复，等待新的关键帧。", true); },
    });
    this.decoder = decoder; this.codec = codec; decoder.configure(config);
    return true;
  }
  async drain() {
    if (this.busy || this.closed) return;
    this.busy = true;
    try {
      while (!this.closed && this.queue.length) {
        const unit = this.queue.shift(), epoch = this.epoch;
        this.queuedBytes -= unit.data.length;
        if (unit.key && this.codec !== unit.codec && !await this.configure(unit.codec, epoch)) continue;
        // A drop, close or reconnect can occur during isConfigSupported().
        if (this.closed || this.epoch !== epoch || !this.decoder) continue;
        this.timestamp = Math.max(this.timestamp + 1, Math.round(this.clock() * 1000));
        this.decoder.decode(new this.Chunk({ type: unit.key ? "key" : "delta", timestamp: this.timestamp, data: unit.data }));
      }
    } catch { this.recover("当前画面无法解码，正在请求关键帧。", true); }
    finally { this.busy = false; }
  }
}

// Only the focused canvas receives input. All document/window listeners in
// this module are lifecycle cleanup; never install global keyboard listeners.
export function bindCanvasInput({ canvas, toggle, gate, send, onMode, doc, win }) {
  let enabled = false, pointer = null, held = 0, move = null, raf = null, wheel = 0;
  const keys = new Set();
  const buttons = [["left", 1], ["right", 2], ["middle", 4]];
  const active = () => enabled && gate() && !doc.hidden && doc.activeElement === canvas;
  function input(kind, fields = {}) { return send({ type: "input", kind, ...fields }); }
  function forgetMove() {
    if (raf !== null) win.cancelAnimationFrame(raf);
    raf = null; move = null;
  }
  function releaseCapture() {
    const id = pointer; pointer = null;
    if (id === null) return;
    try { if (canvas.hasPointerCapture(id)) canvas.releasePointerCapture(id); }
    catch { /* A vanished pointer must not prevent the reset and mode-off messages. */ }
  }
  function clearLocal() {
    forgetMove(); keys.clear(); held = 0; wheel = 0; releaseCapture();
  }
  function reset() {
    clearLocal();
    if (enabled) input("reset");
  }
  function setMode(value) {
    if (value === enabled) return;
    if (value) {
      if (!gate() || doc.hidden) return;
      canvas.tabIndex = 0;
      canvas.focus({ preventScroll: true });
      // Focus can fail or synchronously change the state checked above.
      if (doc.activeElement !== canvas || !gate() || doc.hidden || !send({ type: "input-mode", enabled: true })) {
        canvas.tabIndex = -1; return;
      }
      enabled = true;
    } else {
      // Set local state first, even if a send fails and ends the socket.
      enabled = false; clearLocal(); canvas.tabIndex = -1;
      input("reset"); send({ type: "input-mode", enabled: false });
    }
    onMode(enabled);
  }
  function point(e, captured = false) {
    return screenPoint(canvas.getBoundingClientRect(), canvas.width, canvas.height, e.clientX, e.clientY, captured);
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
  function queueMove(p) {
    move = p;
    if (raf === null) raf = win.requestAnimationFrame(() => {
      const latest = move; move = null; raf = null;
      if (latest && active()) input("move", latest);
    });
  }
  toggle.addEventListener("click", e => { if (e.isTrusted) setMode(!enabled); });
  canvas.addEventListener("pointerdown", e => {
    if (!e.isTrusted || !e.isPrimary || !enabled || !gate() || doc.hidden || pointer !== null) return;
    const p = point(e), mask = e.buttons & 7;
    if (!p || !mask) return; // never begin a gesture in letterboxing
    canvas.focus({ preventScroll: true });
    if (!active()) return;
    e.preventDefault(); forgetMove();
    try {
      canvas.setPointerCapture(e.pointerId);
      if (!canvas.hasPointerCapture(e.pointerId)) return;
      pointer = e.pointerId;
    } catch { return; }
    syncButtons(mask, p);
  });
  canvas.addEventListener("pointermove", e => {
    if (!e.isTrusted || !e.isPrimary || !active() || (pointer !== null && pointer !== e.pointerId)) return;
    const captured = pointer === e.pointerId;
    if (!captured && e.buttons) return; // drag started outside the image
    if (captured && e.buttons === 0) { endDrag(e); return; } // missed pointerup
    const p = point(e, captured);
    if (!p) return;
    e.preventDefault();
    if (captured && held !== (e.buttons & 7)) { forgetMove(); syncButtons(e.buttons & 7, p); }
    else queueMove(p);
  });
  function endDrag(e) {
    if (!e.isTrusted || pointer !== e.pointerId) return;
    const p = point(e, true);
    if (!active() || !p) { reset(); return; }
    e.preventDefault(); forgetMove(); syncButtons(0, p); releaseCapture();
  }
  canvas.addEventListener("pointerup", endDrag);
  canvas.addEventListener("pointercancel", e => { if (e.isTrusted && pointer === e.pointerId) reset(); });
  canvas.addEventListener("lostpointercapture", e => { if (pointer === e.pointerId) reset(); });
  canvas.addEventListener("wheel", e => {
    if (!e.isTrusted || !active()) return;
    const p = point(e);
    if (!p || !e.deltaY) return;
    e.preventDefault(); forgetMove();
    const next = wheelStep(wheel, e.deltaY, e.deltaMode); wheel = next.remainder;
    if (next.delta) input("wheel", { ...p, delta: next.delta });
  }, { passive: false });
  for (const name of ["contextmenu", "auxclick"]) canvas.addEventListener(name, e => {
    if (e.isTrusted && active() && point(e)) e.preventDefault();
  });
  canvas.addEventListener("keydown", e => {
    if (!e.isTrusted || !active() || e.isComposing || !allowedCode(e.code)) return;
    e.preventDefault();
    if (e.shiftKey && e.code === "Escape") { setMode(false); toggle.focus({ preventScroll: true }); return; }
    if (!e.repeat && !keys.has(e.code) && input("key", { code: e.code, down: true })) keys.add(e.code);
  });
  canvas.addEventListener("keyup", e => {
    if (!e.isTrusted || !active() || !keys.delete(e.code)) return;
    e.preventDefault(); input("key", { code: e.code, down: false });
  });
  canvas.addEventListener("blur", reset);
  win.addEventListener("blur", () => setMode(false));
  doc.addEventListener("visibilitychange", () => { if (doc.hidden) setMode(false); });
  return { stop: () => setMode(false), get enabled() { return enabled; } };
}

// Render only known local diagnostics, never arbitrary strings supplied by a
// peer, WebSocket CloseEvent.reason, an exception or an HTTP response body.
const gatewayErrors = new Set([
  "启动链接无效，请从网关重新打开", "请输入本轮协助码", "被控端地址不在本轮许可的局域网范围",
  "网关正在处理另一条会话", "请稍后再次连接", "宿主尚未就绪", "输入太快，会话已结束",
  "键鼠事件无效或连接已断开", "连接已中断或超时，请检查被控端和网络", "被控端协议不兼容或数据无效",
  "被控端必须要求协助码并在本机手动确认本次连接", "被控端未提供有效的会话媒体绑定",
  "无法连接被控端，请检查地址、端口及远程协助开关", "协助码错误", "被控端已关闭远程协助或正忙",
  "对方未同意本次连接", "被控端没有可捕获的显示屏", "未收到可解码的视频关键帧，请检查局域网 UDP 连接及编码器",
]);
export function gatewayError(message) {
  return gatewayErrors.has(message) ? message : "未能完成本次协助。请核对被控端、口令及双方的局域网连接。";
}

async function supportsAVC(Decoder) {
  // Representative baseline, main and high profiles before transmitting the
  // password. The actual configuration is always checked against the live SPS.
  const profiles = ["avc1.42e01e", "avc1.4d401f", "avc1.640028"];
  const results = await Promise.all(profiles.map(async codec => {
    try { return (await Decoder.isConfigSupported({ codec, optimizeForLatency: true })).supported; } catch { return false; }
  }));
  return results.some(Boolean);
}

export async function mount(win, doc) {
  const $ = id => doc.getElementById(id);
  const token = takeLaunchToken(win.location, win.history); // before any async operation
  const originMode = launchMode(win.location, win.isSecureContext);
  const canvas = $("screen"), form = $("connection-form"), host = $("host"), password = $("password");
  const connect = $("connect"), disconnect = $("disconnect"), toggle = $("enable-input"), status = $("status");
  const standby = $("standby"), health = $("stream-health"), resolution = $("resolution");
  const fullscreen = $("fullscreen"), drawFPS = $("draw-fps");
  let ctx, available = false, session = null, phase = "idle", ready = false, count = 0, fixedHost = "";
  let focused = doc.hasFocus?.() !== false, meter = null, lastDraw = 0;
  let switching = null, seenFullscreen = doc.fullscreenElement, fullscreenDenied = false;
  const inFullscreen = () => doc.fullscreenElement === canvas;
  const supportsFullscreen = () => doc.fullscreenEnabled !== false && "fullscreenElement" in doc &&
    typeof canvas.requestFullscreen === "function" && typeof doc.exitFullscreen === "function";
  const connected = () => Boolean(session) && !session.finishing && phase === "connected";
  const inForeground = () => focused && !doc.hidden && doc.hasFocus?.() !== false;
  const hasFreshFrame = () => connected() && session.ws.readyState === win.WebSocket.OPEN && ready &&
    inForeground() && meter !== null && win.performance.now() - lastDraw < FRAME_STALE_MS;
  const windowReady = () => hasFreshFrame() && !switching && !seenFullscreen && !doc.fullscreenElement;
  const titles = { idle: "准备连接", connecting: "正在连接", waiting: "等待对方确认", connected: "对方已同意", closed: "已断开", error: "需要处理" };
  function setState(state, detail) {
    phase = state; status.dataset.state = state;
    $("status-title").textContent = titles[state]; $("status-detail").textContent = detail;
    $("connect-label").textContent = state === "closed" || (available && state === "error") ? "重新请求" : "请求连接";
    syncControls();
  }
  function syncControls() {
    connect.disabled = !available || Boolean(session); disconnect.disabled = !session;
    host.disabled = !available || Boolean(session); password.disabled = !available || Boolean(session);
    const full = inFullscreen(), supported = supportsFullscreen(), windowed = windowReady();
    toggle.disabled = !windowed;
    fullscreen.disabled = full ? Boolean(switching) : !supported || !windowed;
    fullscreen.setAttribute("aria-pressed", String(full));
    fullscreen.textContent = full ? "退出全屏" : supported ? "全屏观看" : "全屏不可用";
    modeLabel(controller.enabled);
  }
  function modeLabel(enabled) {
    if (enabled) fullscreenDenied = false;
    toggle.setAttribute("aria-pressed", String(enabled)); toggle.textContent = enabled ? "停用键鼠" : "开启键鼠";
    const chip = $("mode"); chip.textContent = enabled ? "可控制" : "仅观看"; chip.classList.toggle("active", enabled);
    $("stage").classList.toggle("control", enabled);
    const note = $("input-note");
    let text = "默认仅观看。收到画面后可手动开启控制。";
    if (enabled) {
      text = "只转发画布内的键鼠。Shift + Esc 退出控制。";
      if (supportsFullscreen()) text += "全屏会关闭键鼠。按 Esc 或轻点画面退出后，需再点「开启键鼠」。";
    } else if (ready && !hasFreshFrame()) text = "键鼠已关闭。收到新画面后，请手动点「开启键鼠」恢复控制。";
    else if (ready && (fullscreenDenied || !supportsFullscreen())) text = "全屏不可用。请在窗口内观看，需要控制时点「开启键鼠」。";
    else if (ready) text = "全屏仅观看。按 Esc 或轻点画面退出，再点「开启键鼠」恢复控制。";
    if (note.textContent !== text) note.textContent = text;
  }
  // Input or decoder callbacks may precede a queued close event or a delayed
  // sampling tick. Retire the old view before accepting either, not just on tick.
  function checkVideo(s) {
    if (s !== session || !connected()) return false;
    if (s.ws.readyState !== win.WebSocket.OPEN) { socketClosed(s); return false; }
    if (meter !== null && !hasFreshFrame()) suspendView();
    return session === s; // releasing input can itself end the session
  }
  function canInteract() {
    // A cancelled entry can take effect before fullscreenchange. Drop the
    // triggering input even if reconciling it exits fullscreen synchronously.
    if (!seenFullscreen && doc.fullscreenElement) { fullscreenChanged(); return false; }
    return checkVideo(session) && windowReady();
  }
  // Count successful canvas draws, not incoming packets, negotiated FPS or display refreshes.
  function startMeter(s) {
    let start = lastDraw, baseline = count;
    health.textContent = "画面已就绪";
    meter = win.setInterval(() => {
      if (!checkVideo(s) || meter === null) return;
      const now = win.performance.now(), elapsed = now - start;
      if (elapsed <= 0) return;
      drawFPS.textContent = `${((count - baseline) * 1000 / elapsed).toFixed(1)} FPS`;
      start = now; baseline = count;
      if (seenFullscreen !== doc.fullscreenElement) fullscreenChanged();
    }, 1000);
  }
  function suspendView() {
    win.clearInterval(meter); meter = null;
    drawFPS.textContent = "—";
    if (ready) health.textContent = "等待新帧";
    void setFullscreen(false);
  }
  function placeholder(title, detail) {
    standby.hidden = false; $("standby-title").textContent = title; $("standby-detail").textContent = detail;
  }
  function clearVideo(reason = "") {
    ready = false; canvas.dataset.ready = "false";
    canvas.width = 320; canvas.height = 180; // reset bitmap immediately, not just hide the element
    resolution.textContent = "—";
    if (!reason) { count = 0; canvas.dataset.frames = "0"; $("fps").textContent = "—"; }
    health.textContent = reason ? "等待关键帧" : "无视频流";
    placeholder(reason ? "正在同步画面" : "尚无远端画面", reason || "建立连接后，桌面会显示在这里。");
    suspendView();
  }
  function draw(s, frame) {
    if (!checkVideo(s)) return;
    const w = frame.displayWidth, h = frame.displayHeight;
    if (!Number.isInteger(w) || !Number.isInteger(h) || w < 1 || h < 1 || w > 16384 || h > 16384 || w * h > 33554432) {
      finish(s, "error", "画面尺寸无效或过大。请调低被控端的分辨率。", true); return;
    }
    if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
    ctx.drawImage(frame, 0, 0, w, h);
    count++; canvas.dataset.frames = String(count);
    if (inForeground()) {
      lastDraw = win.performance.now();
      if (meter === null) {
        startMeter(s);
        if (ready) syncControls();
      }
    }
    if (!ready) {
      ready = true; canvas.dataset.ready = "true"; standby.hidden = true;
      if (meter === null) health.textContent = "等待新帧";
      win.clearInterval(s.retries); s.retries = null;
      setState("connected", "已收到远端画面。键鼠默认关闭，可按需开启。");
    }
    const size = `${w} × ${h}`; if (resolution.textContent !== size) resolution.textContent = size;
  }
  function write(s, obj) {
    if (session !== s || s.ws.readyState !== win.WebSocket.OPEN) return false;
    try { s.ws.send(JSON.stringify(obj)); return true; } catch { return false; }
  }
  function sendLive(obj) {
    const s = session;
    if (!s || phase !== "connected") return false;
    if (!s.finishing && s.ws.bufferedAmount > 256 * 1024) { finish(s, "error", "网关连接拥塞，键鼠控制已停止。", true); return false; }
    const ok = write(s, obj);
    if (!ok && !s.finishing) finish(s, "error", "连接已中断，键鼠控制已停止。", false);
    return ok;
  }
  const controller = bindCanvasInput({ canvas, toggle, doc, win, send: sendLive, onMode: modeLabel, gate: canInteract });

  // Browser state is authoritative (including Esc). A blur or lost stream can
  // cancel the intent while the browser is still deciding the original request.
  function clearSwitch() {
    if (switching) win.clearTimeout(switching.timer);
    switching = null;
  }
  async function setFullscreen(enter) {
    if (enter && (!canInteract() || !supportsFullscreen())) return;
    controller.stop(); // releases capture, held keys/buttons and queued movement before the switch
    if (enter && !windowReady()) return; // sending the reset may itself have closed the session
    fullscreenDenied = false;
    if (!enter && switching?.enter) clearSwitch();
    if (switching || inFullscreen() === enter) { syncControls(); return; }
    const op = { enter };
    // Exit may begin after entry took effect but before its event or promise.
    seenFullscreen = doc.fullscreenElement;
    switching = op;
    op.timer = win.setTimeout(() => fullscreenChanged(op), FULLSCREEN_TIMEOUT_MS);
    syncControls();
    try {
      const result = enter ? canvas.requestFullscreen() : doc.exitFullscreen();
      if (typeof result?.then === "function") await result;
      else if (inFullscreen() !== enter) { op.eventOnly = true; return; }
    } catch { /* Never fake fullscreen or restore control on failure. */ }
    fullscreenChanged(op);
  }
  function fullscreenChanged(completed) {
    // Expire a stalled view before clearing an in-flight exit (no duplicate exit).
    checkVideo(session);
    // Promises and events may arrive in either order. Only process each change
    // once, without disabling a later, explicit re-enable in the window.
    if (seenFullscreen === doc.fullscreenElement && (!completed || completed !== switching)) return;
    seenFullscreen = doc.fullscreenElement;
    const op = switching;
    clearSwitch();
    controller.stop();
    if (op?.enter && !inFullscreen()) fullscreenDenied = true;
    if (inFullscreen() && (!op || (op.enter && !hasFreshFrame()))) {
      // A late entry after cancellation. Don't loop if the browser refuses exit.
      void setFullscreen(false); return;
    }
    syncControls();
  }
  fullscreen.addEventListener("click", e => {
    if (e.isTrusted) void setFullscreen(!inFullscreen());
  });
  canvas.addEventListener("click", e => {
    if (e.isTrusted && inFullscreen()) void setFullscreen(false);
  });
  doc.addEventListener("fullscreenchange", () => fullscreenChanged());
  canvas.addEventListener("fullscreenerror", () => {
    // A rejected promise can also generate a later event, even during a retry.
    if (switching?.eventOnly) fullscreenChanged(switching);
  });
  win.addEventListener("blur", () => { focused = false; suspendView(); });
  win.addEventListener("focus", () => { focused = true; });
  doc.addEventListener("visibilitychange", () => { if (doc.hidden) suspendView(); });

  function socketClosed(s) {
    finish(s, "closed", "连接已断开。如需继续协助，请重新输入口令并等待对方同意。", false);
  }
  function finish(s, state, detail, tellGateway) {
    if (!s || session !== s || s.finishing) return;
    s.finishing = true; password.value = ""; s.secret = "";
    controller.stop();
    if (tellGateway && s.sentHello) write(s, { type: "disconnect" });
    session = null; win.clearTimeout(s.timeout); win.clearInterval(s.retries);
    s.pump?.close(); s.pump = null;
    s.ws.onopen = s.ws.onmessage = s.ws.onerror = s.ws.onclose = null;
    try { s.ws.close(); } catch { /* it may already have closed */ }
    clearVideo(); setState(state, detail);
  }
  function deadline(s, ms) {
    win.clearTimeout(s.timeout);
    s.timeout = win.setTimeout(() => finish(s, "error", "等待被控端或网关响应超时。请核对状态后重新请求。", true), ms);
  }
  function waitForVideo(s, text) {
    if (session !== s) return;
    clearVideo(text);
    if (session !== s || s.retries !== null) return;
    s.retries = win.setInterval(() => { if (session === s && !ready) s.pump?.requestKey(); }, 1200);
  }
  function receive(s, data) {
    if (session !== s || s.finishing) return;
    function badState() { finish(s, "error", "网关返回了无效的会话状态。请重新打开启动链接。", true); }
    if (typeof data !== "string") {
      if (phase !== "connected") { badState(); return; }
      s.pump.push(data); return;
    }
    let msg;
    try { if (data.length > 4096) throw Error(); msg = JSON.parse(data); } catch { badState(); return; }
    if (!msg || msg.type !== "state" || !s.sentHello) { badState(); return; }
    switch (msg.state) {
      case "connecting": if (phase !== "connecting") badState(); return;
      case "waiting":
        if (phase !== "connecting") { badState(); return; }
        deadline(s, 90000); setState("waiting", "请让对方在被控电脑上核对请求并手动同意。");
        placeholder("等待对方确认", "对方同意前，不会传输画面或键鼠。"); return;
      case "connected":
        if (phase !== "waiting") { finish(s, "error", "此次连接缺少被控端的手动确认，已停止。", true); return; }
        win.clearTimeout(s.timeout); setState("connected", "对方已同意，正在等待第一个可显示的关键帧。");
        s.pump = new FramePump({ Decoder: win.VideoDecoder, Chunk: win.EncodedVideoChunk, clock: () => win.performance.now(),
          askKey: () => sendLive({ type: "keyframe" }), onFrame: frame => draw(s, frame),
          onWait: reason => waitForVideo(s, reason), onFatal: reason => finish(s, "error", reason, true),
        });
        waitForVideo(s, "对方已同意，等待 H.264 关键帧。");
        if (Number.isInteger(msg.fps) && msg.fps > 0 && msg.fps <= 240) $("fps").textContent = `${msg.fps} FPS`;
        s.pump.requestKey(); return;
      case "closed": finish(s, "closed", "被控端已结束协助，或网络已断开。重新连接需要再次确认。", false); return;
      case "error": finish(s, "error", gatewayError(msg.message), false); return;
      default: badState();
    }
  }
  form.addEventListener("submit", e => {
    e.preventDefault();
    if (!e.isTrusted || !available || session) return;
    const address = targetAddress(host.value);
    if (!address || (fixedHost && address !== fixedHost)) {
      setState("error", "请输入此轮许可的局域网 IPv4 或 127.0.0.1，以及 1–65535 的端口。不要填写网址。"); host.focus(); return;
    }
    if (!validPassword(password.value)) {
      setState("error", "请输入对方给出的有效协助口令（1–63 个 UTF-8 字节），不支持无口令模式。"); password.focus(); return;
    }
    clearVideo();
    const url = new URL("/session", win.location.origin); url.protocol = originMode === "local" ? "ws:" : "wss:";
    let ws;
    try { ws = new win.WebSocket(url.href); } catch { password.value = ""; setState("error", "无法连接协助网关，请检查本次启动链接。"); return; }
    const s = { ws, secret: password.value, sentHello: false, finishing: false, retries: null, timeout: null, pump: null };
    password.value = ""; session = s; ws.binaryType = "arraybuffer";
    setState("connecting", "正在连接被控端并验证口令，请保持此页打开。"); deadline(s, 25000);
    placeholder("正在请求连接", "验证协助口令后，将等待对方确认。");
    ws.onopen = () => {
      if (session !== s) return;
      const ok = write(s, { type: "connect", token, host: address, password: s.secret });
      s.secret = ""; s.sentHello = ok;
      if (!ok) finish(s, "error", "连接请求未能送达，请检查网关。", false);
    };
    ws.onmessage = event => receive(s, event.data);
    ws.onerror = () => finish(s, "error", "无法连接协助网关，请检查启动链接和网关状态。", false);
    ws.onclose = () => socketClosed(s);
  });
  disconnect.addEventListener("click", e => {
    if (e.isTrusted) finish(session, "closed", "本次协助已结束。画面与口令已清除。", true);
  });
  win.addEventListener("pagehide", () => { password.value = ""; finish(session, "closed", "已离开协助页面，连接已结束。", true); });
  clearVideo();
  if (!originMode) { setState("error", "请通过 127.0.0.1 的本机启动链接，或受信的 HTTPS 网关打开。明文局域网页面不可控制。"); return; }
  $("transport-label").textContent = originMode === "local" ? "本机控制台" : "HTTPS 控制台";
  if (!token) { setState("error", "缺少有效的启动链接。请从网关重新打开完整链接；刷新页面不会保留授权。"); return; }
  try { ctx = canvas.getContext("2d", { alpha: false }); } catch { /* unavailable */ }
  if (!ctx || typeof win.VideoDecoder !== "function" || typeof win.VideoDecoder.isConfigSupported !== "function" ||
      typeof win.EncodedVideoChunk !== "function" || typeof win.WebSocket !== "function") {
    setState("error", "当前浏览器缺少 WebCodecs、WebSocket 或画布能力。请使用支持 H.264 解码的新版浏览器。"); return;
  }
  if (!await supportsAVC(win.VideoDecoder)) { setState("error", "当前浏览器未提供 H.264 解码器。请安装系统媒体组件或更换浏览器。"); return; }
  try {
    const response = await win.fetch("/api/config", { cache: "no-store", credentials: "omit", redirect: "error", headers: { Authorization: `Bearer ${token}` } });
    if (response.status === 401 || response.status === 403) { setState("error", "启动链接无效，请从网关重新打开完整链接。"); return; }
    if (!response.ok) throw Error();
    const config = await response.json();
    if (!config || typeof config.host !== "string" || (originMode === "lan" && !config.host)) throw Error();
    if (config.host) {
      fixedHost = targetAddress(config.host); if (!fixedHost) throw Error();
      host.value = fixedHost; host.readOnly = true;
      $("host-hint").textContent = "该地址已由网关固定。如需更换设备，请重新启动网关。";
    }
  } catch { setState("error", "无法读取有效的网关配置。请检查服务，并重新打开完整启动链接。"); return; }
  available = true; setState("idle", "请填写协助口令并请求连接。未经对方手动同意，不会接收画面。");
}

if (typeof window !== "undefined" && typeof document !== "undefined") void mount(window, document);



