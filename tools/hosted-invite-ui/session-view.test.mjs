import test from "node:test";
import assert from "node:assert/strict";
import { bindSessionView } from "../../web/hosted-invite/session-view.mjs";
import { screenPoint } from "../../web/hosted-invite/input.mjs";

// Private, in-memory DOM, resize and Fullscreen API fixtures. No browser, media or OS input.
const children = {
  "site-header": ["header-help"], main: ["workspace", "invite-guide"], "invite-guide": ["guide-title", "guide-close"],
  workspace: ["invite-card", "view-shell", "end-prompt"],
  "invite-card": ["invite-heading", "phase-label", "status", "session-actions"],
  "session-actions": ["join", "disconnect"],
  "tools-shell": ["session-tools", "tools-panel"], "session-tools": ["tools-caption"],
  "floating-actions": ["enable-input", "touch-mode"],
  "tools-panel": ["floating-actions", "zoom-out", "zoom-label", "zoom-in", "zoom-fit", "fullscreen", "expand-view", "fullscreen-hint", "stats-toggle", "network-panel"],
  "network-panel": ["metric-route", "metric-resolution", "metric-fps", "metric-bitrate", "metric-rtt", "metric-loss", "metric-buffer", "metric-decode"],
  "metric-bitrate": ["metric-rate"], "end-prompt": ["end-confirm", "end-cancel"],
  "view-shell": ["tools-shell", "stage", "virtual-controls"], stage: ["screen-surface"], "screen-surface": ["screen", "touch-pointer", "stage-placeholder"],
  "virtual-controls": ["virt-left", "virt-right", "virt-wheel-up", "virt-wheel-down", "virt-tab", "virt-enter", "virt-backspace", "virt-escape"],
};
function fixture({ fullscreen = "ok", omit = [] } = {}) {
  class Events {
    handlers = new Map();
    addEventListener(type, fn, options) {
      const list = this.handlers.get(type) ?? new Map(); list.set(fn, options === true || !!options?.capture); this.handlers.set(type, list);
    }
    removeEventListener(type, fn) { this.handlers.get(type)?.delete(fn); }
    fire(type, extra = {}) {
      const event = { isTrusted: true, target: this, defaultPrevented: false, stopped: false,
        preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, ...extra };
      const path = [this];
      if (this instanceof Node) { for (let p = this.parentElement; p; p = p.parentElement) path.push(p); path.push(doc); }
      for (const capture of [true, false]) for (const node of capture ? [...path].reverse() : path) {
        for (const [fn, useCapture] of node.handlers.get(type) ?? []) if (useCapture === capture) fn(event);
        if (event.stopped) return event;
      }
      return event;
    }
  }
  const win = new Events(), doc = new Events(), nodes = {}, changes = [], releases = [];
  const state = { armed: false, ends: 0, entries: 0, exits: 0, observerGone: false };
  class Node extends Events {
    dataset = {}; attrs = {}; disabled = false; hidden = false; inert = false; textContent = ""; parentElement = null;
    constructor(id) { super(); this.id = id; }
    setAttribute(k, v) { this.attrs[k] = v; }
    appendChild(node) { node.parentElement = this; return node; }
    contains(target) { for (let n = target; n; n = n.parentElement) if (n === this) return true; return false; }
    focus(opts) {
      assert.deepEqual(opts, { preventScroll: true });
      if (doc.activeElement !== this) { doc.activeElement = this; doc.fire("focusin", { target: this }); }
    }
  }
  for (const id of new Set([...Object.keys(children), ...Object.values(children).flat()])) if (!omit.includes(id)) nodes[id] = new Node(id);
  for (const [p, ids] of Object.entries(children)) for (const id of ids) if (nodes[id]) nodes[id].parentElement = nodes[p];
  doc.getElementById = id => nodes[id]; doc.fullscreenEnabled = fullscreen !== "blocked";
  if (fullscreen !== "missing") {
    nodes.workspace.requestFullscreen = async () => {
      state.entries++; if (fullscreen === "reject") throw Error("synthetic denial");
      if (fullscreen === "delayed") await new Promise(resolve => { state.authorize = resolve; });
      doc.fullscreenElement = nodes.workspace; doc.fire("fullscreenchange");
    };
    doc.exitFullscreen = async () => { state.exits++; doc.fullscreenElement = null; doc.fire("fullscreenchange"); };
  }
  win.visualViewport = new Events();
  win.ResizeObserver = class {
    constructor(cb) { state.resize = cb; } observe(node) { assert.equal(node, nodes.stage); }
    disconnect() { state.observerGone = true; }
  };
  const stage = nodes.stage;
  stage.style = { values: new Map(), setProperty(name, value) { this.values.set(name, value); } };
  Object.assign(stage, { clientWidth: 600, clientHeight: 400, scrollLeft: 0, scrollTop: 0 }); stage.dataset.zoom = "1";
  Object.defineProperties(stage, {
    scrollWidth: { get: () => Number(stage.dataset.zoom) * stage.clientWidth },
    scrollHeight: { get: () => Number(stage.dataset.zoom) * stage.clientHeight },
  });
  nodes.screen.getBoundingClientRect = () => ({ left: 20 - stage.scrollLeft, top: 40 - stage.scrollTop, width: stage.scrollWidth, height: stage.scrollHeight });
  const view = bindSessionView({ win, doc, release() { state.armed = false; releases.push(nodes["end-prompt"]?.hidden); },
    onStats(open) { changes.push(open); }, onEnd() { state.ends++; } });
  const press = (id, extras) => nodes[id].fire("click", extras);
  const open = () => { view.setPhase("connected"); view.setReady(true); press("session-tools"); };
  return { nodes, win, doc, state, changes, releases, view, press, open };
}

