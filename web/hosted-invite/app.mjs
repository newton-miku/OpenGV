import { pageMode, parseInvite, resolveInvite, brokerURL, deviceID, deviceAPI, deviceReceipt, wirePacket, fields, iceList, boundedSDP, importSecret, sign, verifyAnswer, MAX_SIGNAL } from "./protocol.mjs";
import { bindScreenInput } from "./input.mjs";
import { bindSessionView } from "./session-view.mjs";
import { createViewerStats } from "./rtc-stats.mjs";
import { setReceiveOffer } from "./video-quality.mjs";
import { bindDesktopLaunch } from "./desktop-launch.mjs";
import { createWebIDKey, openWebIDFragment } from "./web-id-crypto.mjs";

const TEXT = Object.freeze({
  deviceEntry: "输入对方的 9 位设备 ID，再点「请求连接」。请让对方先在桌面端点「复制并分享」。",
  deviceSending: "正在请求这台设备的邀请…你可以取消。", deviceWaiting: "请求已发送，正在等待设备返回本次邀请。收到邀请后，仍需对方在本机同意协助。",
  deviceUnavailable: "本次未收到邀请。请核对设备 ID，让对方在桌面端点「复制并分享」，或把一次性邀请链接直接发给你。",
  deviceCancelled: "你已取消本次请求。可以修改设备 ID，或重新请求连接。",
  deviceTimeout: "等待邀请超时，本次请求已停止。核对设备 ID 后可以重新请求，或请对方直接发送邀请链接。",
  devicePaused: "页面离开了前台，本次请求已停止。如需连接，请重新发起请求。",
  deviceRate: "请求过于频繁，请等 10 秒再试；你可以先核对或修改设备 ID。",
  deviceRetry: "可以重新发送请求。发送前请核对设备 ID。",
  deviceDeployment: "此网站的设备 ID 服务未配置或版本不兼容。请让对方直接发送一次性邀请链接，无需输入设备 ID。",
  deviceNetwork: "未能取得设备邀请。网络或服务版本可能不支持；请稍后重试，或请对方直接发送一次性邀请链接。",
  deviceAccepted: "已收到设备邀请，正在发送加入请求。仍需对方在本机同意。",
  noInvite: "请打开对方发来的完整一次性邀请链接。当前页面不支持按设备 ID 请求。",
  idle: "确认邀请来自你认识的人，再点击加入。对方会在自己的设备上看到你的请求。", connecting: "正在发送加入请求…",
  waiting: "对方需要在自己的设备上点「同意」。等待期间，你可以取消请求。", preparing: "对方已同意，正在连接共享画面…",
  first: "连接已建立，正在等待第一帧共享画面…", connected: "正在观看对方的屏幕。你的键盘和鼠标不会传给对方。",
  paused: "画面暂时停了，键鼠已释放。恢复画面后可以继续观看。", armed: "键鼠已启用。按 Shift + Esc 可立即释放。",
  closed: "协助已结束。如需继续，请对方重新发送邀请。", denied: "对方没有同意本次请求，未开启屏幕共享。",
  expired: "这条邀请已经过期，请对方发送一条新邀请。", invalid: "这条邀请不完整或已被使用。请对方重新发送邀请。",
  busy: "暂时无法加入本次协助。请稍后让对方发送一条新邀请。", timeout: "本次等待或协助已超时。如需继续，请对方重新发送邀请。",
  network: "未能建立连接。请检查网络；如果问题持续，请联系提供这个网页的人。",
  interrupted: "共享画面已断开。这可能是对方结束了协助，也可能是网络中断。如需继续，请对方重新发送邀请。",
  protocol: "收到无法识别的会话消息，本次连接已关闭。请对方重新发送邀请。", auth: "无法确认这次连接来自邀请方，已停止连接。",
  browser: "这个浏览器无法播放共享画面。请使用支持 WebRTC 和 H.264 的新版浏览器打开邀请。",
  secure: "请在浏览器中直接打开原始 HTTPS 邀请链接，不要通过其他网页嵌入打开。",
  deployment: "这个网页暂时无法连接协助服务。请联系提供此网页的人，或稍后再试。",
});
const END_REASONS = new Set(["closed", "denied", "expired", "invalid", "busy"]);

