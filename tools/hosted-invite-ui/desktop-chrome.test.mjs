import test from "node:test";
import assert from "node:assert/strict";
import { bindSessionView } from "../../web/hosted-invite/session-view.mjs";
import { mount } from "../../web/hosted-invite/app.mjs";

// A local page with instrumented actions, no network, media or OS input.
function fakeDOM() {
  class Events {
    events = new Map(); dataset = {}; attrs = {}; hidden = false; disabled = false;
    addEventListener(name, fn) { const list = this.events.get(name) ?? new Set(); list.add(fn); this.events.set(name, list); }
    removeEventListener(name, fn) { this.events.get(name)?.delete(fn); }
    fire(name, props = {}) {
      const e = { target: this, isTrusted: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...props };
      for (const fn of this.events.get(name) ?? []) fn(e); return e;
    }
    setAttribute(k, v) { this.attrs[k] = v; }
  }
  const doc = new Events(), win = new Events(), ids = {}, scrolls = [], stats = [];
  const actions = { releases: 0, joins: 0, enables: 0, ends: 0, armed: false };
  for (const id of ["workspace", "invite-heading", "header-help", "invite-guide", "guide-title", "guide-close", "join", "enable-input", "disconnect", "status", "screen"]) {
    const node = ids[id] = new Events();
    node.focus = opts => { assert.deepEqual(opts, { preventScroll: true }); doc.activeElement = node; doc.fire("focusin", { target: node }); };
    node.scrollIntoView = opts => { assert.deepEqual(opts, { block: "nearest", inline: "nearest" }); scrolls.push(id); };
    node.click = () => node.fire("click", { isTrusted: false });
  }
  const trigger = ids["header-help"], guide = ids["invite-guide"], title = ids["guide-title"], dismiss = ids["guide-close"];
  guide.contains = node => [guide, title, dismiss].includes(node);
  doc.getElementById = id => ids[id];
  return { win, doc, ids, trigger, guide, title, dismiss, actions, scrolls, stats };
}

function fakePage() {
  const page = fakeDOM(), { win, doc, ids, actions, stats } = page;
  ids.join.addEventListener("click", () => actions.joins++);
  ids["enable-input"].addEventListener("click", () => { actions.enables++; actions.armed = true; });
  const view = bindSessionView({ win, doc, release() { actions.armed = false; actions.releases++; actions.onRelease?.(); },
    onEnd() { actions.ends++; }, onStats(open) { stats.push(open); } });
  return { ...page, view };
}

test("help is collapsed initially; trusted open, Close and Escape release input and move focus locally", () => {
  const { doc, ids, guide, trigger, title, dismiss, actions, scrolls, stats } = fakePage();
  assert.ok(guide.hidden); assert.equal(trigger.attrs["aria-controls"], "invite-guide");
  assert.equal(trigger.attrs["aria-expanded"], "false"); assert.equal(title.tabIndex, -1);
  actions.armed = true; trigger.fire("click");
  assert.ok(!guide.hidden); assert.equal(trigger.attrs["aria-expanded"], "true");
  assert.equal(actions.armed, false); assert.equal(doc.activeElement, title);
  actions.armed = true; dismiss.fire("click");
  assert.ok(guide.hidden); assert.equal(trigger.attrs["aria-expanded"], "false");
  assert.equal(actions.armed, false); assert.equal(doc.activeElement, trigger);
  trigger.fire("click"); actions.armed = true;
  assert.ok(doc.fire("keydown", { key: "Escape" }).defaultPrevented); assert.ok(guide.hidden);
  assert.equal(doc.activeElement, trigger); assert.equal(actions.armed, false);
  assert.ok(!doc.fire("keydown", { key: "Escape" }).defaultPrevented);
  trigger.fire("click"); trigger.fire("click"); assert.ok(guide.hidden);
  assert.deepEqual(scrolls, ["guide-title", "header-help", "guide-title", "header-help", "guide-title", "header-help"]);
  assert.deepEqual([actions.joins, actions.enables, actions.ends, actions.releases], [0, 0, 0, 6]);
  assert.deepEqual(stats, []); assert.equal(ids.workspace.dataset.view, "invite");
});

test("synthetic, consumed, hidden or disabled controls cannot alter help or input", () => {
  const { doc, guide, trigger, title, dismiss, actions } = fakePage();
  actions.armed = true; trigger.click(); trigger.fire("click", { defaultPrevented: true });
  trigger.disabled = true; trigger.fire("click"); trigger.disabled = false;
  trigger.hidden = true; trigger.fire("click"); trigger.hidden = false;
  dismiss.fire("click"); assert.ok(guide.hidden && actions.armed); assert.equal(actions.releases, 0);
  trigger.fire("click"); actions.armed = true;
  dismiss.click(); dismiss.disabled = true; dismiss.fire("click"); dismiss.disabled = false;
  dismiss.hidden = true; dismiss.fire("click"); dismiss.hidden = false;
  doc.fire("keydown", { key: "Escape", isTrusted: false }); doc.fire("keydown", { key: "Escape", defaultPrevented: true });
  doc.fire("keydown", { key: "Enter" }); assert.ok(!guide.hidden && actions.armed); assert.equal(doc.activeElement, title);
  assert.deepEqual([actions.releases, actions.joins, actions.enables, actions.ends], [1, 0, 0, 0]);
});