const tick = () => new Promise(resolve => setImmediate(resolve));
const metrics = ["route", "resolution", "fps", "rate", "rtt", "loss", "buffer", "decode"];
const samples = { width: 1280, height: 720, fps: 29.94, kbps: 1234, lossPct: 0, rttMs: 8.25, bufferMs: null, decodeMs: 3, route: "direct", transport: "udp" };

test("workspace only enters session with a connected phase and a displayed frame; headings and actions track both", () => {
  const { nodes: n, state, view, press } = fixture();
  const check = (phase, live, title, button) => {
    assert.equal(n.workspace.dataset.phase, phase); assert.equal(n.workspace.dataset.view, live ? "session" : "invite");
    assert.equal(n["invite-heading"].textContent, title); assert.equal(n.disconnect.textContent, button);
    assert.equal(n["session-tools"].disabled, !live); assert.equal(n.stage.tabIndex, live ? 0 : -1);
    assert.equal(n["tools-shell"].hidden, !live);
    assert.equal(n.disconnect.parentElement, live ? n["floating-actions"] : n["session-actions"]);
    if (!live) { press("session-tools"); assert.ok(n["tools-panel"].hidden && n["network-panel"].hidden); }
  };
  n.status.textContent = "由调用方提供，并非页面标题";
  check("idle", false, "远程协助邀请", "结束协助");
  view.setReady(true); check("idle", false, "远程协助邀请", "结束协助");
  view.setPhase("connecting"); check("connecting", false, "正在加入协助", "取消请求");
  view.setPhase("waiting", "waiting"); check("waiting", false, "等待对方确认", "取消请求");
  view.setReady(false); view.setPhase("connected"); check("connected", false, "准备远端画面", "取消请求");
  view.setReady(1); check("connected", false, "准备远端画面", "取消请求");
  view.setReady(true); check("connected", true, "共享画面", "结束协助"); assert.equal(state.armed, false);
  press("session-tools"); press("stats-toggle"); state.armed = true; view.setReady(false);
  check("connected", false, "准备远端画面", "取消请求"); assert.equal(state.armed, false);
  view.setPhase("waiting", "paused"); check("waiting", false, "等待恢复画面", "结束协助");
  view.setReady(true); check("waiting", false, "等待恢复画面", "结束协助");
  view.setPhase("connected", "connected"); check("connected", true, "共享画面", "结束协助");
  view.close(); view.setPhase("connected"); view.setReady(true); check("closed", false, "本次协助已结束", "结束协助");
  assert.equal(n.workspace.dataset.detail, undefined); assert.equal(n.status.textContent, "由调用方提供，并非页面标题");
});

