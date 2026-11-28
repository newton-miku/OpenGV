"use strict";
(() => {
  const el = id => document.getElementById(id);
  const token = new URLSearchParams(location.hash.slice(1)).get("setup") || "";
  history.replaceState(null, "", location.pathname);
  const share = el("start-share"), watch = el("start-watch"), quit = el("quit"), input = el("code"), hint = el("hint");
  let busy = false, ended = false;
  const status = text => { hint.textContent = text; };
  function lock(v) { busy=v; for (const b of [share,watch,quit]) b.disabled = v || ended || !token; }
  lock(false);
  if (!token) status("这是没有启动票据的首页。请关闭原程序并重新打开，从它自动打开的页面进入。");
  async function api(path, value) {
    const res = await fetch(path,{method:"POST",credentials:"omit",referrerPolicy:"same-origin",cache:"no-store",headers:{"Content-Type":"application/json","Authorization":"Bearer "+token},body:JSON.stringify(value),signal:AbortSignal.timeout(12000)});
    const body = await res.json().catch(()=>({})); if (!res.ok) { const generic = path.includes("/pair") ? "请核对完整桌面邀请，并确认两台设备连到同一局域网。" : "启动失败。请检查连接和启动参数。"; throw new Error(typeof body.error === "string" && body.error.length<500 ? generic+"（"+body.error+"）" : generic); } return body;
  }
  async function launch(role) {
    if(busy || ended || !token) return; const receiving=role==="watch"; const code=receiving ? input.value.trim() : "";
    if(receiving && (!code.startsWith("ogvcast://") || !code.includes("#invite="))) { status(code.startsWith("https://")?"这是 HTTPS 观看链接，请在浏览器中直接打开。":"请先粘贴完整的 ogvcast:// 桌面邀请。"); input.focus();return; }
    lock(true); let tab; try { tab=window.open("about:blank","_blank"); if(tab) tab.opener=null; } catch {tab=null;}
    try {
      const body = receiving ? await api("/api/receiver/pair",{inviteURL:code}) : await api("/api/setup/share",{});
      const route = receiving ? body.watchURL : body.shareURL, prefix = receiving ? "/watch#invite=" : "/share#owner=";
      if(typeof route!=="string" || !route.startsWith(prefix) || !/^[A-Za-z0-9_-]+$/.test(route.slice(prefix.length))) throw new Error("返回的会话入口无效，请重启后再试。");
      const destination = new URL(route, location.origin).href;
      input.value=""; if(tab && !tab.closed) tab.location.replace(destination); else location.assign(destination);
      status(receiving?"观看页已打开，请在新页面中发起观看请求。":"发送页已打开，请生成邀请并等待对方请求。本页可以用来退出程序。");
    } catch(e) { if(tab && !tab.closed)tab.close(); status(e.name==="TimeoutError" ? "启动超时。请检查连接后重试。" : e.message || "启动失败。"); } finally { lock(false); }
  }
  share.addEventListener("click",()=>launch("share")); watch.addEventListener("click",()=>launch("watch"));
  quit.addEventListener("click",async()=>{ if(busy || ended || !token) return; lock(true); try { await api("/api/setup/quit",{}); ended=true;input.value="";status("程序已退出，可以关闭本页。"); } catch {status("请关闭程序控制台退出。");} finally {lock(false);} });
})();
