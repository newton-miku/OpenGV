// Local presentation only: the caller owns admission, RTC, first-frame readiness and input.
const labels = { idle: "准备邀请", connecting: "连接中", waiting: "等待中", connected: "正在协助", closed: "已结束", error: "不可用" };
const headings = { idle: "远程协助邀请", connecting: "正在加入协助", waiting: "等待对方确认", connected: "准备远端画面", closed: "本次协助已结束", error: "无法加入本次协助" };
// The same reported phase can mean waiting for approval, the first frame, or video recovery.
const details = {
  idle: ["idle", "deviceEntry", "deviceCancelled", "deviceEnded", "deviceUnavailable", "deviceRate", "deviceRetry", "deviceDeployment", "devicePaused", "deviceNetwork", "deviceTimeout", "browser"],
  connecting: ["connecting", "preparing", "deviceSending", "deviceAccepted"], waiting: ["waiting", "first", "paused", "deviceWaiting", "deviceAccepted"], connected: ["connected", "armed"],
  closed: ["closed", "denied", "expired", "busy"],
  error: ["noInvite", "invalid", "timeout", "network", "interrupted", "protocol", "auth", "browser", "secure", "deployment"],
};
const detailHeadings = {
  deviceEntry: "连接远程设备", deviceSending: "发送连接请求", deviceWaiting: "等待设备邀请", deviceAccepted: "正在连接远程设备",
  deviceCancelled: "请求已取消", devicePaused: "请求已取消", deviceEnded: "本次协助已结束", deviceUnavailable: "本次请求未能连接",
  deviceTimeout: "等待邀请超时", deviceRate: "请稍候再试", deviceRetry: "连接远程设备", deviceDeployment: "设备 ID 连接尚不可用", deviceNetwork: "无法联系连接服务",
  preparing: "正在建立协助连接", first: "准备远端画面", paused: "等待恢复画面",
  noInvite: "从邀请链接开始", denied: "对方未接受邀请", expired: "本次邀请已过期",
};
const placeholders = { idle: "加入邀请后，由对方在本机确认", connecting: "正在建立本次连接", waiting: "等待可显示的远端画面", connected: "等待远端画面", closed: "本次协助已结束", error: "当前没有可用的画面" };
const empty = "—";
const valid = n => Number.isFinite(n) && n >= 0;
const measure = (n, unit) => valid(n) ? `${Number(n.toFixed(1))}${unit}` : empty;

// This local disclosure outlives the session. Its only callback releases input.
function bindInviteGuide({ win, doc, release, modalOpen }) {
  const el = id => doc.getElementById(id);
  const trigger = el("header-help"), guide = el("invite-guide"), title = el("guide-title"), close = el("guide-close");
  function show(open) {
    if (guide) guide.hidden = !open;
    trigger?.setAttribute("aria-expanded", String(open));
  }
  show(false);
  trigger?.setAttribute("aria-controls", "invite-guide");
  if (!trigger || !guide || !title || !close) return () => {};
  title.tabIndex = -1;
  let disposed = false;
  function reveal(node) {
    node.focus?.({ preventScroll: true });
    node.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }
  function change(open) {
    show(open);
    release(); // Can synchronously close the session or change its presentation.
    if (!disposed && !modalOpen() && guide.hidden === !open) reveal(open ? title : trigger);
  }
  const usable = (event, button) => event.isTrusted && !event.defaultPrevented && !modalOpen() && !button.hidden && !button.disabled;
  function toggle(event) { if (usable(event, trigger)) change(guide.hidden); }
  function dismiss(event) { if (!guide.hidden && usable(event, close)) change(false); }
  function keydown(event) {
    if (!guide.hidden && !modalOpen() && event.isTrusted && !event.defaultPrevented && event.key === "Escape") {
      event.preventDefault(); change(false);
    }
  }
  function dispose() {
    disposed = true; show(false);
    for (const [node, name, fn] of listeners) node.removeEventListener(name, fn);
  }
  const listeners = [[trigger, "click", toggle], [close, "click", dismiss], [doc, "keydown", keydown], [win, "pagehide", dispose]];
  for (const [node, name, fn] of listeners) node.addEventListener(name, fn);
  return function collapse() {
    if (guide.hidden) return;
    const ownsFocus = guide.contains?.(doc.activeElement);
    show(false);
    if (ownsFocus && !modalOpen()) reveal(trigger);
  };
}