test("update same-phase detail without mistaking media setup or recovery for pending approval", () => {
  const { nodes: n, view } = fixture();
  const check = (phase, detail, title, accepted = detail) => {
    view.setPhase(phase, detail);
    assert.equal(n["invite-heading"].textContent, title); assert.equal(n.workspace.dataset.detail, accepted);
    assert.equal(n.workspace.dataset.view, "invite");
  };
  check("connecting", "connecting", "正在加入协助"); check("connecting", "preparing", "正在建立协助连接");
  check("waiting", "deviceWaiting", "等待设备邀请"); check("idle", "deviceTimeout", "等待邀请超时");
  check("waiting", "waiting", "等待对方确认"); check("waiting", "first", "准备远端画面"); check("waiting", "paused", "等待恢复画面");
  for (const unknown of ["noInvite", "__proto__", "https://broker.invalid/private", {}, null]) {
    view.setPhase("waiting", unknown); assert.equal(n.workspace.dataset.detail, undefined); assert.equal(n["invite-heading"].textContent, "等待对方确认");
  }
  view.setPhase("waiting", "first"); view.setPhase("__proto__", "noInvite"); view.setPhase({}, "noInvite");
  assert.equal(n.workspace.dataset.detail, "first"); assert.equal(n.workspace.dataset.phase, "waiting");
  view.setPhase("waiting"); assert.equal(n.workspace.dataset.detail, undefined);
});

test("distinguish missing invite, genuine error, refusal and expiry; no late frame or stale message can revive any", () => {
  const cases = [
    ["error", "noInvite", "从邀请链接开始", "未打开邀请"], ["error", "invalid", "无法加入本次协助", "不可用"],
    ["closed", "denied", "对方未接受邀请", "已结束"], ["closed", "expired", "本次邀请已过期", "已结束"],
    ["closed", undefined, "本次协助已结束", "已结束"], ["error", undefined, "无法加入本次协助", "不可用"],
  ];
  for (const [phase, detail, title, badge] of cases) {
    const { nodes: n, view } = fixture(); view.setReady(true); view.setPhase(phase, detail);
    view.setPhase("idle", "idle"); view.setReady(true); view.setPhase("connected", "armed");
    assert.equal(n.workspace.dataset.phase, phase); assert.equal(n.workspace.dataset.view, "invite");
    assert.equal(n.workspace.dataset.detail, detail); assert.equal(n["invite-heading"].textContent, title);
    assert.equal(n["phase-label"].textContent, badge); assert.ok(n["session-tools"].disabled);
  }
});

test("standalone end confirmation still works when guide and presentation wrappers are absent", () => {
  const omit = ["site-header", "header-help", "invite-guide", "guide-title", "guide-close", "invite-card", "invite-heading"];
  const { nodes: n, view, state, press } = fixture({ omit }); view.setPhase("waiting", "first"); view.askEnd();
  assert.ok(!n["end-prompt"].hidden && n["session-actions"].inert); press("end-confirm"); assert.equal(state.ends, 1);
  view.close(); assert.ok(n["end-prompt"].hidden && !n["session-actions"].inert);
});

test("pending tools stay locked until a displayed frame; opening them never enables input", () => {
  const { nodes: n, state, releases, view, press } = fixture();
  assert.equal(n["phase-label"].textContent, "准备邀请"); assert.ok(n["session-tools"].disabled && n["tools-panel"].hidden);
  press("session-tools"); view.askEnd(); assert.equal(state.ends, 0);
  view.setPhase("waiting"); press("session-tools", { isTrusted: false }); assert.equal(n["tools-panel"].hidden, true);
  press("session-tools"); assert.ok(n["session-tools"].disabled && n["tools-panel"].hidden); assert.equal(n.stage.tabIndex,-1);
  for (const id of ["zoom-in", "zoom-out", "zoom-fit", "fullscreen"]) assert.equal(n[id].disabled, true);
  view.setPhase("connected"); assert.equal(n["zoom-in"].disabled, true);
  view.setReady(true); state.armed=true; press("session-tools"); assert.equal(state.armed,false); assert.equal(n.stage.tabIndex,0); assert.ok(!n["zoom-in"].disabled && !n["fullscreen"].disabled && n["zoom-out"].disabled);
  view.setReady(false); assert.ok(n["zoom-fit"].disabled); assert.equal(releases.length, 2);
  view.setPhase("error"); view.setPhase("connected"); view.setReady(true); press("session-tools");
  assert.ok(n["tools-panel"].hidden && n["session-tools"].disabled); assert.equal(n["phase-label"].textContent, "不可用");
});