const ID_POLL_MS = 2_000, COOLDOWN_MS = 10_000;
const ID_HINT = "在对方的 OpenGV 桌面端查看 9 位设备 ID。";
const HTTP_OPTIONS = Object.freeze({ credentials: "omit", redirect: "error", cache: "no-store", referrerPolicy: "no-referrer" });

async function smallJSON(res) {
  const limit = 4096;
  if (Number(res.headers?.get("Content-Length")) > limit) throw Error();
  if (!res.body?.getReader) {
    const raw = await res.text();
    if (raw.length > limit || new TextEncoder().encode(raw).length > limit) throw Error();
    return JSON.parse(raw);
  }
  const reader = res.body.getReader(), decoder = new TextDecoder("utf-8", { fatal: true });
  let bytes = 0, raw = "";
  try {
    for (;;) {
      const { done, value } = await reader.read(); if (done) break;
      if ((bytes += value.byteLength) > limit) throw Error();
      raw += decoder.decode(value, { stream: true });
    }
    return JSON.parse(raw + decoder.decode());
  } catch (err) { void reader.cancel().catch(() => {}); throw err; }
  finally { reader.releaseLock(); }
}
async function siteConfig(win, mode, signal) {
  const res = await win.fetch(new URL("./config.json", import.meta.url), { ...HTTP_OPTIONS, mode: "same-origin", signal });
  if (!res.ok || res.redirected) throw Error();
  const cfg = await smallJSON(res);
  const endpoint = brokerURL(cfg, mode); if (!endpoint) throw Error();
  return { endpoint, directory: deviceAPI(cfg, mode) };
}

function post(win, directory, action, payload, token, options) {
  // Sibling routes of the validated request URL. Never trust a reply for redirects or URLs.
  const headers = { "Content-Type": "application/json", Accept: "application/json" };
  if (token) headers.Authorization = "Bearer " + token;
  return win.fetch(new URL(action, directory), { ...HTTP_OPTIONS, ...options, mode: "cors", method: "POST", headers, body: JSON.stringify(payload) });
}
const RATE_LIMIT = Symbol("rate"), NO_ROUTE = Symbol("route"), UNAVAILABLE = Symbol("unavailable");
async function reply(res, status) {
  if (res.redirected) throw Error();
  if (res.status === 429) throw RATE_LIMIT;
  if (status === 202 && (res.status === 404 || res.status === 405)) throw NO_ROUTE;
  if (res.status !== status) throw Error();
  return smallJSON(res);
}
function withdraw(win, tx) {
  tx.privateKey = null;
  const receipt = tx.receipt; tx.receipt = null;
  if (!receipt) return; // If creation is still in flight, its late 202 withdraws itself.
  try { void post(win, tx.directory, "cancel", { requestId: receipt.requestId }, receipt.accessToken, { keepalive: true }).catch(() => {}); }
  catch { /* Local authority is gone even when the network is unavailable. */ }
}
function nextPoll(win, signal) {
  return new Promise(resolve => {
    const timer = win.setTimeout(done, ID_POLL_MS);
    function done() { win.clearTimeout(timer); signal.removeEventListener("abort", done); resolve(); }
    signal.addEventListener("abort", done, { once: true }); if (signal.aborted) done();
  });
}
async function requestInvite(win, signal, tx, id, waiting) {
  const subtle = win.crypto.subtle;
  const pair = await createWebIDKey(subtle); if (signal.aborted) return null;
  tx.privateKey = pair.privateKey; const viewerKey = pair.viewerKey;
  // Don't abort a dispatched create on user cancel: only the receipt can withdraw it.
  // It has its own short network deadline. A late receipt must never start polling.
  const creating = new AbortController(), timer = win.setTimeout(() => creating.abort(), 12_000);
  try {
    const res = await post(win, tx.directory, "request", { deviceId: id, viewerKey }, null, { signal: creating.signal });
    const receipt = await reply(res, 202); if (!deviceReceipt(receipt)) throw Error();
    tx.receipt = receipt;
  } finally { win.clearTimeout(timer); }
  if (signal.aborted) { withdraw(win, tx); return null; }
  waiting();
  while (!signal.aborted) {
    const { requestId, accessToken } = tx.receipt;
    const state = await reply(await post(win, tx.directory, "status", { requestId }, accessToken, { signal }), 200);
    if (signal.aborted) return null;
    if (fields(state, ["state"]) && state.state === "unavailable") { tx.receipt = null; throw UNAVAILABLE; }
    if (fields(state, ["state"]) && state.state === "waiting") { await nextPoll(win, signal); continue; }
    if (state?.state !== "ready" || !fields(state, ["state", "hostKey", "iv", "box"])) throw Error();
    tx.receipt = null; // The directory consumes a final status; it is not host consent.
    const { hostKey, iv, box } = state;
    const raw = await openWebIDFragment(subtle, tx.privateKey, id, requestId, { hostKey, iv, box });
    tx.privateKey = null;
    return signal.aborted ? null : parseInvite(raw); // Only process the opened fragment in memory.
  }
  return null;
}

