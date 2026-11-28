// Trusted, parser-blocking, same-directory bootstrap. The initial HTML and this
// script have no external dependencies. Fragments are never sent in HTTP.
(() => {
  "use strict";
  let fragment = location.hash, scrubbed = false, abandoned = false;
  try { history.replaceState(null, "", location.pathname); scrubbed = !location.hash && !location.search; }
  catch { /* Do not load more assets or keep credentials if we cannot scrub. */ }
  if (!scrubbed) fragment = "";
  window.addEventListener("pagehide", () => { fragment = ""; abandoned = true; }, { once: true });
  if (scrubbed) {
    const link = document.createElement("link");
    link.rel = "stylesheet"; link.referrerPolicy = "no-referrer";
    link.href = new URL("./style.css", document.currentScript.src).href;
    document.head.append(link);
  }
  document.addEventListener("DOMContentLoaded", async () => {
    try {
      if (!scrubbed || abandoned) throw Error();
      const { mount } = await import("./app.mjs");
      if (abandoned) throw Error();
      const mounting = mount(window, document, fragment);
      fragment = "";
      await mounting;
    } catch {
      fragment = "";
      const status = document.querySelector("#status");
      status.dataset.state = "error"; status.dataset.reason = "deployment";
      status.textContent = "无法安全打开邀请。请检查 HTTPS 部署、静态资源及浏览器设置。";
    }
  }, { once: true });
})();