test("outside, Escape and focus-away fold the toolbar, stop sampling and clear stale values", () => {
  const { nodes: n, doc, press, open, changes, view, releases, state } = fixture();
  open(); press("stats-toggle"); view.paintStats(samples); assert.deepEqual(changes, [true]);
  doc.fire("pointerdown", { target: n["stats-toggle"] }); assert.equal(n["network-panel"].hidden, false);
  doc.fire("pointerdown", { target: n.screen }); assert.deepEqual(changes, [true, false]); assert.equal(n["metric-rate"].textContent, "—");
  view.paintStats(samples); assert.equal(n["metric-rate"].textContent, "—");
  press("session-tools"); const before = releases.length; state.armed = true;
  const e = n["tools-panel"].fire("keydown", { key: "Escape" }); assert.ok(e.defaultPrevented);
  assert.equal(releases.length, before + 1); assert.equal(state.armed, false); assert.equal(doc.activeElement, n["session-tools"]);
  press("session-tools"); n.screen.focus({ preventScroll: true }); assert.equal(n["tools-panel"].hidden, true);
});

test("watching leaves Tab and native Enter activation local; focus in the open panel never reaches the video", () => {
  const { nodes: n, view, press, doc, state } = fixture();
  const handle = n["session-tools"], actions = n["tools-panel"], remote = [];
  n.screen.addEventListener("keydown", e => remote.push(e.key));
  n.stage.addEventListener("pointerdown", () => remote.push("pointer"));
  view.setPhase("connected"); view.setReady(true);
  // Preserve native Tab navigation. A focused <button> activates via a trusted click after Enter.
  assert.ok(!n.stage.fire("keydown", { key: "Tab", shiftKey: true }).defaultPrevented);
  handle.focus({ preventScroll: true });
  assert.ok(!handle.fire("keydown", { key: "Enter" }).defaultPrevented); press("session-tools");
  assert.ok(!actions.hidden && !state.armed); assert.equal(doc.activeElement, handle);
  assert.ok(!handle.fire("keydown", { key: "Tab" }).defaultPrevented);
  n["zoom-in"].focus({ preventScroll: true }); n["zoom-in"].fire("keydown", { key: "Enter" }); press("zoom-in");
  assert.equal(n.stage.dataset.zoom, "1.5"); assert.equal(doc.activeElement, n["zoom-in"]);
  n["zoom-in"].fire("keydown", { key: "Escape" }); assert.ok(actions.hidden); assert.equal(doc.activeElement, handle);
  handle.fire("pointerdown", { pointerType: "touch" }); press("session-tools"); assert.ok(!actions.hidden);
  assert.deepEqual(remote, []); assert.ok(!state.armed);
});

test("folded controls never sit in the video input path; Shift+Escape releases before the remote handler", () => {
  const { nodes: n, view, doc, state, press } = fixture(); const remote = [];
  const toggle = n["session-tools"], panel = n["tools-panel"];
  assert.ok(n["view-shell"].contains(toggle) && n["view-shell"].contains(panel));
  assert.ok(!n.stage.contains(toggle) && !n.stage.contains(panel) && !n.stage.contains(n["virtual-controls"]));
  n.screen.addEventListener("keydown", e => remote.push(e.key));
  n.stage.addEventListener("pointerdown", () => remote.push("pointer"));
  view.setReady(true); view.setPhase("connected", "armed"); state.armed = true;
  assert.equal(n["tools-caption"].textContent, "释放键鼠");
  const key = n.screen.fire("keydown", { key: "Escape", shiftKey: true });
  assert.ok(key.stopped && key.defaultPrevented && !state.armed); assert.deepEqual(remote, []);
  assert.equal(doc.activeElement, toggle); assert.ok(!panel.hidden); view.setPhase("connected", "connected");
  assert.equal(n["tools-caption"].textContent, "收起工具");
  n["zoom-in"].fire("pointerdown", { pointerType: "touch" }); press("zoom-in");
  assert.equal(n.stage.dataset.zoom, "1.5"); assert.deepEqual(remote, []);
  const escaped = n["zoom-in"].fire("keydown", { key: "Escape" });
  assert.ok(escaped.stopped && escaped.defaultPrevented && panel.hidden); assert.equal(doc.activeElement, toggle);
  assert.equal(n["tools-caption"].textContent, "会话工具");
  for (const event of [{key:"Escape"}, {key:"Escape",shiftKey:true,isTrusted:false}, {key:"Escape",shiftKey:true,defaultPrevented:true}]) {
    n.screen.fire("keydown", event); assert.ok(panel.hidden);
  }
});