// Neither timeout nor teardown can resume this promise with partial candidates.
function gather(pc, signal) {
  return new Promise((resolve, reject) => {
    function done() {
      if (!signal.aborted && pc.iceGatheringState !== "complete") return;
      signal.removeEventListener("abort", done); pc.removeEventListener("icegatheringstatechange", done);
      if (signal.aborted) reject(Error()); else resolve();
    }
    signal.addEventListener("abort", done); pc.addEventListener("icegatheringstatechange", done); done();
  });
}

export async function mount(win, doc, fragment) {
  const el = name => doc.getElementById(name);
  const join = el("join"), toggle = el("enable-input"), leave = el("disconnect"), screen = el("screen"), status = el("status");
  const mode = pageMode(win.location, win.isSecureContext);
  const noInvite = fragment === ""; // Remember absence, not the secret or its contents.
  let invite = null;
  let phase = "boot", room = "", key = null, firstPacket = null, endpoint = null, joined = false;
  let ws = null, pc = null, dc = null, receiver = null, track = null;
  let hasFrame = false, everConnected = false, frameID = null, alarm = null, heart = null;
  const life = new AbortController();
  const deviceForm = el("device-form"), idField = el("remote-device-id"), idHint = el("device-hint");
  let pendingDevice = null, cooling = false;
  let view = null, metrics = null, statsOpen = false, shownPhase = "", shownDetail = "", shownReady = false;
  function syncStats() {
    metrics?.setActive(statsOpen && !doc.hidden && phase === "stream" && pc?.connectionState === "connected");
  }
  function show(state, message, reason = "") {
    status.dataset.state = state;
    if (status.textContent !== TEXT[message]) status.textContent = TEXT[message];
    if (reason) status.dataset.reason = reason; else delete status.dataset.reason;
    if (state !== shownPhase || message !== shownDetail) {
      shownPhase = state; shownDetail = message; view?.setPhase(state, message);
    }
  }
  function deadline(ms, reason) {
    win.clearTimeout(alarm); alarm = win.setTimeout(() => finish(reason), ms);
  }
  const frameVisible = () => phase === "stream" && hasFrame && track?.readyState === "live" && !track.muted &&
    screen.readyState >= 2 && !screen.paused && screen.videoWidth > 0 && screen.videoHeight > 0;
  const endPrompt = el("end-prompt"), touchPreference = el("touch-mode");
  const gate = () => frameVisible() && !doc.hidden && endPrompt?.hidden !== false && ws?.readyState === 1 && dc?.readyState === "open" && pc?.connectionState === "connected";
  const input = bindScreenInput({ screen, toggle, gate, doc, win, send: dataSend, onMode(value) {
    toggle.setAttribute("aria-pressed", String(value)); toggle.textContent = value ? "释放键鼠" : "启用键鼠";
    screen.dataset.input = String(value); refresh();
  } });
  view = bindSessionView({ win, doc, release: () => { input.stop(); refresh(); },
    onStats(open) { statsOpen = open === true; syncStats(); },
    onEnd: () => {
      if (leave.disabled || phase === "dead") return;
      if (pendingDevice) resetDevice(pendingDevice, "deviceCancelled"); else finish("closed");
    } });
  metrics = createViewerStats({ win, getPeer: () => phase === "stream" ? pc : null, publish: values => view.paintStats(values) });
  function refresh() {
    const ready = frameVisible();
    screen.dataset.ready = String(ready); toggle.disabled = !gate();
    // A failed cleanup send can re-enter finish before the input adapter redraws.
    if (phase === "dead" && touchPreference) touchPreference.disabled = true;
    if (shownReady !== ready) { shownReady = ready; view.setReady(ready); }
    syncStats();
    if (ready) {
      if (!everConnected) { everConnected = true; deadline(30 * 60_000, "timeout"); }
      show("connected", input.enabled ? "armed" : "connected");
    } else if (phase === "stream") show("waiting", everConnected ? "paused" : "first");
  }
  function dataSend(packet) {
    // Cleanup packets are best effort even after the local gate was closed.
    try {
      if (dc?.readyState !== "open" || dc.bufferedAmount > 64 * 1024) throw Error();
      dc.send(JSON.stringify(packet)); return true;
    } catch { finish("network"); return false; }
  }
  function signalSend(packet) {
    if (ws?.readyState !== 1 || ws.bufferedAmount > 128 * 1024) throw Error();
    const raw = JSON.stringify(packet);
    if (raw.length > MAX_SIGNAL || new TextEncoder().encode(raw).length > MAX_SIGNAL) throw Error();
    ws.send(raw);
  }
  function finish(reason, notify = true) {
    if (phase === "dead") return;
    phase = "dead"; hasFrame = false; invite?.rawKey.fill(0); invite = key = firstPacket = null; room = "";
    win.clearTimeout(alarm); win.clearInterval(heart); life.abort();
    if (pendingDevice) { const tx = pendingDevice; pendingDevice = null; tx.abort.abort(); withdraw(win, tx); }
    if (deviceForm) deviceForm.hidden = true;
    if (idField) { idField.disabled = true; idField.value = ""; }
    statsOpen = false; metrics.close();
    input.stop(); // reset + input-mode:false before closing the ordered channel
    if (frameID !== null) { screen.cancelVideoFrameCallback(frameID); frameID = null; }
    if (notify && joined) { try { signalSend({ type: "end", reason: "closed" }); } catch { /* transport already gone */ } }
    if (ws) { ws.onopen = ws.onclose = ws.onerror = ws.onmessage = null; ws.close(); ws = null; }
    if (dc) { dc.onopen = dc.onclose = dc.onerror = dc.onmessage = null; dc.close(); dc = null; }
    if (track) { track.onmute = track.onunmute = track.onended = null; track.stop(); track = null; }
    if (pc) { pc.ontrack = pc.ondatachannel = pc.oniceconnectionstatechange = pc.onconnectionstatechange = null; pc.close(); pc = null; }
    receiver = null; screen.pause(); screen.srcObject = null;
    join.disabled = leave.disabled = toggle.disabled = true; screen.dataset.ready = "false";
    if (touchPreference) touchPreference.disabled = true;
    show(END_REASONS.has(reason) && reason !== "invalid" ? "closed" : "error",
      reason === "network" && everConnected ? "interrupted" : reason, reason);
    view.close();
  }
  function awaitFrame() {
    if (phase === "dead" || !track || frameID !== null || hasFrame) return;
    frameID = screen.requestVideoFrameCallback((_time, meta) => {
      frameID = null; if (phase === "dead" || !track) return;
      // This callback is for a frame submitted to the compositor, not merely
      // metadata, ICE success, a loaded event, or a peer claiming readiness.
      hasFrame = meta.presentedFrames > 0 && meta.width > 0 && meta.height > 0 &&
        screen.videoWidth > 0 && screen.videoHeight > 0 && screen.readyState >= 2 && !screen.paused && !track.muted;
      if (!hasFrame) awaitFrame(); refresh();
    });
  }
  function lostFrame() {
    if (phase === "dead") return;
    hasFrame = false; input.stop(); refresh(); awaitFrame();
  }
  function receiveTrack(e) {
    if (phase === "dead") return;
    if ((phase !== "apply" && phase !== "stream") || e.transceiver !== receiver || track || e.track.kind !== "video") { finish("protocol"); return; }
    track = e.track; track.onended = () => finish("network"); track.onmute = lostFrame; track.onunmute = awaitFrame;
    screen.srcObject = new win.MediaStream([track]);
    screen.play().catch(() => finish("network")); awaitFrame();
  }
  async function offer(iceServers) {
    phase = "gather"; deadline(45_000, "timeout"); show("connecting", "preparing");
    const peer = new win.RTCPeerConnection({ iceServers, iceCandidatePoolSize: 0, bundlePolicy: "max-bundle" });
    pc = peer; peer.ontrack = receiveTrack;
    peer.ondatachannel = e => { e.channel.close(); finish("protocol"); };
    const stateChanged = () => {
      if ([peer.connectionState, peer.iceConnectionState].some(s => s === "failed" || s === "closed" || s === "disconnected")) finish("network");
      else refresh();
    };
    peer.onconnectionstatechange = peer.oniceconnectionstatechange = stateChanged;
    receiver = peer.addTransceiver("video", { direction: "recvonly" });
    let h264;
    if (receiver.setCodecPreferences && win.RTCRtpReceiver?.getCapabilities) {
      h264 = win.RTCRtpReceiver.getCapabilities("video")?.codecs.filter(c => c.mimeType.toLowerCase() === "video/h264");
      if (!h264?.length) { finish("browser"); return; }
      receiver.setCodecPreferences(h264);
    }
    dc = peer.createDataChannel("ogv-input-v1", { ordered: true }); // reliable: no lifetime/retransmit limit
    dc.onopen = refresh; dc.onclose = dc.onerror = () => finish("network"); dc.onmessage = () => finish("protocol");
    const original = await peer.createOffer(); if (phase !== "gather") return;
    await setReceiveOffer(win, peer, original, h264, () => phase === "gather"); if (phase !== "gather") return;
    await gather(peer, life.signal); if (phase !== "gather") return;
    const sdp = peer.localDescription?.sdp;
    if (peer.localDescription?.type !== "offer" || !boundedSDP(sdp)) throw Error();
    const mac = await sign(win.crypto.subtle, key, "offer", room, sdp); if (phase !== "gather") return;
    phase = "offered"; signalSend({ type: "offer", sdp, mac });
  }
  async function acceptAnswer(p) {
    phase = "verify";
    // Authenticate verbatim SDP before giving it to the browser for parsing/ICE.
    const ok = await verifyAnswer(win.crypto.subtle, key, room, p.sdp, p.mac); if (phase !== "verify") return;
    if (!ok) { finish("auth"); return; }
    phase = "apply"; key = null; room = "";
    await pc.setRemoteDescription({ type: "answer", sdp: p.sdp }); if (phase !== "apply") return;
    phase = "stream"; refresh();
  }
  async function message(raw) {
    if (phase === "dead") return;
    const p = wirePacket(raw);
    if (fields(p, ["type", "reason"]) && p.type === "end" && END_REASONS.has(p.reason)) { finish(p.reason, false); return; }
    if (joined && fields(p, ["type"]) && p.type === "pong") return;
    if (phase === "joined" && fields(p, ["type"]) && p.type === "waiting") {
      phase = "pending"; deadline(90_000, "timeout"); show("waiting", "waiting"); return;
    }
    if (phase === "pending" && p.type === "approved" && fields(p, ["type", "iceServers"])) {
      if (!deviceForeground()) return;
      await offer(iceList(p.iceServers, mode === "loopback")); return;
    }
    if (phase === "offered" && p.type === "answer" && fields(p, ["type", "sdp", "mac"]) && boundedSDP(p.sdp)) {
      await acceptAnswer(p); return;
    }
    throw Error();
  }
  function updateDeviceField() {
    if (phase !== "entry") return;
    const id = deviceID(idField.value), invalid = !!idField.value && !id;
    join.disabled = cooling || !id;
    idField.setAttribute("aria-invalid", String(invalid));
    if (idHint) idHint.textContent = invalid ? "请输入首位不是 0 的 9 位数字，例如 123 456 789。" : ID_HINT;
  }
  function deviceEntry(detail) {
    phase = "entry"; deviceForm.hidden = false; idField.disabled = false; leave.disabled = true;
    updateDeviceField(); show("idle", detail);
  }
  function resetDevice(tx, detail) {
    if (pendingDevice !== tx) return;
    pendingDevice = null; tx.abort.abort(); withdraw(win, tx); win.clearTimeout(alarm);
    cooling = detail === "deviceRate"; view.resetEntry(); deviceEntry(detail);
    if (cooling) alarm = win.setTimeout(() => {
      if (phase === "entry") { cooling = false; updateDeviceField(); show("idle", "deviceRetry"); }
    }, COOLDOWN_MS); // Re-enable the button, never retry automatically.
  }
  async function startDevice(id) {
    const tx = { abort: new AbortController(), directory: null, receipt: null, privateKey: null };
    const { signal } = tx.abort; pendingDevice = tx;
    phase = "directory"; idField.disabled = join.disabled = true; deviceForm.hidden = true; leave.disabled = false;
    show("connecting", "deviceSending");
    const limit = ms => { win.clearTimeout(alarm); alarm = win.setTimeout(() => resetDevice(tx, "deviceTimeout"), ms); };
    limit(12_000);
    let cfg;
    try { cfg = await siteConfig(win, mode, signal); }
    catch { resetDevice(tx, "deviceDeployment"); return; }
    if (signal.aborted || !deviceForeground()) return;
    if (!cfg.directory) { resetDevice(tx, "deviceDeployment"); return; }
    tx.directory = cfg.directory;
    let opened;
    try {
      opened = await requestInvite(win, signal, tx, id, () => { limit(90_000); show("waiting", "deviceWaiting"); });
    } catch (err) {
      resetDevice(tx, err === RATE_LIMIT ? "deviceRate" : err === NO_ROUTE ? "deviceDeployment" :
        err === UNAVAILABLE ? "deviceUnavailable" : "deviceNetwork"); return;
    }
    if (signal.aborted) { opened?.rawKey.fill(0); return; }
    if (!opened) { resetDevice(tx, "deviceNetwork"); return; }
    if (!deviceForeground()) { opened.rawKey.fill(0); return; }
    // The same explicit gesture requested this invitation. Do not prompt for a second
    // viewer click or interpret directory delivery as approval. The normal broker gate follows.
    pendingDevice = null; tx.abort.abort(); idField.value = ""; invite = opened;
    await start(cfg.endpoint);
  }
  async function start(configuredEndpoint = null) {
    phase = "opening"; join.disabled = true; leave.disabled = false;
    show("connecting", configuredEndpoint ? "deviceAccepted" : "connecting"); deadline(15_000, "timeout");
    try { endpoint = configuredEndpoint ?? (await siteConfig(win, mode, life.signal)).endpoint; }
    catch { finish("deployment", false); return; }
    if (phase !== "opening") return;
    const initial = invite; invite = null;
    const imported = await importSecret(win.crypto.subtle, initial.rawKey); if (phase !== "opening") return;
    key = imported; room = initial.room;
    const proof = await sign(win.crypto.subtle, key, "join", room, ""); if (phase !== "opening" || !deviceForeground()) return;
    firstPacket = { type: "join", room, ticket: initial.ticket, proof };
    ws = new win.WebSocket(endpoint);
    ws.onopen = () => {
      if (phase !== "opening" || !firstPacket || !deviceForeground()) return;
      try {
        phase = "joined"; signalSend(firstPacket); firstPacket = null; joined = true;
        heart = win.setInterval(() => { try { signalSend({ type: "ping" }); } catch { finish("network"); } }, 20_000);
      } catch { finish("network"); }
    };
    ws.onmessage = e => { message(e.data).catch(() => finish("protocol")); };
    ws.onerror = ws.onclose = () => finish("network", false);
  }
  function activatePrimary(e) {
    const trusted = e.isTrusted && !e.defaultPrevented; e.preventDefault();
    if (!trusted || join.disabled || doc.hidden || !doc.hasFocus()) return;
    if (phase === "idle" && invite) start().catch(() => finish("network"));
    else if (phase === "entry" && !cooling) {
      const id = deviceID(idField.value); if (id) startDevice(id).catch(() => finish("network"));
    }
  }
  // Handle the trusted button/Enter gesture, not requestSubmit() (which can emit a
  // browser-generated submit event without any user action). Never navigate with form data.
  join.addEventListener("click", activatePrimary);
  deviceForm?.addEventListener("submit", e => e.preventDefault());
  idField?.addEventListener("input", updateDeviceField);
  idField?.addEventListener("keydown", e => {
    if (phase !== "entry" || e.key !== "Enter") return;
    // Suppress implicit submit clicks from repeated/IME Enter as well as the one we handle.
    if (e.isComposing || e.repeat || e.keyCode === 229) { e.preventDefault(); return; }
    activatePrimary(e);
  });
  leave.addEventListener("click", e => { if (e.isTrusted && !leave.disabled) view.askEnd(); });
  win.addEventListener("pagehide", () => finish("closed"), { once: true });
  function leftForeground() {
    if (pendingDevice) resetDevice(pendingDevice, "devicePaused");
    else if (noInvite && ["opening", "joined", "pending"].includes(phase)) finish("closed");
  }
  // Visibility/focus may already be gone when an async reply wins the event queue.
  function deviceForeground() {
    if (!noInvite || (!doc.hidden && doc.hasFocus())) return true;
    leftForeground(); return false;
  }
  win.addEventListener("blur", leftForeground);
  doc.addEventListener("visibilitychange", () => { if (doc.hidden) leftForeground(); refresh(); });
  for (const name of ["waiting", "pause", "emptied"]) screen.addEventListener(name, lostFrame);
  screen.addEventListener("playing", awaitFrame); screen.addEventListener("error", () => finish("network"));
  if (!mode || win.top !== win.self) { fragment = ""; finish("secure", false); return; }
  bindDesktopLaunch({ win, doc }); // Receives no invitation or device-ID handoff material.
  try {
    const pending = resolveInvite(fragment, win.crypto?.subtle); fragment = "";
    const parsed = await pending;
    if (phase !== "boot") { parsed?.rawKey.fill(0); return; }
    invite = parsed;
  } catch { finish("browser", false); return; }
  // A damaged nonempty link must never become a device lookup.
  if (!noInvite && !invite) { finish("invalid", false); return; }
  if (noInvite && (!deviceForm || !idField)) { finish("noInvite", false); return; }
  if (!win.crypto?.subtle || !win.WebSocket || !win.RTCPeerConnection || !win.MediaStream ||
    typeof screen.requestVideoFrameCallback !== "function" || typeof screen.cancelVideoFrameCallback !== "function") { finish("browser", false); return; }
  const workspace = el("workspace"), caption = el("join-caption"), context = el("entry-context");
  if (workspace) workspace.dataset.entry = noInvite ? "device" : "invite";
  if (caption) caption.textContent = noInvite ? "请求连接" : "加入本次协助";
  if (context) context.textContent = noInvite ? "网页连接" : "一次性邀请";
  if (noInvite) { idField.value = ""; deviceEntry("deviceEntry"); return; }
  phase = "idle"; deadline(300_000, "expired"); show("idle", "idle"); join.disabled = false;
}
