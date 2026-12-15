// PowerShell: $env:OGV_TEST_GATEWAY_BROWSER='1'; node --test cmd/ogv-webcontroller/web.browser.test.mjs
import assert from "node:assert/strict";
import { once } from "node:events";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { test } from "node:test";
import { launchPrivate, target } from "../../tools/hosted-invite-qa/chromium.mjs";
import { click, clickAt, key, point, waitFor } from "../../tools/hosted-invite-qa/local-cdp.mjs";

async function servePage(t) {
  const asset = name => readFile(new URL("./web/" + name, import.meta.url));
  const files = new Map([
    ["/", ["text/html", await asset("index.html")]],
    ["/style.css", ["text/css", await asset("style.css")]],
    ["/app.js", ["text/javascript", await asset("app.js")]],
  ]);
  const server = createServer((req, res) => {
    const file = files.get(req.url);
    if (!file) return res.writeHead(404).end();
    res.writeHead(200, {
      "Content-Type": file[0] + "; charset=utf-8",
      "Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'none'; form-action 'none'",
      "Permissions-Policy": "display-capture=(), camera=(), microphone=()",
    }).end(file[1]);
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => new Promise(resolve => { server.close(resolve); server.closeAllConnections(); }));
  return `http://127.0.0.1:${server.address().port}/`;
}

// Installed before the real module. Only the gateway and decoder are simulated.
function installFixture() {
  const token = "x".repeat(43);
  history.replaceState(null, "", "#token=" + token);
  window.fetch = async (path, options) => {
    if (path !== "/api/config" || options.headers.Authorization !== "Bearer " + token) throw Error("unexpected request");
    return Response.json({ host: "127.0.0.1" });
  };
  const events = window.events = [];
  document.addEventListener("fullscreenchange", e => {
    if (e.isTrusted) events.push(document.fullscreenElement ? "enter" : "exit");
  });
  // Wheel dispatch is asynchronous; distinguish delivery to the canvas from forwarding.
  document.addEventListener("wheel", e => {
    if (e.isTrusted && e.target.id === "screen") events.push("local-wheel");
  }, { capture: true, passive: true });
  window.WebSocket = class {
    static OPEN = 1;
    bufferedAmount = 0;
    constructor(url) {
      if (url !== "ws://" + location.host + "/session") throw Error("unexpected socket URL");
      queueMicrotask(() => { this.readyState = 1; this.onopen(); });
    }
    send(data) {
      const msg = JSON.parse(data);
      if (msg.type === "connect") {
        if (msg.token !== token || msg.password !== "synthetic" || msg.host !== "127.0.0.1:47000") throw Error("unexpected hello");
        const reply = state => this.onmessage({ data: JSON.stringify({ type: "state", state, fps: 10 }) });
        queueMicrotask(() => reply("waiting"));
        window.approve = () => reply("connected");
      } else if (msg.type === "keyframe") {
        // Minimal Annex B envelope for FramePump, not a real bitstream.
        const packet = Uint8Array.of(1, 0, 0, 1, 0x67, 0x42, 0xe0, 30, 0, 0, 1, 0x68, 1, 0, 0, 1, 0x65, 1);
        this.timer ??= setInterval(() => this.onmessage({ data: packet.buffer }), 100);
      } else if (msg.type === "input-mode") {
        events.push(msg.enabled ? "on" : "off");
      } else if (msg.type === "input") {
        events.push(msg.down === undefined ? msg.kind : (msg.code ?? msg.button) + (msg.down ? "↓" : "↑"));
      }
    }
    close() { clearInterval(this.timer); this.readyState = 3; }
  };
  // 4:3 in a 16:9 canvas box gives real CSS letterboxing to test.
  const pattern = new OffscreenCanvas(320, 240), ctx = pattern.getContext("2d");
  ctx.fillStyle = "red"; ctx.fillRect(0, 0, 160, 240);
  ctx.fillStyle = "blue"; ctx.fillRect(160, 0, 160, 240);
  window.VideoDecoder = class {
    static async isConfigSupported() { return { supported: true }; }
    constructor({ output }) { this.output = output; }
    configure() {}
    decode({ timestamp }) { this.output(new VideoFrame(pattern, { timestamp })); }
    close() {}
  };
}

async function stroke(page, letter, onCanvas = true) {
  assert.equal(await page.evaluate(() => document.activeElement.id === "screen"), onCanvas, "unexpected key target");
  await key(page, letter, true);
  await key(page, letter, false);
}

async function checkNarrow(page, width, height) {
  await page.call("Emulation.setDeviceMetricsOverride", { width, height, mobile: true, deviceScaleFactor: 1 });
  const layout = await page.evaluate(async () => {
    await new Promise(requestAnimationFrame);
    const clipped = [...document.querySelectorAll(".panel, .readout, .control-row, .display-head")]
      .filter(el => el.scrollWidth > el.clientWidth).map(el => el.className);
    return { width: document.documentElement.scrollWidth, clipped };
  });
  assert.deepEqual(layout, { width, clipped: [] }, `horizontal overflow at ${width}×${height}`);
  for (const selector of ["#fullscreen", "#screen", "#enable-input"]) await point(page, selector);
}

test("Chromium: fullscreen is view-only, windowed control requires a new click, narrow layouts fit", {
  skip: process.env.OGV_TEST_GATEWAY_BROWSER !== "1",
}, async t => {
  const url = await servePage(t);
  const browser = await launchPrivate();
  t.after(() => browser.close());
  const page = await target(browser);
  t.diagnostic(`private Chromium ${browser.major}`);
  await page.call("Page.addScriptToEvaluateOnNewDocument", { source: `(${installFixture})()` });
  await page.call("Page.navigate", { url });
  await page.focus();
  const until = (fn, label) => waitFor(() => page.evaluate(fn), label);
  const wheel = async () => {
    const pos = await point(page, "#screen");
    await page.call("Input.dispatchMouseEvent", { type: "mouseWheel", ...pos, deltaX: 0, deltaY: -120 });
    await until(() => window.events.includes("local-wheel"), "trusted wheel over canvas");
  };
  const drain = () => page.evaluate(async () => {
    await new Promise(requestAnimationFrame); // include any coalesced pointer move
    return window.events.splice(0);
  });
  await until(() => !!document.querySelector("#password:enabled"), "offline form");
  await click(page, "#password");
  await page.call("Input.insertText", { text: "synthetic" });
  await click(page, "#connect");
  await until(() => document.querySelector("#status").dataset.state === "waiting", "mock approval");
  assert.ok(await page.evaluate(() => document.querySelector("#fullscreen").disabled &&
    document.querySelector("#enable-input").disabled), "controls must be locked pending approval");
  await page.evaluate(() => window.approve());
  await until(() => !!document.querySelector("#screen[data-ready=true]"), "first draw");
  assert.deepEqual(await page.evaluate(() => {
    const ctx = document.querySelector("#screen").getContext("2d");
    return [80, 240].map(x => [...ctx.getImageData(x, 120, 1, 1).data]);
  }), [[255, 0, 0, 255], [0, 0, 255, 255]]);

  await click(page, "#screen");
  await stroke(page, "A");
  assert.deepEqual(await drain(), [], "viewing must not forward input");
  await click(page, "#enable-input");
  const center = await point(page, "#screen");
  const left = await page.evaluate(() => {
    const canvas = document.querySelector("#screen"), rect = canvas.getBoundingClientRect();
    return getComputedStyle(canvas).objectFit === "contain" && rect.width - rect.height * 4 / 3 > 8 ? rect.left : null;
  });
  assert.notEqual(left, null, "4:3 frame must have side bars");
  await clickAt(page, { x: left + 4, y: center.y });
  assert.deepEqual(await drain(), ["on"], "black bars must not send a click");
  await clickAt(page, center);
  await key(page, "B", true); // held across the switch
  assert.deepEqual(await drain(), ["left↓", "left↑", "KeyB↓"]);

  await click(page, "#fullscreen");
  await until(() => window.events.includes("enter"), "native fullscreenchange on entry");
  assert.ok(await page.evaluate(() => {
    const canvas = document.querySelector("#screen"), rect = canvas.getBoundingClientRect();
    return document.fullscreenElement === canvas && rect.width === innerWidth && rect.height === innerHeight &&
      document.querySelector('#fullscreen[aria-pressed="true"]') &&
      !!document.querySelector('#enable-input:disabled[aria-pressed="false"]');
  }), "only the canvas fills the viewport and control is locked");
  // Chromium may reset both on canvas blur and on stopping control.
  assert.match((await drain()).join(" "), /^(reset )+off enter$/);
  // Entry leaves focus on the body. Press focuses the canvas; release clicks to exit.
  const pos = await point(page, "#screen");
  await page.call("Input.dispatchMouseEvent", { type: "mouseMoved", ...pos });
  const button = { ...pos, button: "left", clickCount: 1 };
  await page.call("Input.dispatchMouseEvent", { type: "mousePressed", ...button, buttons: 1 });
  await key(page, "B", false);
  await stroke(page, "C");
  assert.deepEqual(await drain(), [], "no input from the focused fullscreen canvas");
  await page.call("Input.dispatchMouseEvent", { type: "mouseReleased", ...button, buttons: 0 });
  await until(() => window.events.includes("exit"), "canvas click exits native fullscreen");
  assert.deepEqual(await drain(), ["exit"], "no fullscreen input or automatic resume");
  assert.ok(await page.evaluate(() => !document.fullscreenElement &&
    document.querySelector('#fullscreen[aria-pressed="false"]') &&
    !!document.querySelector('#enable-input:enabled[aria-pressed="false"]')), "control available but still off");
  await click(page, "#screen");
  await stroke(page, "D");
  await wheel();
  assert.deepEqual(await drain(), ["local-wheel"], "windowed again, still view-only");
  await click(page, "#enable-input");
  await stroke(page, "E");
  await click(page, "#screen");
  await wheel();
  assert.deepEqual(await drain(), ["on", "KeyE↓", "KeyE↑", "left↓", "left↑", "local-wheel", "wheel"]);
  await click(page, ".readout");
  await stroke(page, "F", false);
  assert.deepEqual(await drain(), ["reset"], "outside the canvas only a focus-loss reset is allowed");

  // Exercise wrapping with a measured FPS value rather than the initial placeholder.
  await until(() => parseFloat(document.querySelector("#draw-fps").textContent) > 0, "live canvas frame rate");
  for (const [w, h] of [[320, 568], [412, 915], [740, 320]]) await checkNarrow(page, w, h);
  await page.close();
});