test("rate, FPS, durations and candidate route display only validated values, not addresses", () => {
  const { nodes: n, press, open, changes, view } = fixture();
  open(); press("stats-toggle"); view.paintStats(samples);
  const values = () => metrics.map(k => n["metric-" + k].textContent);
  assert.deepEqual(values(), ["直连 · UDP", "1280 × 720", "29.9 fps", "1234 kbps", "8.3 ms", "0%", "—", "3 ms"]);
  view.paintStats({ route: "relay", transport: "tls", width: 0, height: 720, fps: 0, kbps: 0 });
  assert.deepEqual(values().slice(0, 4), ["中继 · TLS", "—", "0 fps", "0 kbps"]);
  view.paintStats({ route: "relay", transport: "127.0.0.1:5", address: "do not render", lossPct: -1 });
  assert.equal(n["metric-route"].textContent, "中继"); assert.equal(n["metric-route"].dataset.route, "relay");
  view.paintStats({ route: "127.0.0.1", transport: "tcp", fps: "8", kbps: Infinity, rttMs: NaN });
  assert.deepEqual(values(), metrics.map(() => "—")); assert.equal(n["metric-route"].dataset.route, "unknown");
  press("stats-toggle"); view.close(); assert.deepEqual(changes, [true, false]);
});

test("resize actual contain box at 1–3×, allow panning, keep the normalized screen position and reset offsets", () => {
  const { nodes: n, state, view, press, open } = fixture(); open();
  Object.assign(n.screen, { videoWidth: 900, videoHeight: 1600 }); n.screen.fire("resize");
  assert.equal(n.stage.style.values.get("--frame-ratio"), String(9 / 16));
  n.screen.videoWidth = 0; n.screen.fire("resize"); assert.equal(n.stage.style.values.get("--frame-ratio"), String(9 / 16));
  const { stage, screen } = n;
  for (const z of [1.5, 2, 2.5, 3]) {
    state.armed = true; press("zoom-in"); assert.equal(state.armed, false);
    assert.equal(Number(stage.dataset.zoom), z); assert.equal(stage.scrollWidth, stage.clientWidth * z);
    assert.equal(stage.scrollLeft, (stage.scrollWidth - stage.clientWidth) / 2); assert.equal(stage.scrollTop, (stage.scrollHeight - stage.clientHeight) / 2);
  }
  press("zoom-in"); assert.equal(n["zoom-in"].disabled, true); assert.equal(n["zoom-label"].textContent, "3×");
  stage.scrollLeft = 270; stage.scrollTop = 370; state.armed = true; stage.fire("scroll"); assert.equal(state.armed, false);
  // 1800 × 1200 box on a scrolled stage, 1600 × 900 source → 93.75 px top/bottom bars.
  const rect = screen.getBoundingClientRect(), imageHeight = rect.width * 9 / 16;
  const x = rect.left + rect.width / 3, y = rect.top + (rect.height - imageHeight) / 2 + imageHeight / 2;
  assert.equal(screenPoint(rect, 1600, 900, x, rect.top + 1), null);
  assert.deepEqual(screenPoint(rect, 1600, 900, x, y), { x: 21845, y: 32768 });
  press("zoom-out"); assert.equal(stage.dataset.zoom, "2.5"); press("zoom-fit");
  assert.equal(stage.dataset.zoom, "1"); assert.equal(stage.scrollLeft, 0); assert.equal(stage.scrollTop, 0);
  press("zoom-in"); view.setReady(false); assert.equal(stage.dataset.zoom, "1"); assert.equal(stage.scrollLeft, 0); assert.equal(n["zoom-in"].disabled, true);
});

test("element, source and viewport resize release; repeated stable layout and post-close events do not", () => {
  const { nodes: n, state, win, releases, view, open } = fixture(); open();
  const before = releases.length; state.resize(); assert.equal(releases.length, before);
  n.stage.clientWidth = 420; state.resize(); n.screen.fire("resize"); win.fire("resize"); win.visualViewport.fire("resize");
  assert.equal(releases.length, before + 4); view.close(); assert.equal(state.observerGone, true); const ended = releases.length;
  win.fire("resize"); n.screen.fire("resize"); n.stage.fire("scroll"); state.resize(); view.close(); assert.equal(releases.length, ended);
});