test("entering connected, receiving a first frame or ending collapses help; terminal help cannot resume the session", () => {
  const { doc, win, ids, view, trigger, title, guide, dismiss, actions, scrolls } = fakePage();
  view.setPhase("waiting", "first"); trigger.fire("click"); view.setPhase("connected");
  assert.ok(guide.hidden); assert.equal(trigger.attrs["aria-expanded"], "false"); assert.equal(doc.activeElement, trigger);
  trigger.fire("click"); view.setReady(true); assert.ok(guide.hidden); assert.equal(ids.workspace.dataset.view, "session");
  trigger.fire("click"); assert.equal(doc.activeElement, title);
  view.setPhase("connected", "connected"); assert.ok(!guide.hidden, "refreshing the same phase must not prevent reading help");
  view.setPhase("error", "network"); assert.ok(guide.hidden); assert.equal(ids.workspace.dataset.view, "invite");
  trigger.fire("click"); view.setPhase("idle"); view.setPhase("connected"); view.setReady(true); view.askEnd();
  assert.ok(!guide.hidden); assert.equal(doc.activeElement, title); assert.equal(ids.workspace.dataset.phase, "error");
  assert.equal(ids.workspace.dataset.view, "invite"); assert.deepEqual([actions.enables, actions.joins, actions.ends], [0, 0, 0]);
  win.fire("pagehide"); assert.ok(guide.hidden); assert.equal(trigger.attrs["aria-expanded"], "false");
  for (const [node, name] of [[trigger, "click"], [dismiss, "click"], [doc, "keydown"], [win, "pagehide"]]) assert.equal(node.events.get(name).size, 0);
  const before = [actions.releases, scrolls.length]; trigger.fire("click"); dismiss.fire("click"); doc.fire("keydown", { key: "Escape" });
  assert.deepEqual([actions.releases, scrolls.length], before); assert.ok(guide.hidden);
});

test("legacy embeds without a device form fail closed for bare or damaged links while help remains readable", async () => {
  for (const [fragment, detail, heading] of [["", "noInvite", "从邀请链接开始"], ["#incomplete", "invalid", "无法加入本次协助"]]) {
    const { doc, win, ids, guide, trigger, title, dismiss } = fakeDOM();
    const attempted = [], unavailable = name => function () { attempted.push(name); throw new Error(`Unexpected ${name}`); };
    win.location = new URL("https://assist.invalid/"); win.isSecureContext = true; win.self = win.top = win;
    win.clearTimeout = win.clearInterval = () => {}; win.fetch = unavailable("config fetch");
    win.WebSocket = unavailable("signaling"); win.RTCPeerConnection = unavailable("peer"); win.MediaStream = unavailable("media");
    ids.screen.pause = () => { ids.screen.paused = true; }; ids.screen.dataset.input = "false";
    ids["enable-input"].setAttribute("aria-pressed", "false");
    await mount(win, doc, fragment);
    const status = ids.status.textContent;
    assert.equal(ids.status.dataset.state, "error"); assert.equal(ids.status.dataset.reason, detail);
    assert.equal(ids.workspace.dataset.detail, detail); assert.equal(ids["invite-heading"].textContent, heading);
    trigger.fire("click"); assert.ok(!guide.hidden); assert.equal(doc.activeElement, title);
    dismiss.fire("click"); assert.ok(guide.hidden); assert.equal(doc.activeElement, trigger);
    for (const id of ["join", "enable-input", "disconnect"]) { assert.ok(ids[id].disabled); ids[id].fire("click"); }
    assert.equal(ids.workspace.dataset.view, "invite"); assert.equal(ids.status.textContent, status);
    assert.equal(ids.screen.dataset.input, "false"); assert.equal(ids["enable-input"].attrs["aria-pressed"], "false");
    assert.equal(ids.screen.srcObject, null); assert.deepEqual(attempted, []);
  }
});

test("if releasing input ends the session during disclosure, focus never lands in a hidden guide", () => {
  const { doc, guide, title, trigger, view, actions, scrolls } = fakePage();
  actions.onRelease = () => { actions.onRelease = null; view.close(); };
  trigger.fire("click"); assert.ok(guide.hidden); assert.notEqual(doc.activeElement, title); assert.deepEqual(scrolls, []);
  trigger.fire("click"); assert.ok(!guide.hidden); assert.equal(doc.activeElement, title);
  assert.deepEqual([actions.joins, actions.enables, actions.ends], [0, 0, 0]);
});