export function bindSessionView({ win, doc, release, onStats, onEnd }) {
  const el = id => doc.getElementById(id);
  const root = el("workspace"), stage = el("stage"), screen = el("screen");
  const tools = el("session-tools"), panel = el("tools-panel"), stats = el("stats-toggle"), network = el("network-panel");
  const toolsShell = el("tools-shell"), entryActions = el("session-actions"), floatingActions = el("floating-actions");
  const minus = el("zoom-out"), plus = el("zoom-in"), fit = el("zoom-fit"), full = el("fullscreen");
  const prompt = el("end-prompt"), cancel = el("end-cancel"), confirm = el("end-confirm"), leave = el("disconnect");
  const heading = el("invite-heading");
  const background = [el("site-header"), el("invite-card") ?? el("session-actions"), el("tools-shell"), el("view-shell"), el("invite-guide")].filter(Boolean);
  const metricIds = ["route", "resolution", "fps", "rate", "rtt", "loss", "buffer", "decode"];
  const metrics = Object.fromEntries(metricIds.map(k => [k, el("metric-" + k)]));
  const cleanup = [];
  let phase = "idle", detail = "", ready = false, dead = false, toolsOpen = false, statsOpen = false, asking = false;
  let polling = false, endRequested = false, zoom = 1, fullPending = false, fullNote = "", observer, generation = 0;
  const collapseGuide = bindInviteGuide({ win, doc, release, modalOpen: () => asking });
  const active = () => !dead && ["connecting", "waiting", "connected"].includes(phase);
  const expand = el("expand-view");
  let expanded = false;
  const canFull = () => typeof root?.requestFullscreen === "function" && typeof doc.exitFullscreen === "function" && doc.fullscreenEnabled !== false;
  const ownsFull = () => !!root && doc.fullscreenElement === root;
  let wasInFull = ownsFull();
  const text = (node, value) => { if (node && node.textContent !== value) node.textContent = value; };
  const disable = (node, yes) => { if (node) node.disabled = yes; };
  const hide = (node, yes) => { if (node) node.hidden = yes; };
  const focus = node => node?.focus?.({ preventScroll: true });
  function listen(target, name, handler, options) {
    if (!target?.addEventListener) return;
    target.addEventListener(name, handler, options);
    cleanup.push(() => target.removeEventListener(name, handler, options));
  }
  function click(button, action) {
    listen(button, "click", e => { if (!dead && e.isTrusted && !e.defaultPrevented && !button.disabled) action(); });
  }

  function clearStats() {
    for (const node of Object.values(metrics)) text(node, empty);
    if (metrics.route) metrics.route.dataset.route = "unknown";
  }
  function paintStats(v) {
    if (!polling || !v) { clearStats(); return; }
    const route = ["direct", "relay"].includes(v.route) ? v.route : "unknown";
    const protocol = ["udp", "tcp", "tls"].includes(v.transport) ? " · " + v.transport.toUpperCase() : "";
    if (metrics.route) metrics.route.dataset.route = route;
    text(metrics.route, route === "unknown" ? empty : (route === "direct" ? "直连" : "中继") + protocol);
    const dimension = n => Number.isSafeInteger(n) && n > 0;
    text(metrics.resolution, dimension(v.width) && dimension(v.height) ? `${v.width} × ${v.height}` : empty);
    text(metrics.fps, measure(v.fps, " fps")); text(metrics.rate, measure(v.kbps, " kbps"));
    text(metrics.rtt, measure(v.rttMs, " ms")); text(metrics.loss, measure(v.lossPct, "%"));
    text(metrics.buffer, measure(v.bufferMs, " ms")); text(metrics.decode, measure(v.decodeMs, " ms"));
  }

  function syncFrameRatio() {
    const w = screen?.videoWidth, h = screen?.videoHeight;
    if (Number.isFinite(w) && w > 0 && Number.isFinite(h) && h > 0) stage?.style?.setProperty("--frame-ratio", String(w / h));
  }

  function render() {
    const live = active(), usable = live && ready && phase === "connected";
    if (!usable) toolsOpen = statsOpen = false;
    const open = usable && toolsOpen && !asking, watchingStats = open && statsOpen;
    // The cancellation button has one trusted listener. Keep that same node on the entry card until a frame is usable.
    const leaveGroup = usable ? floatingActions : entryActions;
    if (leave && leaveGroup && leave.parentElement !== leaveGroup) leaveGroup.appendChild?.(leave);
    if (toolsShell) { toolsShell.hidden = !usable; toolsShell.inert = !usable || asking; }
    if (stage) stage.tabIndex = usable ? 0 : -1;
    if (root) {
      root.dataset.phase = phase; root.dataset.view = usable ? "session" : "invite";
      if (detail) root.dataset.detail = detail; else delete root.dataset.detail;
    }
    text(heading, usable ? "共享画面" : detailHeadings[detail] || headings[phase]);
    text(leave, live && !usable && detail !== "paused" ? "取消请求" : "结束协助");
    text(el("phase-label"), phase === "idle" && detail.startsWith("device") ? "设备 ID" : detail === "noInvite" ? "未打开邀请" : phase === "connected" && !usable ? "准备中" : labels[phase]);
    text(el("stage-placeholder"), placeholders[phase]);
    hide(panel, !open); tools?.setAttribute("aria-expanded", String(open)); disable(tools, !usable || asking);
    text(el("tools-caption"), detail === "armed" && usable ? "释放键鼠" : open ? "收起工具" : "会话工具");
    hide(network, !watchingStats); stats?.setAttribute("aria-expanded", String(watchingStats)); disable(stats, !open);
    hide(prompt, !asking); disable(cancel, !asking || endRequested); disable(confirm, !asking || endRequested);
    for (const node of background) node.inert = asking;
    disable(minus, !open || !ready || zoom <= 1); disable(plus, !open || !ready || zoom >= 3);
    disable(fit, !open || !ready); text(el("zoom-label"), `${zoom}×`);
    const inFull = ownsFull();
    if (!usable || inFull) expanded = false;
    if (root) {
      if (expanded) root.dataset.expanded = "true";
      else delete root.dataset.expanded;
    }
    const fallback = !inFull && (!canFull() || !!fullNote || expanded);
    hide(expand, !fallback);
    disable(expand, !open || !fallback || fullPending);
    expand?.setAttribute("aria-pressed", String(expanded));
    text(expand, expanded ? "还原窗口" : "铺满窗口");
    disable(full, !open || fullPending || (!ready && !inFull) || !canFull());
    full?.setAttribute("aria-pressed", String(inFull)); text(full, inFull ? "退出全屏" : "全屏");
    text(el("fullscreen-hint"), !open ? "" : fullNote || (canFull() ? "" : "此浏览器不支持工作台全屏，可继续在窗口内观看。"));
    if (polling !== watchingStats) {
      polling = watchingStats; if (!polling) clearStats(); onStats(polling);
    }
  }

  function position(next) {
    zoom = next;
    if (!stage) return;
    // Keep the viewport center anchored while zooming; reset scroll offsets at fit.
    const x = (stage.scrollLeft + stage.clientWidth / 2) / Math.max(1, stage.scrollWidth);
    const y = (stage.scrollTop + stage.clientHeight / 2) / Math.max(1, stage.scrollHeight);
    stage.dataset.zoom = String(zoom);
    stage.scrollLeft = zoom === 1 ? 0 : Math.max(0, x * stage.scrollWidth - stage.clientWidth / 2);
    stage.scrollTop = zoom === 1 ? 0 : Math.max(0, y * stage.scrollHeight - stage.clientHeight / 2);
  }
  function zoomTo(next) { release(); if (!active() || !ready) return; position(next); render(); }
  function fold(restoreFocus = false) {
    if (!toolsOpen) return;
    toolsOpen = statsOpen = false; render(); release();
    if (restoreFocus && !tools?.disabled) focus(tools);
  }
  function endOnce() {
    if (!active() || endRequested) return;
    endRequested = true; render(); onEnd();
  }
  function askEnd() {
    if (!active() || asking || endRequested) return;
    if (!prompt || !cancel || !confirm) {
      // Compatibility with the five-element embed. A partial dialog must never imply consent.
      release(); if (!prompt && !cancel && !confirm) endOnce(); return;
    }
    asking = true; collapseGuide(); toolsOpen = statsOpen = false;
    render(); release(); if (active() && asking) focus(cancel);
  }
  function cancelEnd() {
    if (!asking || endRequested) return;
    asking = false;
    // In-session Disconnect lives inside the panel; never restore focus to a hidden control.
    if (floatingActions?.contains(leave) && active() && ready) toolsOpen = true;
    render(); release(); if (active() && !asking && !leave?.disabled) focus(leave);
  }
  click(cancel, cancelEnd);
  click(confirm, () => { if (asking) endOnce(); });
  function inside(node, target) { return node === target || !!node?.contains?.(target); }
  listen(prompt, "keydown", e => {
    if (!asking || !e.isTrusted) return;
    if (e.key === "Escape") { e.preventDefault(); cancelEnd(); }
    if (e.key === "Tab") { e.preventDefault(); focus(doc.activeElement === cancel ? confirm : cancel); }
  });
  function openTools() {
    if (!tools || tools.disabled || toolsOpen) return;
    toolsOpen = true; render(); release();
    if (toolsOpen && !tools.disabled) focus(tools);
  }
  click(tools, () => { if (toolsOpen) fold(true); else openTools(); });
  // Reserve the existing release chord even while the focused video owns ordinary keys.
  listen(stage, "keydown", e => {
    if (e.isTrusted && !e.defaultPrevented && e.shiftKey && e.key === "Escape" && tools && !tools.disabled) {
      e.preventDefault(); e.stopPropagation(); openTools();
    }
    // Ctrl+Shift+F toggles fullscreen without opening the tools panel first.
    if (e.isTrusted && !e.defaultPrevented && e.ctrlKey && e.shiftKey && (e.key === "F" || e.key === "f") && !asking && canFull() && active() && ready && root) {
      e.preventDefault(); e.stopPropagation();
      if (!e.repeat) toggleFullscreen();
    }
  }, true);
  click(stats, () => { statsOpen = !statsOpen; render(); release(); });
  const outside = target => !inside(tools, target) && !inside(panel, target);
  listen(doc, "pointerdown", e => { if (e.isTrusted && toolsOpen && outside(e.target)) fold(); }, true);
  listen(doc, "focusin", e => {
    if (asking && !inside(prompt, e.target)) focus(cancel);
    else if (toolsOpen && outside(e.target)) fold();
  });
  const escapeTools = e => {
    if (e.isTrusted && !e.defaultPrevented && e.key === "Escape" && toolsOpen) { e.preventDefault(); e.stopPropagation(); fold(true); }
  };
  listen(tools, "keydown", escapeTools); listen(panel, "keydown", escapeTools);
  click(minus, () => zoomTo(Math.max(1, zoom - .5))); click(plus, () => zoomTo(Math.min(3, zoom + .5)));
  click(fit, () => zoomTo(1));

  function leaveFullscreen() {
    if (!ownsFull()) return;
    try { Promise.resolve(doc.exitFullscreen()).catch(() => {}); } catch { /* UA controls remain available. */ }
  }
  click(expand, () => {
    if (!ready || !active() || asking || ownsFull() || fullPending) return;
    release(); expanded = !expanded; fold(true); render();
  });
  listen(doc, "keydown", e => {
    if (!expanded || asking || toolsOpen || e.defaultPrevented || !e.isTrusted ||
        e.key !== "Escape" || e.shiftKey || detail === "armed") return;
    e.preventDefault(); expanded = false; render(); focus(tools);
  });
  click(full, toggleFullscreen);
  async function toggleFullscreen() {
    if (fullPending) return;
    release(); if (!active() || !ready || asking || !canFull()) return;
    const current = generation; fullNote = ""; fullPending = true; render();
    try {
      // Enter only from a trusted gesture; fullscreenElement, not the request, is authoritative.
      if (ownsFull()) await doc.exitFullscreen(); else await root.requestFullscreen();
    } catch {
      if (!dead && current === generation) fullNote = ownsFull() ? "未能退出全屏，请使用浏览器的退出全屏操作。" : "未能进入全屏，仍可在窗口内观看。";
    } finally {
      fullPending = false; if (dead || current !== generation) { leaveFullscreen(); if (!dead) render(); } else render();
    }
  }
  listen(doc, "fullscreenchange", () => {
    const inFull = ownsFull();
    if (dead || wasInFull === inFull) return;
    wasInFull = inFull; fullNote = ""; toolsOpen = statsOpen = false; render(); release();
    if (!active() || !ready) leaveFullscreen();
    else if (!asking && (inFull || !doc.fullscreenElement)) focus(tools);
  });
  // Moving the viewport (or changing its source dimensions) invalidates an armed pointer.
  const geometry = () => { if (active()) release(); };
  listen(stage, "scroll", geometry, { passive: true });
  listen(screen, "resize", () => { if (ready) syncFrameRatio(); geometry(); });
  listen(win, "resize", geometry); listen(win.visualViewport, "resize", geometry);
  if (stage && typeof win.ResizeObserver === "function") {
    let w = stage.clientWidth, h = stage.clientHeight;
    observer = new win.ResizeObserver(() => {
      if (w === stage.clientWidth && h === stage.clientHeight) return;
      w = stage.clientWidth; h = stage.clientHeight; geometry();
    });
    observer.observe(stage);
  }

  function setPhase(state, message = "") {
    if (dead || typeof state !== "string" || !Object.hasOwn(labels, state)) return;
    const next = details[state].includes(message) ? message : "";
    if (phase === state && detail === next) return;
    const enteringConnected = phase !== state && state === "connected";
    phase = state; detail = next;
    if (enteringConnected) collapseGuide();
    if (state === "closed" || state === "error") { close(); return; }
    render();
  }
  function setReady(value) {
    if (dead || ready === (value === true)) return;
    ready = value === true;
    if (!ready) { generation++; position(1); } // A recovered image cannot validate a stale fullscreen request.
    else { syncFrameRatio(); if (phase === "connected") collapseGuide(); }
    render(); if (!ready) { release(); leaveFullscreen(); }
  }
  // A device request is one transaction; the same trusted form can start a fresh one.
  // Drop all session state (including pending fullscreen and modal consent) before retry.
  function resetEntry() {
    if (dead) return;
    generation++; ready = toolsOpen = statsOpen = asking = endRequested = false; fullNote = "";
    phase = "idle"; detail = ""; collapseGuide(); position(1); render(); clearStats(); leaveFullscreen();
  }
  function close() {
    if (dead) return;
    dead = true; ready = toolsOpen = statsOpen = asking = false; fullNote = "";
    collapseGuide();
    if (phase !== "error" && phase !== "closed") { phase = "closed"; detail = ""; }
    for (const remove of cleanup.splice(0)) remove(); observer?.disconnect();
    position(1); render(); clearStats(); release(); leaveFullscreen();
  }
  clearStats(); render();
  return { setPhase, setReady, paintStats, askEnd, resetEntry, close };
}