test("trusted fullscreen enter, browser/user exit; no automatic entry or arming", async () => {
  const { nodes: n, state, doc, press, open } = fixture(); open();
  assert.equal(state.entries, 0); press("fullscreen", { isTrusted: false }); assert.equal(state.entries, 0);
  state.armed = true; press("fullscreen"); assert.equal(state.armed, false); await tick();
  assert.equal(doc.fullscreenElement, n.workspace); assert.equal(n.fullscreen.attrs["aria-pressed"], "true"); assert.equal(n.fullscreen.textContent, "退出全屏");
  assert.ok(n["tools-panel"].hidden && !n["tools-shell"].hidden && n.workspace.contains(n["session-tools"]));
  state.armed = true; press("fullscreen"); await tick(); assert.equal(state.exits, 0, "collapsed button cannot activate");
  press("session-tools"); press("fullscreen"); await tick(); assert.equal(state.exits, 1); assert.equal(state.armed, false);
  assert.equal(n.fullscreen.attrs["aria-pressed"], "false"); assert.ok(n["tools-panel"].hidden);
  press("session-tools"); press("fullscreen"); await tick();
  state.armed = true; doc.fullscreenElement = null; doc.fire("fullscreenchange");
  assert.equal(n.fullscreen.textContent, "全屏"); assert.equal(state.armed, false);
  assert.equal(doc.activeElement, n["session-tools"]);
});

test("window expansion releases control and resets on Escape or video loss", () => {
  const { nodes: n, doc, state, view, press, open } = fixture({ fullscreen: "missing" });
  open();
  assert.equal(n["expand-view"].hidden, false);
  state.armed = true;
  press("expand-view");
  assert.equal(n.workspace.dataset.expanded, "true");
  assert.equal(state.armed, false);
  doc.fire("keydown", { key: "Escape", isTrusted: true });
  assert.equal(n.workspace.dataset.expanded, undefined);
  press("session-tools"); press("expand-view");
  assert.equal(n.workspace.dataset.expanded, "true");
  view.setReady(false);
  assert.equal(n.workspace.dataset.expanded, undefined);
});

test("a denied request offers expansion without consuming Escape during control", async () => {
  const { nodes: n, doc, view, press, open } = fixture({ fullscreen: "reject" });
  open();
  assert.equal(n["expand-view"].hidden, true);
  press("fullscreen"); await tick();
  assert.equal(n["expand-view"].hidden, false);
  press("expand-view");
  view.setPhase("connected", "armed");
  doc.fire("keydown", { key: "Escape", isTrusted: true });
  assert.equal(n.workspace.dataset.expanded, "true");
  view.resetEntry();
  assert.equal(n.workspace.dataset.expanded, undefined);
});

test("missing/blocked/rejected fullscreen stays in-window; late fulfillment after close exits our workspace only", async () => {
  for (const mode of ["missing", "blocked", "reject"]) {
    const { nodes: n, doc, state, press, open } = fixture({ fullscreen: mode }); open(); press("fullscreen"); await tick();
    assert.ok(!doc.fullscreenElement); assert.equal(n.fullscreen.attrs["aria-pressed"], "false"); assert.match(n["fullscreen-hint"].textContent, /窗口/);
    assert.equal(state.entries, mode === "reject" ? 1 : 0); assert.equal(n.fullscreen.disabled, mode !== "reject");
    press("zoom-in"); assert.equal(n.stage.dataset.zoom, "1.5");
  }
  const h = fixture({ fullscreen: "delayed" }); h.open(); h.press("fullscreen"); h.press("fullscreen"); assert.equal(h.state.entries, 1);
  h.view.close(); h.state.authorize(); await tick(); assert.equal(h.doc.fullscreenElement, null); assert.equal(h.state.exits, 1);
  for (const mode of ["ok", "delayed"]) {
    const h = fixture({ fullscreen: mode }); h.open(); h.press("fullscreen"); h.view.setReady(false);
    if (mode === "delayed") h.state.authorize(); await tick();
    assert.equal(h.doc.fullscreenElement, null); assert.equal(h.state.exits, 1); assert.ok(h.nodes["tools-shell"].hidden);
  }
  const restored = fixture({ fullscreen: "delayed" }); restored.open(); restored.press("fullscreen");
  restored.view.setReady(false); restored.view.setReady(true); restored.state.authorize(); await tick();
  assert.equal(restored.doc.fullscreenElement, null, "recovery needs a fresh fullscreen gesture");
  assert.equal(restored.state.exits, 1); assert.equal(restored.doc.activeElement, restored.nodes["session-tools"]);
  const other = fixture(); other.doc.fullscreenElement = {}; other.view.close(); assert.equal(other.state.exits, 0);
});

