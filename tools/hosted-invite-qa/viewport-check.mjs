// Synthetic, offline layout states; no network, credentials, or viewer session.
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
import { launchPrivate, target } from "./chromium.mjs";

const source = name => readFile(new URL("../../web/hosted-invite/" + name, import.meta.url), "utf8");
const html = (await source("index.html"))
  .replace(/<script[^>]*><\/script>/g, "")
  .replace(/<meta http-equiv="Content-Security-Policy"[^>]+>/, "")
  .replace("</head>", "<style>" + await source("style.css") + "</style></head>");
const browser = await launchPrivate();
try {
  const page = await target(browser);
  const { frameTree } = await page.call("Page.getFrameTree");
  await page.call("Page.setDocumentContent", { frameId: frameTree.frame.id, html });
  for (const [width, height] of [[320,568], [390,844], [740,320], [1024,768], [1440,900]]) {
    const mobile = width <= 1024;
    await page.call("Emulation.setDeviceMetricsOverride", { width, height, mobile, deviceScaleFactor: 1 });
    await page.call("Emulation.setTouchEmulationEnabled", { enabled: mobile });
    for (const expanded of [false, true]) {
      const result = await page.evaluate(full => {
        const node = id => document.getElementById(id);
        Object.assign(node("workspace").dataset, {
          phase: "connected", view: "session", detail: "armed", expanded: String(full)
        });
        for (const id of ["tools-shell","tools-panel","network-panel","session-tools"]) node(id).hidden = false;
        const rect = id => node(id).getBoundingClientRect();
        const tab = rect("session-tools"), panel = rect("tools-panel"), stage = rect("stage");
        return {
          reachable: node("session-tools").contains(document.elementFromPoint(tab.x+tab.width/2, tab.y+tab.height/2)),
          fits: panel.width > 0 && panel.left >= 0 && panel.top >= stage.top-1 &&
            panel.bottom <= stage.bottom+1 && tab.right <= innerWidth && tab.bottom <= innerHeight,
          fills: stage.height >= innerHeight-12 && stage.width >= innerWidth-12,
          size: [tab.width,tab.height], height: stage.height,
        };
      }, expanded);
      assert.ok(result.reachable && result.fits && (!expanded || result.fills) &&
        (!mobile || result.size.every(n => n >= 44)), JSON.stringify({width,height,expanded,result}));
    }
    console.log("PASS", width, height);
  }
  await page.close();
} finally { await browser.close(); }