test("end prompt releases, traps focus with Cancel first, blocks background and needs explicit trusted confirmation", () => {
  const { nodes: n, releases, changes, state, doc, view, press, open } = fixture(); open(); press("stats-toggle"); view.paintStats(samples);
  press("header-help"); assert.ok(!n["invite-guide"].hidden); assert.equal(doc.activeElement, n["guide-title"]);
  state.armed = true; view.askEnd(); assert.equal(state.armed, false); assert.equal(releases.at(-1), false); assert.equal(state.ends, 0);
  assert.deepEqual(changes, [true, false]); assert.ok(n["tools-panel"].hidden && n["network-panel"].hidden);
  for (const id of ["site-header", "invite-card", "tools-shell", "view-shell", "invite-guide"]) assert.equal(n[id].inert, true);
  assert.ok(n["invite-card"].contains(n["session-actions"]) && n["invite-guide"].hidden);
  const count = releases.length; press("header-help"); press("guide-close");
  assert.ok(!doc.fire("keydown", { key: "Escape" }).defaultPrevented);
  assert.ok(n["invite-guide"].hidden && !n["end-prompt"].hidden); assert.equal(releases.length, count); assert.equal(doc.activeElement, n["end-cancel"]);
  n.screen.focus({ preventScroll: true }); assert.equal(doc.activeElement, n["end-cancel"]);
  let key = n["end-prompt"].fire("keydown", { key: "Tab" }); assert.ok(key.defaultPrevented); assert.equal(doc.activeElement, n["end-confirm"]);
  key = n["end-prompt"].fire("keydown", { key: "Tab", shiftKey: true }); assert.ok(key.defaultPrevented); assert.equal(doc.activeElement, n["end-cancel"]);
  press("end-confirm", { isTrusted: false }); press("session-tools"); assert.ok(n["tools-panel"].hidden); assert.equal(state.ends, 0);
  n["end-prompt"].fire("keydown", { key: "Escape" }); assert.equal(n["end-prompt"].hidden, true); assert.equal(releases.at(-1), true); assert.equal(state.ends, 0);
  for (const id of ["site-header", "invite-card", "tools-shell", "view-shell", "invite-guide"]) assert.equal(n[id].inert, false); assert.equal(doc.activeElement, n.disconnect);
  assert.ok(!n["tools-shell"].hidden && !n["tools-panel"].hidden && n["tools-panel"].contains(doc.activeElement));
  view.askEnd(); press("end-cancel"); assert.equal(state.armed, false); assert.equal(state.ends, 0);
  view.askEnd(); press("end-confirm"); press("end-confirm"); press("end-cancel"); view.askEnd(); assert.equal(state.ends, 1);
  view.close(); assert.ok(n["end-prompt"].hidden && n["end-confirm"].disabled); assert.equal(n["view-shell"].inert, false);
});

test("legacy five-element DOM preserves explicit end; incomplete dialog fails closed; externally closed round cannot resurrect", () => {
  const h = fixture({ omit: ["end-prompt", "end-confirm", "end-cancel"] }); h.view.setPhase("connecting"); h.view.askEnd(); h.view.askEnd(); assert.equal(h.state.ends, 1);
  const partial = fixture({ omit: ["end-confirm"] }); partial.view.setPhase("waiting"); partial.view.askEnd(); assert.equal(partial.state.ends, 0);
  const w = fixture(); w.open(); w.press("stats-toggle"); w.press("zoom-in"); w.view.paintStats(samples); w.view.askEnd(); w.view.setPhase("closed");
  assert.ok(w.nodes["end-prompt"].hidden && w.nodes["tools-panel"].hidden);
  for (const id of ["session-tools", "stats-toggle", "zoom-in", "zoom-out", "zoom-fit", "fullscreen", "end-cancel", "end-confirm"]) assert.equal(w.nodes[id].disabled, true);
  w.view.setPhase("connected"); w.view.setReady(true); w.view.paintStats(samples); w.view.askEnd(); w.press("end-confirm");
  assert.equal(w.nodes.stage.dataset.zoom, "1"); assert.equal(w.state.ends, 0); assert.equal(w.nodes["phase-label"].textContent, "已结束");
  assert.deepEqual(w.changes, [true, false]); for (const k of metrics) assert.equal(w.nodes["metric-" + k].textContent, "—");
});
