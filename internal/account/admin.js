"use strict";

(() => {
  // Use Tabler’s system-matched theme without adding a persistent preference.
  const scheme = window.matchMedia("(prefers-color-scheme: dark)");
  const applyTheme = () => { document.documentElement.dataset.bsTheme = scheme.matches ? "dark" : "light"; };
  applyTheme(); scheme.addEventListener("change", applyTheme);

  const $ = id => document.getElementById(id);
  const loginError = $("loginError");
  if (loginError) {
    loginError.hidden = new URLSearchParams(window.location.search).get("error") !== "invalid";
    return; // The browser submits the login form, even without JavaScript.
  }

  const form = $("config");
  const configURL = "/v1/admin/config";
  let current = null;
  let needsReload = false;

  function notice(id, text, error = false, quiet = false) {
    const el = $(id), inHeader = id === "activityNotice";
    el.textContent = text;
    el.classList.toggle("error", error);
    el.classList.toggle("text-secondary", !error);
    el.classList.toggle("text-danger-emphasis", error && inHeader);
    el.classList.toggle("alert", error && !inHeader);
    el.classList.toggle("alert-danger", error && !inHeader);
    el.classList.toggle("visually-hidden", quiet && !error);
  }

  const accountURL = "/v1/admin/accounts", passwordURL = "/v1/admin/password";
  const passwordErrors = {
    400: "密码格式未通过服务端校验，请输入不同的单行密码（12–128 个 UTF-8 字节）。",
    401: "管理员登录已断开，请重新登录。",
    403: "当前密码不正确，或服务器不接受此请求来源。请从本站后台核对后重试。",
    429: "尝试过于频繁，请稍后重试。",
    500: "服务器未能确认密码更改，请检查服务状态，再核对登录结果。"
  };
  async function request(url, options = {}, readJSON = true, expectedStatus = null, onHeaders = null) {
    let response;
    try { response = await fetch(url, {credentials: "same-origin", cache: "no-store", redirect: "error", ...options}); }
    catch (error) {
      if (options.signal?.aborted) throw error;
      throw new Error(url === passwordURL ? "网络中断，尚未确认更改结果。请检查连接并核对登录状态。" : "网络请求失败，请检查连接后重试。");
    }
    if (!response.ok) {
      if (response.status === 401 && url !== passwordURL && !options.signal?.aborted) window.location.replace("/admin/");
      const messages = {
        400: url === accountURL ? "账号或密码格式无效。" : "配置格式无效，请检查节点地址和凭证有效期。",
        401: "管理员登录已过期，请重新登录。",
        403: "操作未执行，请从本站管理后台重新提交。",
        422: url === accountURL ? "账号目录已满，请联系服务管理员。" : "提交的数据未通过校验。",
        409: url === accountURL ? "账号已存在，原密码和登录状态保持不变。" : "配置版本已变更。草稿已保留，请复制需要的改动，再重新读取配置。"
      };
      const error = new Error((url === passwordURL ? passwordErrors : messages)[response.status] || ("服务器返回 HTTP " + response.status));
      error.status = response.status;
      throw error;
    }
    if (url === passwordURL && response.status !== 204) throw new Error("服务端未按约定确认更改（HTTP " + response.status + "），请核对登录状态。");
    if (expectedStatus !== null && response.status !== expectedStatus) throw new Error("服务端未按约定确认操作（HTTP " + response.status + "）。");
    if (onHeaders) onHeaders(response.headers);
    if (!readJSON) return null;
    try { return await response.json(); }
    catch (error) { if (options.signal?.aborted) throw error; throw new Error("服务端未返回有效 JSON 数据。"); }
  }

  function payload() {
    return {
      revision: current.revision,
      ice: {
        stun: $("stun").value.trim(),
        stunUrls: $("stunUrls").value.split(/\r?\n/).map(line => line.trim()).filter(Boolean),
        turn: $("turn").value.trim(),
        turnEnabled: $("turnEnabled").checked,
        relayOnly: $("relayOnly").checked,
        credentialTTLSeconds: Number($("ttl").value)
      }
    };
  }

  function preview() {
    if (!current) return;
    const enabled = $("turnEnabled").checked;
    $("turn").disabled = !enabled;
    $("ttl").disabled = !enabled;
    $("relayOnly").disabled = !enabled || !$("turn").value.trim();
    if ($("relayOnly").disabled) $("relayOnly").checked = false;
    // Disabling TURN keeps its address and a valid TTL for re-enabling later.
    if (!enabled) {
      const ttl = Number($("ttl").value);
      if (!Number.isInteger(ttl) || ttl < 60 || ttl > 3600) $("ttl").value = current.ice.credentialTTLSeconds;
    }
    const draft = payload();
    $("preview").textContent = JSON.stringify({revision: draft.revision, updatedAt: current.updatedAt, ice: draft.ice}, null, 2);
  }

  function fill(cfg) {
    if (!cfg || !cfg.ice || !Number.isSafeInteger(cfg.revision) || cfg.revision < 0) {
      throw new Error("服务器返回的配置缺少有效版本或 ICE 配置。");
    }
    $("stun").value = cfg.ice.stun;
    $("stunUrls").value = (cfg.ice.stunUrls || []).join("\n");
    $("turn").value = cfg.ice.turn;
    $("turnEnabled").checked = cfg.ice.turnEnabled;
    $("relayOnly").checked = cfg.ice.relayOnly;
    $("ttl").value = cfg.ice.credentialTTLSeconds;
    $("revision").textContent = cfg.revision ? "配置版本 " + cfg.revision : "尚未发布配置";
    $("credentialState").textContent = cfg.turnCredentials ? "服务端已配置 TURN REST 密钥。" : "服务端尚未配置 TURN REST 密钥。";
    current = cfg;
    needsReload = false;
    configDirty = false;
    preview();
  }

  function lockConfig(busy) {
    $("configFields").disabled = busy || !current;
    $("turnFields").disabled = busy || !current;
    $("reload").disabled = busy;
    $("save").disabled = busy || !current || needsReload;
  }

  async function loadConfig() {
    if ($("reload").disabled) return;
    lockConfig(true);
    notice("notice", "正在读取配置…");
    try {
      fill(await request(configURL));
      notice("notice", "已读取服务器配置。", false, true);
    } catch (error) {
      notice("notice", "读取配置失败：" + error.message, true);
    } finally {
      lockConfig(false);
    }
  }

  form.addEventListener("submit", async event => {
    event.preventDefault();
    if ($("save").disabled || !current) return;
    const body = payload();
    if (body.ice.stunUrls.length > 8) {
      notice("notice", "其他 STUN 节点最多 8 个。", true);
      return;
    }
    lockConfig(true);
    notice("notice", "正在发布配置…");
    try {
      const cfg = await request(configURL, {
        method: "PUT", headers: {"Content-Type": "application/json"}, body: JSON.stringify(body)
      });
      fill(cfg);
      notice("notice", "已发布配置版本 " + cfg.revision + "。");
    } catch (error) {
      if (error.status === 409) needsReload = true;
      notice("notice", "发布失败：" + error.message, true);
    } finally {
      lockConfig(false);
    }
  });

  const sections = new Map([
    ["overview", "运行概览"], ["devices", "设备目录"], ["accounts", "账号管理"],
    ["sessions", "信令会话"], ["system", "系统看板"], ["health", "服务健康"],
    ["audit", "操作记录"], ["settings", "服务设置"], ["security", "管理员安全"],
    ["risk-rules", "风控管理"], ["announcements", "公告管理"]
  ]);
  const states = new Map([["pending", "等待回应"], ["accepted", "已接受邀请"],
    ["declined", "已谢绝邀请"], ["admitted", "目标端已准入"]]);
  const activityViews = new Set(["overview", "devices", "sessions"]);
  const pageSize = 20;
  let section = "", deviceRoute = null, activity = null, directory = null, page = 0, scope = "";
  let lastRead = "", accountRead = 0, creating = false, configDirty = false;
  const nav = [...document.querySelectorAll("#sidebar a[data-section]")];
  const search = id => $(id).value.trim().toLowerCase();
  const matches = (q, ...values) => !q || values.some(v => String(v).toLowerCase().includes(q));
  const clock = () => new Date().toLocaleTimeString("zh-CN");

  // Records are untrusted display data. Only locally-created elements go into cells.
  function rows(id, data, content, cols, empty) {
    const fragment = document.createDocumentFragment();
    for (const item of data) {
      const row = document.createElement("tr");
      for (const value of content(item)) {
        const td = document.createElement("td");
        if (value instanceof Element) td.append(value);
        else td.textContent = String(value ?? "—");
        row.append(td);
      }
      fragment.append(row);
    }
    if (!data.length) {
      const tr = document.createElement("tr"), td = document.createElement("td");
      td.colSpan = cols; td.textContent = empty; tr.append(td); fragment.append(tr);
    }
    $(id).replaceChildren(fragment);
  }
  // A Tabler datagrid can be a description list; values remain literal text or our <time> elements.
  function fact(label, value) {
    const item = document.createElement("div"), dt = document.createElement("dt"), dd = document.createElement("dd");
    item.className = "datagrid-item"; dt.className = "datagrid-title"; dd.className = "datagrid-content";
    dt.textContent = label;
    if (value instanceof Element) dd.append(value); else dd.textContent = value;
    item.append(dt, dd);
    return item;
  }
  function badge(online) {
    const tag = document.createElement("span");
    tag.className = online ? "badge bg-success-subtle text-success-emphasis presence online" : "badge bg-secondary-subtle text-secondary-emphasis presence offline";
    tag.textContent = online ? "在线" : "离线";
    return tag;
  }
  const nonnegativeInt = n => Number.isSafeInteger(n) && n >= 0;
  const instant = s => typeof s === "string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(s) ? Date.parse(s) : NaN;
  function timeCell(stamp) {
    const time = document.createElement("time");
    time.dateTime = stamp; time.textContent = localDate.format(instant(stamp));
    return time;
  }
  // Project once at the read boundary. Neither display nor download serializes a raw server row.
  function publicDevice(d, sampledAt) {
    const row = {id: d.id, name: d.name, account: d.account, online: d.online};
    const login = instant(d.lastLoginAt);
    if (d.account && Number.isFinite(login) && (!Number.isFinite(sampledAt) || login <= sampledAt)) row.lastLoginAt = d.lastLoginAt;
    return row;
  }
  function renderAdmissionDay(id, day) {
    const known = day && /^\d{4}-\d\d-\d\d$/.test(day.date) && typeof day.partial === "boolean" && typeof day.capped === "boolean";
    const measured = known && nonnegativeInt(day.count);
    $(id).textContent = measured ? (day.capped ? "≥" : "") + day.count : "—";
    $(id + "Note").textContent = (known ? day.date + " · " : "") + (!measured ? "无采集数据" :
      (day.partial ? "部分时段" : "已采集") + (day.capped ? " · 已达计数上限" : ""));
  }
  function renderOverview(a, at, admissions) {
    $("deviceCount").textContent = a.devices.length; $("onlineDevices").textContent = a.onlineDevices;
    $("sessionCount").textContent = a.sessions.length;
    $("activeRemoteCount").textContent = a.activeRemoteSessions ?? "—";
    let enrolled = 0, online = 0, guests = 0, known = 0, recent = 0;
    for (const d of a.devices) {
      if (!d.account) { if (d.online) guests++; continue; }
      enrolled++; if (d.online) online++;
      if (d.lastLoginAt) { known++; if (instant(d.lastLoginAt) >= at - 86400000) recent++; }
    }
    $("onlineAccountDevices").textContent = online; $("onlineGuests").textContent = guests;
    $("offlineEnrolled").textContent = enrolled - online;
    $("recentLoginDevices").textContent = Number.isFinite(at) && (known || !enrolled) ? recent : "—";
    $("recentLoginNote").textContent = Number.isFinite(at) ? "截至 " + localDate.format(at) + "（本地），按登记设备最近一次账号登录计数；" +
      (enrolled - known) + " 条登记没有已知登录时间，未纳入。" : "本次快照没有有效服务器时间，未计算近 24 小时读数。";
    const totals = new Map([...states.values()].map(label => [label, 0]));
    for (const s of a.sessions) { const label = states.get(s.state) || "未知状态"; totals.set(label, (totals.get(label) || 0) + 1); }
    const facts = document.createDocumentFragment();
    for (const [label, value] of totals) facts.append(fact(label, value));
    $("signalDistribution").replaceChildren(facts);
    const daily = admissions?.timezone === "UTC+08:00" ? admissions : null;
    renderAdmissionDay("admissionsToday", daily?.today); renderAdmissionDay("admissionsYesterday", daily?.yesterday);
    const start = instant(daily?.startedAt);
    $("admissionsCoverage").textContent = Number.isFinite(start) ? " 本次统计始于 " + localDate.format(start) + "（本地）。" : "";
  }
  function deviceSelection() {
    const q = search("deviceQuery"), status = $("deviceStatus").value, kind = $("deviceIdentity").value;
    const filtered = (activity?.devices || []).filter(d => (!scope || d.account === scope) &&
      (status === "all" || (status === "online") === d.online) &&
      (kind === "all" || (kind === "account") === Boolean(d.account)) && matches(q, d.id, d.name, d.account));
    return {filtered, constrained: Boolean(scope || q || status !== "all" || kind !== "all")};
  }
  // Details live only in this panel. Refreshes rebuild the table but never fetch or cache a profile.
  const profilePanel = $("deviceProfile");
  const profileID = id => typeof id === "string" && /^[0-9]{9}$/.test(id);
  const formFactors = new Map([["desktop", "台式机"], ["laptop", "笔记本电脑"], ["server", "服务器"],
    ["tablet", "平板电脑"], ["phone", "手机"], ["vm", "虚拟机"], ["other", "其他"]]);
  let selectedProfile = null;

  function profileButtonFor({kind, id}) {
    return $("devices").querySelector('button[data-profile-key="' + kind + '/' + id + '"]');
  }
  function markProfileButton(button, expanded) {
    if (!button) return;
    button.textContent = expanded ? "收起" : "详情";
    button.setAttribute("aria-expanded", String(expanded));
  }
  function profileAction(kind, id) {
    if (!profileID(id)) return "ID 格式不符";
    const button = document.createElement("button");
    button.type = "button"; button.className = "btn btn-sm btn-ghost-primary"; button.dataset.profileKey = kind + "/" + id;
    button.setAttribute("aria-controls", profilePanel.id);
    button.setAttribute("aria-label", (kind === "account" ? "账号设备 " : "访客设备 ") + id + " 的档案详情");
    const expanded = () => selectedProfile?.kind === kind && selectedProfile.id === id;
    markProfileButton(button, expanded());
    button.addEventListener("click", () => expanded() ? closeDeviceProfile(true) : openDeviceProfile(kind, id, false));
    return button;
  }
  function closeDeviceProfile(restoreFocus = false) {
    const old = selectedProfile;
    if (!old) return;
    selectedProfile = null; old.controller.abort();
    profilePanel.hidden = true;
    $("deviceProfileFacts").replaceChildren(); $("deviceProfileTitle").textContent = "设备档案";
    notice("deviceProfileNotice", "");
    const button = profileButtonFor(old); markProfileButton(button, false);
    if (restoreFocus) (old.viaLookup ? $("guestProfileId") : button || $("deviceQuery")).focus();
  }
  function leaveDeviceProfiles() {
    closeDeviceProfile();
    if (profilePanel) $("guestProfileId").value = "";
  }
  function renderDeviceProfile(data, kind, id) {
    const p = data?.profile;
    if (data?.kind !== kind || data.id !== id || (p != null && (typeof p !== "object" || Array.isArray(p)))) {
      throw new Error("返回的档案与所选设备不符或格式无效。");
    }
    const missing = "未上报", text = v => typeof v === "string" && v.trim() ? v.trim() : missing;
    const type = text(p?.type), report = data.reportedAt;
    const fields = [["最近活动 IP", text(data.lastActiveIP)],
      ["档案上报时间（本地）", Number.isFinite(instant(report)) ? timeCell(report) : missing],
      ["设备形态", formFactors.get(type) || (type === missing ? missing : "未识别的设备形态")],
      ["操作系统", text(p?.os)], ["操作系统版本", text(p?.osVersion)], ["设备档案 UUID", text(p?.uuid)],
      ["主板", text(p?.motherboard)], ["CPU", text(p?.cpu)], ["网卡 MAC", text(p?.nicMAC)],
      ["总物理内存", Number.isSafeInteger(p?.memoryMiB) && p.memoryMiB > 0 ? p.memoryMiB + " MiB" : missing], ["GPU", text(p?.gpu)]];
    const fragment = document.createDocumentFragment();
    for (const [label, value] of fields) fragment.append(fact(label, value));
    $("deviceProfileFacts").replaceChildren(fragment);
    notice("deviceProfileNotice", p ? "已读取设备档案。" : "此设备尚未上报档案，最近活动 IP 单独显示。", false, Boolean(p));
  }
  async function openDeviceProfile(kind, id, viaLookup) {
    if (!profilePanel || section !== "devices" || (kind !== "account" && kind !== "guest") || !profileID(id)) return;
    closeDeviceProfile();
    const controller = new AbortController(), selection = {kind, id, viaLookup, controller};
    selectedProfile = selection;
    const title = $("deviceProfileTitle"), reload = $("deviceProfileReload");
    title.textContent = (kind === "account" ? "账号设备 " : "访客设备 ") + id + " 的档案";
    profilePanel.hidden = false; reload.disabled = true; markProfileButton(profileButtonFor(selection), true);
    notice("deviceProfileNotice", "正在读取设备档案…"); title.focus();
    const timer = window.setTimeout(() => controller.abort(), 15000);
    try {
      const data = await request("/v1/admin/device-profiles/" + kind + "/" + id, {signal: controller.signal});
      if (selectedProfile !== selection) return;
      if (controller.signal.aborted) throw new Error("读取超时。");
      renderDeviceProfile(data, kind, id);
    } catch (error) {
      if (selectedProfile !== selection) return;
      const reason = controller.signal.aborted ? "读取超时，请重试。" : error.status === 404 ?
        "未找到此设备的绑定记录，或当前后台版本尚不支持档案查询。" : error.status === 403 ? "当前登录无权读取此档案。" :
        error.status === 400 ? "查询参数无效，请核对设备来源和 9 位 ID。" : error.message;
      notice("deviceProfileNotice", reason, true);
    } finally {
      window.clearTimeout(timer);
      if (selectedProfile === selection) reload.disabled = false;
    }
  }
  if (profilePanel) {
    $("deviceProfileClose").addEventListener("click", () => closeDeviceProfile(true));
    $("deviceProfileReload").addEventListener("click", () => {
      if (selectedProfile) openDeviceProfile(selectedProfile.kind, selectedProfile.id, selectedProfile.viaLookup);
    });
    $("guestProfileLookup").addEventListener("submit", event => {
      event.preventDefault();
      const input = $("guestProfileId");
      if (profileID(input.value)) openDeviceProfile("guest", input.value, true);
      else input.reportValidity();
    });
    window.addEventListener("pagehide", leaveDeviceProfiles);
  }

  function renderDevices() {
    const {filtered, constrained} = deviceSelection();
    const pages = Math.ceil(filtered.length / pageSize);
    page = Math.max(0, Math.min(page, pages - 1));
    rows("devices", filtered.slice(page * pageSize, (page + 1) * pageSize),
      d => {
        const cells = [d.id, d.name, d.account || "访客 · 未登录", badge(d.online), d.lastLoginAt ? timeCell(d.lastLoginAt) : d.account ? "未记录" : "不适用"];
        if (profilePanel) cells.push(profileAction(d.account ? "account" : "guest", d.id));
        return cells;
      }, profilePanel ? 6 : 5,
      !activity ? "设备数据尚未读取。" : activity.devices.length ? "没有符合当前筛选条件的设备记录。" : "当前没有设备记录。");
    $("devicePage").textContent = !activity ? "—" : (pages ? "第 " + (page + 1) + " / " + pages + " 页 · " : "") + filtered.length + " 条记录";
    $("devicePrev").disabled = page === 0;
    $("deviceNext").disabled = page + 1 >= pages;
    $("deviceScope").hidden = !scope;
    $("deviceScope").textContent = scope ? "登记账号：" + scope : "";
    $("exportDevices").disabled = !activity || !constrained || !filtered.length;
    notice("deviceExportNote", !constrained ? "筛选后可导出设备摘要。" :
      !filtered.length ? "当前筛选没有可导出的记录。" : "将导出全部匹配页的 " + filtered.length + " 条设备摘要，不含档案。");
  }
  $("exportDevices").addEventListener("click", () => {
    const {filtered, constrained} = deviceSelection();
    if (!activity || !constrained || !filtered.length) return;
    const blob = new Blob([JSON.stringify({sampledAt: activity.sampledAt, devices: filtered}, null, 2)], {type: "application/json"});
    const url = URL.createObjectURL(blob), link = document.createElement("a");
    try {
      link.href = url; link.download = "opengv-filtered-devices.json"; link.hidden = true;
      document.body.append(link); link.click(); notice("deviceExportNote", "已准备 " + filtered.length + " 条匹配记录的 JSON 摘要。");
    } finally { link.remove(); window.setTimeout(() => URL.revokeObjectURL(url), 1000); }
  });
  function renderSignals() {
    const q = search("signalQuery"), state = $("signalFilter").value;
    const filtered = (activity?.sessions || []).filter(s => (state === "all" || s.state === state) && matches(q, s.controller, s.target));
    rows("sessions", filtered, s => [s.controller, s.target, states.get(s.state) || "未知信令状态",
      s.active === true ? "上报运行中" : s.active === false ? "暂无活跃上报" : "—"], 4,
      !activity ? "信令数据尚未读取。" : activity.sessions.length ? "没有符合当前筛选条件的信令。" : "当前没有未过期的桌面信令。");
  }
  async function loadActivity() {
    const refresh = $("refreshActivity");
    if (refresh.disabled || document.hidden || !activityViews.has(section)) return;
    refresh.disabled = true;
    if (!activity) notice("activityNotice", "正在读取活动…");
    try {
      const a = await request("/v1/admin/activity");
      if (!a || !Array.isArray(a.devices) || !Array.isArray(a.sessions) || !Number.isSafeInteger(a.onlineDevices) ||
          a.onlineDevices < 0 || a.onlineDevices > a.devices.length || a.devices.some(d => !d || typeof d.id !== "string" ||
          typeof d.name !== "string" || typeof d.account !== "string" || typeof d.online !== "boolean") ||
          a.sessions.some(s => !s || typeof s.controller !== "string" || typeof s.target !== "string" || typeof s.state !== "string")) {
        throw new Error("服务器返回的设备或信令数据格式无效。");
      }
      const at = instant(a.sampledAt);
      activity = {sampledAt: Number.isFinite(at) ? a.sampledAt : null, devices: a.devices.map(d => publicDevice(d, at)),
        sessions: a.sessions, onlineDevices: a.onlineDevices,
        activeRemoteSessions: nonnegativeInt(a.activeRemoteSessions) ? a.activeRemoteSessions : null};
      lastRead = Number.isFinite(at) ? localDate.format(at) : clock();
      renderOverview(activity, at, a.controllerAdmissions);
      renderDevices(); renderSignals();
      notice("activityNotice", "活动更新于 " + lastRead);
    } catch (error) {
      notice("activityNotice", "刷新失败：" + error.message + (activity ? " 当前显示 " + lastRead + " 的快照。" : ""), true);
      if (!activity) { renderDevices(); renderSignals(); }
    } finally { refresh.disabled = false; }
  }

  function renderAccounts() {
    const q = search("accountQuery");
    const data = (directory || []).filter(a => matches(q, a.username));
    rows("accounts", data, a => {
      const link = document.createElement("a");
      link.href = "#devices?account=" + encodeURIComponent(a.username);
      link.textContent = "查看登记设备"; link.setAttribute("aria-label", "查看 " + a.username + " 的登记设备");
      return [a.username, a.enrolledDevices, a.signedInDevices, link];
    }, 4, !directory ? "账号目录尚未读取。" : directory.length ? "没有匹配的账号。" : "尚未开通账号。");
  }
  async function loadAccounts(prefix = "") {
    // A delayed pre-creation GET must never overwrite the refreshed directory.
    const n = ++accountRead;
    $("reloadAccounts").disabled = true;
    notice("accountNotice", prefix + "正在读取账号目录…");
    try {
      const out = await request(accountURL);
      if (!out || !Array.isArray(out.accounts) || out.accounts.some(a => !a || typeof a.username !== "string" ||
          !Number.isSafeInteger(a.enrolledDevices) || a.enrolledDevices < 0 || !Number.isSafeInteger(a.signedInDevices) ||
          a.signedInDevices < 0 || a.signedInDevices > a.enrolledDevices)) throw new Error("服务器返回的账号目录格式无效。");
      if (n !== accountRead) return;
      directory = out.accounts; renderAccounts();
      notice("accountNotice", prefix + "共 " + directory.length + " 个账号 · 更新于 " + clock());
    } catch (error) {
      if (n === accountRead) { renderAccounts(); notice("accountNotice", prefix + "刷新失败：" + error.message + (directory ? " 仍显示上次目录。" : ""), true); }
    } finally { if (n === accountRead) $("reloadAccounts").disabled = creating; }
  }
  $("createAccount").addEventListener("submit", async event => {
    event.preventDefault();
    if (creating) return;
    const username = $("newUsername").value.trim().toLowerCase(), password = $("newPassword").value;
    const bytes = new TextEncoder().encode(password).length;
    if (!/^[a-z0-9._-]{3,64}$/.test(username) || bytes < 12 || bytes > 128) {
      notice("accountNotice", "账号限 3–64 个字母、数字、点、短横线或下划线；密码须为 12–128 个 UTF-8 字节。", true); return;
    }
    creating = true; ++accountRead;
    $("createUser").disabled = $("reloadAccounts").disabled = $("newUsername").disabled = $("newPassword").disabled = true;
    $("newPassword").value = "";
    notice("accountNotice", "正在开通账号…");
    try {
      await request(accountURL, {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({username, password})}, false);
      $("newUsername").value = ""; $("accountQuery").value = "";
      await loadAccounts("已开通账号 " + username + "。 ");
    } catch (error) { notice("accountNotice", "开通失败：" + error.message, true); }
    finally { creating = false; $("createUser").disabled = $("reloadAccounts").disabled = $("newUsername").disabled = $("newPassword").disabled = false; }
  });

  function bytes(n) {
    const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
    let i = 0; while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    return n.toLocaleString("zh-CN", {maximumFractionDigits: 1}) + " " + units[i];
  }
  // The host endpoint is a snapshot, not a history API. Keep only observations by this page.
  const pollMs = 15000, gapMs = 25000, historyMs = 10 * 60000, historyLimit = 40;
  const observations = [];
  const localDate = new Intl.DateTimeFormat("zh-CN", {year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23"});
  const localClock = new Intl.DateTimeFormat("zh-CN", {hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23"});
  function percent(n) {
    const rounded = Number(n.toFixed(1));
    // Display exact endpoints only for true zero/full utilization.
    const shown = rounded === 0 && n > 0 ? Number(n.toPrecision(2)) : rounded === 100 && n < 100 ? n : rounded;
    return shown + "%";
  }
  const count = n => Number.isInteger(n) && n >= 0;
  const capacityOK = v => v === null || (v && count(v.totalBytes) && v.totalBytes > 0 &&
    count(v.availableBytes) && v.availableBytes <= v.totalBytes && count(v.usedBytes) && v.usedBytes <= v.totalBytes);
  const usage = v => v === null ? null : v.usedBytes / v.totalBytes * 100;
  let pendingSystem = null, unlockTimer = 0, breakBeforeNext = false;
  const latestSample = () => observations[observations.length - 1];
  const systemVisible = () => section === "system" && !document.hidden && !$("view-system").hidden &&
    window.location.hash.slice(1).split("?", 1)[0] === "system";

  function sampleTime(m) {
    const at = typeof m?.sampledAt === "string" ? Date.parse(m.sampledAt) : NaN;
    const h = m?.host;
    if (!Number.isFinite(at) || typeof m.platform !== "string" || !m.platform.trim() || !count(m.cpus) || !m.cpus ||
        !count(m.uptimeSeconds) || !count(m.goroutines) || !count(m.heapBytes) || !h ||
        (h.cpuPercent !== null && (!Number.isFinite(h.cpuPercent) || h.cpuPercent < 0 || h.cpuPercent > 100)) ||
        (h.load !== null && (!Array.isArray(h.load) || h.load.length !== 3 || !h.load.every(v => Number.isFinite(v) && v >= 0))) ||
        !capacityOK(h.memory) || !capacityOK(h.dataDisk)) throw new Error("服务器返回的系统快照格式无效。");
    return at;
  }
  function systemValue(id, value, missingText) {
    $(id).classList.toggle("fs-4", value === null);
    $(id).classList.toggle("text-secondary", value === null);
    $(id).textContent = value === null ? missingText : percent(value);
  }
  function capacity(id, v, missingText) {
    systemValue(id, usage(v), missingText);
    const detail = $(id + "Detail");
    if (v === null) { detail.textContent = missingText === "平台未提供" ? "当前平台未提供容量指标" : "本次采样没有容量读数"; return; }
    const used = document.createElement("span"), available = document.createElement("span");
    used.textContent = "已用 " + bytes(v.usedBytes) + " / 总量 " + bytes(v.totalBytes);
    available.textContent = (id === "sysDisk" ? "账户数据所在卷可用 " : "可用 ") + bytes(v.availableBytes) +
      (id === "sysDisk" ? "（可能扣除保留空间）" : "");
    detail.replaceChildren(used, available);
  }
  function uptime(seconds) {
    const parts = [Math.floor(seconds / 86400), Math.floor(seconds / 3600) % 24, Math.floor(seconds / 60) % 60, seconds % 60];
    const first = parts.findIndex(n => n > 0);
    return parts.map((v, i) => v + [" 天", " 小时", " 分钟", " 秒"][i]).slice(first < 0 ? 3 : first).join(" ");
  }
  function renderSnapshot(m, sample) {
    const h = m.host;
    systemValue("sysCpu", sample.cpu, sample.cpuMissing);
    $("sysCpuDetail").textContent = sample.cpu !== null ? "主机两次 CPU 计数之间的使用率，非进程占用率" :
      sample.cpuMissing === "待采样" ? "本页首次读取尚无数值；需要两次有效的 CPU 计数" :
      sample.cpuMissing === "平台未提供" ? "当前平台未提供主机 CPU 使用率" : "本次未取得可比较的 CPU 计数";
    const load = $("sysLoad");
    load.classList.toggle("fs-4", h.load === null);
    load.classList.toggle("text-secondary", h.load === null);
    if (h.load === null) {
      load.textContent = m.platform === "linux" ? "暂无数据" : "平台未提供";
      $("sysLoadDetail").textContent = "本次无 1、5、15 分钟的平均负载读数";
    } else {
      const values = document.createDocumentFragment();
      h.load.forEach((v, i) => {
        const group = document.createElement("span"), period = document.createElement("small"), n = document.createElement("b");
        period.textContent = [1, 5, 15][i] + " 分钟"; n.textContent = v.toFixed(2);
        group.append(period, n); values.append(group);
      });
      load.replaceChildren(values);
      $("sysLoadDetail").textContent = "可运行或等待 I/O 的平均任务数，不是 CPU 使用率";
    }
    capacity("sysMemory", h.memory, sample.capacityMissing); capacity("sysDisk", h.dataDisk, sample.capacityMissing);
    $("sysPlatform").textContent = m.platform + " · 进程可见逻辑 CPU：" + m.cpus;
    $("sysUptime").textContent = uptime(m.uptimeSeconds);
    $("sysHeap").textContent = bytes(m.heapBytes); $("sysRoutines").textContent = String(m.goroutines);
  }

  function svgNode(tag, attrs) {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [name, value] of Object.entries(attrs)) node.setAttribute(name, String(value));
    return node;
  }
  const historyRanges = new Set([24, 168, 720]);
  const historyNumber = new Intl.NumberFormat("zh-CN", {maximumFractionDigits: 2});
  const historyTime = new Intl.DateTimeFormat("zh-CN", {year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZoneName: "shortOffset"});
  const formatHistory = n => n > 0 && n < .005 ? n.toPrecision(2) : historyNumber.format(n);
  const historyMetrics = new Map([
    ["onlineDevices", formatHistory], ["onlineAccountDevices", formatHistory], ["onlineGuestDevices", formatHistory],
    ["activeRemoteSessions", formatHistory], ["signalingSessions", formatHistory],
    ["cpuPercent", percent], ["memoryPercent", percent], ["dataDiskPercent", percent],
    ["heapBytes", bytes], ["goroutines", formatHistory], ["load1", formatHistory]
  ]);
  const percentageFields = new Set(["cpuPercent", "memoryPercent", "dataDiskPercent"]);
  const validHistoryNumber = n => Number.isFinite(n) && n >= 0;
  const historyHours = () => Number($("historyHours").value);
  const historyPageSize = 24, msPerHour = 3600000;
  let history = null, historyPage = 0, pendingHistory = null, historyNextRead = 0;

  function verifyHistory(value, hours) {
    const fail = () => { throw new Error("服务器返回的历史采集数据格式无效。"); };
    const now = instant(value?.sampledAt);
    if (!Number.isFinite(now) || value.intervalSeconds !== 60 || value.bucketSeconds !== 3600 ||
        value.retentionHours !== 720 || typeof value.collectionError !== "boolean" ||
        (value.lastSampleAt !== null && !Number.isFinite(instant(value.lastSampleAt))) ||
        (value.collecting !== undefined && typeof value.collecting !== "boolean") ||
        (value.unreadableHours !== undefined && !nonnegativeInt(value.unreadableHours)) ||
        !Array.isArray(value.buckets) || value.buckets.length !== hours) fail();
    const firstHour = Math.floor(now / msPerHour) * msPerHour - (hours - 1) * msPerHour;
    for (const [index, row] of value.buckets.entries()) {
      if (instant(row?.at) !== firstHour + index * msPerHour || !nonnegativeInt(row.samples) || row.samples > 60) fail();
      for (const metric of historyMetrics.keys()) {
        const g = row[metric];
        if (g !== null && (!row.samples || !g || ![g.avg, g.max, g.last].every(validHistoryNumber) ||
            g.avg > g.max || g.last > g.max || (percentageFields.has(metric) && g.max > 100))) fail();
      }
      const h = row.http;
      if (h !== null && (!h || !nonnegativeInt(h.minutes) || h.minutes < 1 || h.minutes > row.samples ||
          ![h.requests, h.clientErrors, h.serverErrors].every(nonnegativeInt) || h.clientErrors + h.serverErrors > h.requests ||
          (h.requests === 0 ? h.avgLatencyMs !== null : !validHistoryNumber(h.avgLatencyMs)))) fail();
    }
    return value;
  }

  function setHistoryTime(time, stamp) {
    time.dateTime = stamp;
    time.textContent = historyTime.format(instant(stamp));
  }

  function renderHistoryTrend(buckets, values, format, label, http) {
    const observed = values.filter(v => v !== null);
    $("historyLegend").textContent = label + (http ? " · 分钟窗口内请求数按小时合计" : " · 小时平均值");
    $("historyEmpty").hidden = observed.length > 0;
    $("historyPlot").hidden = observed.length === 0;
    if (!observed.length) { $("historyPoints").replaceChildren(); return; }
    // Keep missing hours as breaks; a zero is plotted on the baseline.
    const maxValue = Math.max(...observed), ceiling = maxValue || 1;
    $("historyCeiling").textContent = format(ceiling);
    $("historyZero").textContent = format(0);
    const points = document.createDocumentFragment(), trace = [];
    for (const [i, value] of values.entries()) {
      if (value === null) continue;
      const x = 4 + 712 * i / (values.length - 1), y = 114 - 108 * (value / ceiling);
      const linked = i > 0 && values[i - 1] !== null;
      trace.push((linked ? "L" : "M") + x.toFixed(2) + " " + y.toFixed(2));
      if (!linked && (i === values.length - 1 || values[i + 1] === null)) {
        points.append(svgNode("circle", {class: "history-point", cx: x, cy: y, r: 2.6}));
      }
    }
    $("historyPoints").replaceChildren(svgNode("path", {class: "history-trace", d: trace.join(" ")}), points);
    setHistoryTime($("historyStart"), buckets[0].at);
    setHistoryTime($("historyEnd"), buckets.at(-1).at);
  }

  function renderHistoryDetails(buckets, key, format) {
    const http = key === "http";
    const headers = http ? ["本地小时桶起点", "采集次数", "HTTP 覆盖（分钟）", "请求数", "4xx", "5xx", "平均延迟"] :
      ["本地小时桶起点", "采集次数", "平均值", "最大值", "末次观测"];
    const head = document.createElement("tr");
    for (const label of headers) {
      const th = document.createElement("th"); th.scope = "col"; th.textContent = label; head.append(th);
    }
    $("historyHead").replaceChildren(head);
    const end = buckets.length - historyPage * historyPageSize, start = Math.max(0, end - historyPageSize);
    const display = n => n === null ? "—" : format(n);
    rows("historyRows", buckets.slice(start, end).reverse(), row => {
      const time = document.createElement("time"); setHistoryTime(time, row.at);
      const base = [time, row.samples ? row.samples + " / 60" : "—"];
      const stat = row[key];
      if (http) return base.concat(stat ? [stat.minutes, display(stat.requests), display(stat.clientErrors), display(stat.serverErrors),
        stat.avgLatencyMs === null ? "—" : formatHistory(stat.avgLatencyMs) + " ms"] : ["—", "—", "—", "—", "—"]);
      return base.concat(stat ? [display(stat.avg), display(stat.max), display(stat.last)] : ["—", "—", "—"]);
    }, headers.length, "所选范围没有小时桶。");
    const total = Math.ceil(buckets.length / historyPageSize);
    $("historyPage").textContent = "第 " + (historyPage + 1) + " / " + total + " 页 · " + buckets.length + " 小时 · 从新到旧";
    $("historyPrev").disabled = historyPage + 1 >= total;
    $("historyNext").disabled = historyPage === 0;
  }

  function renderHourlyHistory() {
    if (!history || history.buckets.length !== historyHours()) { $("historyData").hidden = true; return; }
    const metric = $("historyMetric"), key = metric.value, http = key === "http";
    const format = http ? formatHistory : historyMetrics.get(key);
    if (!format) return;
    const buckets = history.buckets, values = buckets.map(b => http ? b.http?.requests ?? null : b[key]?.avg ?? null);
    const missing = buckets.filter(b => !b.samples).length;
    const partial = buckets.slice(0, -1).filter(b => b.samples > 0 && b.samples < 60).length;
    const metricMissing = buckets.reduce((n, b, i) => n + (b.samples > 0 && values[i] === null ? 1 : 0), 0);
    const coverage = ["有样本 " + (buckets.length - missing) + " / " + buckets.length + " 小时", "空档 " + missing + " 小时",
      "已结束但采集不足 " + partial + " 小时", "当前小时已采 " + buckets.at(-1).samples + " 次"];
    if (metricMissing) coverage.push("有采样但缺少此指标 " + metricMissing + " 小时");
    $("historyCoverage").textContent = coverage.join(" · ") + "。";
    renderHistoryTrend(buckets, values, format, metric.selectedOptions[0].textContent, http);
    renderHistoryDetails(buckets, key, format);
    $("historyData").hidden = false;
  }

  function cancelHistory() {
    if (!pendingHistory) return;
    pendingHistory.abort(); pendingHistory = null; historyNextRead = 0;
    $("refreshHistory").disabled = false;
  }

  async function loadHistory(force = false) {
    if (section !== "overview" || document.hidden) return;
    const hours = historyHours();
    if (!historyRanges.has(hours)) return;
    if (pendingHistory && !force) return;
    if (!force && Date.now() < historyNextRead) return;
    cancelHistory();
    const controller = new AbortController(), refresh = $("refreshHistory");
    const timer = window.setTimeout(() => controller.abort(), 15000);
    pendingHistory = controller; historyNextRead = Date.now() + 60000;
    refresh.disabled = true;
    const previous = history?.buckets.length === hours;
    if (!previous) {
      $("historyData").hidden = true;
      notice("historyNotice", "正在读取后台采集历史…");
    }
    try {
      const value = verifyHistory(await request("/v1/admin/history?hours=" + hours, {signal: controller.signal}), hours);
      if (pendingHistory !== controller || historyHours() !== hours) return;
      history = value;
      const status = ["响应时间 " + localDate.format(instant(value.sampledAt)), value.lastSampleAt === null ?
        "尚无已保存的样本" : "最近采样 " + localDate.format(instant(value.lastSampleAt))];
      if (value.collecting === false) status.push("采集未运行");
      if (value.collectionError) status.push("采集或存储发生异常，历史可能不完整");
      if (value.unreadableHours) status.push(value.unreadableHours + " 个小时的历史记录读取异常");
      notice("historyNotice", status.join(" · "), value.collectionError);
      renderHourlyHistory();
    } catch (error) {
      if (pendingHistory !== controller) return;
      const reason = controller.signal.aborted ? "读取超时，请重试。" : error.message;
      notice("historyNotice", "历史刷新失败：" + reason + (previous ? " 当前保留上次读取的数据。" : ""), true);
    } finally {
      window.clearTimeout(timer);
      if (pendingHistory === controller) { pendingHistory = null; refresh.disabled = false; }
    }
  }

  $("historyHours").addEventListener("change", () => { historyPage = 0; renderHourlyHistory(); loadHistory(true); });
  $("historyMetric").addEventListener("change", renderHourlyHistory);
  $("refreshHistory").addEventListener("click", () => loadHistory(true));
  $("historyPrev").addEventListener("click", () => {
    if (history && historyPage + 1 < Math.ceil(history.buckets.length / historyPageSize)) { historyPage++; renderHourlyHistory(); }
  });
  $("historyNext").addEventListener("click", () => { if (historyPage > 0) { historyPage--; renderHourlyHistory(); } });
  window.addEventListener("pagehide", cancelHistory);

  function renderSeries(stem, field, start, end) {
    const dots = document.createDocumentFragment(), lines = [];
    let previous = null, valid = 0;
    for (const s of observations) {
      const v = s[field];
      if (v === null) { previous = null; continue; }
      const x = end === start ? 316 : 4 + 312 * (s.at - start) / (end - start), y = 72 - 68 * v / 100;
      const point = x.toFixed(2) + " " + y.toFixed(2);
      if (previous !== null && !s.gap) lines.push("M" + previous + "L" + point);
      const dot = svgNode("circle", {cx: x, cy: y, r: 2.4}), tip = svgNode("title", {});
      tip.textContent = localDate.format(s.at) + " · " + percent(v); dot.append(tip); dots.append(dot);
      previous = point; valid++;
    }
    const layer = $("sys" + stem + "Points");
    layer.replaceChildren();
    if (lines.length) layer.append(svgNode("path", {class: "sys-trace", d: lines.join(" ")}));
    layer.append(dots);
    $("sys" + stem + "History").textContent = valid + " 个有效点 · " + (observations.length - valid) + " 次空缺";
    $("sys" + stem + "Start").textContent = start !== end ? localClock.format(start) : "";
    $("sys" + stem + "End").textContent = localClock.format(end);
  }
  function renderHistory() {
    const start = observations[0].at, end = latestSample().at;
    renderSeries("Cpu", "cpu", start, end); renderSeries("Memory", "memory", start, end);
    $("sysSampleCount").textContent = observations.length + " 次采样";
    rows("sysSamples", observations.slice().reverse(), s => {
      const time = document.createElement("time");
      time.dateTime = time.title = s.stamp;
      time.textContent = localDate.format(s.at) + (s.gap && s.at !== start ? " · 此前采样中断" : "");
      return [time, s.cpu === null ? s.cpuMissing : percent(s.cpu), s.memory === null ? s.capacityMissing : percent(s.memory)];
    }, 3, "尚无样本");
  }
  function observeSystem(m) {
    const at = sampleTime(m), previous = latestSample();
    if (previous && at < previous.at) throw new Error("服务器返回了较早的采样时间。");
    const same = previous?.at === at;
    if (!same) {
      const freshRun = !previous || previous.platform !== m.platform || previous.uptime > m.uptimeSeconds;
      if (freshRun) observations.length = 0;
      const supported = m.platform === "linux" || m.platform === "windows";
      const sample = {at, stamp: m.sampledAt, seen: performance.now(), platform: m.platform, uptime: m.uptimeSeconds,
        cpu: m.host.cpuPercent, memory: usage(m.host.memory), capacityMissing: supported ? "暂无数据" : "平台未提供",
        cpuMissing: !supported ? "平台未提供" : freshRun ? "待采样" : "暂无数据",
        gap: !freshRun && (breakBeforeNext || at - previous.at > gapMs)};
      observations.push(sample);
      while (observations.length > historyLimit || at - observations[0].at > historyMs) observations.shift();
      breakBeforeNext = false;
      renderSnapshot(m, sample); renderHistory();
    }
    const sample = latestSample(), stale = performance.now() - sample.seen > 2 * pollMs;
    const clockDiff = Math.abs(Date.now() - at) > 3 * pollMs;
    $("systemStatus").classList.toggle("fw-bold", stale || clockDiff);
    notice("systemStatus", (stale ? "旧快照 · " : "") + "采样时间（本地）：" + localDate.format(at) +
      (same ? " · 采样未变，未重复计入趋势" : "") + (clockDiff ? " · 与本机时钟相差超过 45 秒，请核对快照时间" : ""));
  }
  function pauseSystem() {
    breakBeforeNext = true;
    if (pendingSystem) { pendingSystem.abort(); pendingSystem = null; }
    window.clearTimeout(unlockTimer); $("systemRefresh").disabled = false;
  }
  async function loadRelay(controller) {
    const currentView = () => pendingSystem === controller && systemVisible();
    try {
      const r = await request("/v1/admin/relay", {signal: controller.signal});
      if (!currentView()) return;
      if (![r.Active, r.MaxAllocations, r.UserBPS, r.IPBPS, r.TotalBPS, r.ToPeerBytes, r.ToClientBytes,
        r.RateDrops, r.ControlDrops, r.QuotaDenials].every(nonnegativeInt) || typeof r.Accepting !== "boolean") throw new Error();
      const speed = v => (v / 125000).toLocaleString("zh-CN", {maximumFractionDigits: 3}) + " Mbps";
      $("relayActive").textContent = r.Active + " / " + r.MaxAllocations;
      $("relayUser").textContent = speed(r.UserBPS);
      $("relayIP").textContent = speed(r.IPBPS);
      $("relayTotal").textContent = speed(r.TotalBPS);
      $("relayPeer").textContent = bytes(r.ToPeerBytes);
      $("relayClient").textContent = bytes(r.ToClientBytes);
      $("relayDrops").textContent = r.RateDrops + " / " + r.ControlDrops;
      $("relayDenials").textContent = r.QuotaDenials;
      $("relayGrid").hidden = false;
      notice("relayStatus", (r.Accepting ? "允许新分配" : "暂停新分配") + " · 累计值自服务启动起统计，不包括直连流量。");
    } catch {
      if (!currentView()) return;
      $("relayGrid").hidden = true;
      notice("relayStatus", "中继统计暂不可用。", true);
    }
  }
  async function loadSystem() {
    const button = $("systemRefresh");
    if (!systemVisible() || pendingSystem || button.disabled) return;
    const controller = new AbortController(), started = performance.now(), old = latestSample();
    pendingSystem = controller; button.disabled = true;
    if (!old) notice("systemStatus", "正在读取系统快照…");
    else if (breakBeforeNext) notice("systemStatus", "正在刷新；当前仍显示 " + localDate.format(old.at) + " 的旧快照。");
    const timeout = window.setTimeout(() => controller.abort(), 12000);
    try {
      let relay = false;
      const m = await request("/v1/admin/system", {signal: controller.signal}, true, null,
        headers => { relay = headers?.get?.("X-OpenGV-Relay-Stats") === "1"; });
      if (pendingSystem === controller && systemVisible()) {
        observeSystem(m);
        $("relayCard").hidden = !relay;
        if (relay) await loadRelay(controller);
      }
    } catch (error) {
      if (pendingSystem !== controller || !systemVisible()) return;
      breakBeforeNext = true;
      $("relayCard").hidden = true;
      const why = controller.signal.aborted ? "采样请求超时。" : error.status && ![401, 403].includes(error.status) ?
        "系统读取返回 HTTP " + error.status + "。" : error.message;
      notice("systemStatus", "刷新失败：" + why + (old ? " 当前显示旧快照，采样于 " + localDate.format(old.at) + "。" : " 尚无系统快照。"), true);
    } finally {
      window.clearTimeout(timeout);
      if (pendingSystem === controller) {
        pendingSystem = null;
        // Keep a very fast cached response from turning repeated clicks into a burst of GETs.
        const wait = 800 - (performance.now() - started);
        if (wait > 0) unlockTimer = window.setTimeout(() => { button.disabled = false; }, wait);
        else button.disabled = false;
      }
    }
  }
  $("systemRefresh").addEventListener("click", loadSystem);
  // All new operational views read detached snapshots, never the configuration editor's draft.
  const validTime = s => Number.isFinite(instant(s));
  const hasTimes = s => s && validTime(s.startedAt) && validTime(s.sampledAt);
  const hasCounts = s => s && [s.requests, s.clientErrors, s.serverErrors].every(nonnegativeInt) &&
    s.clientErrors + s.serverErrors <= s.requests && (s.avgLatencyMs === null || (Number.isFinite(s.avgLatencyMs) && s.avgLatencyMs >= 0));
  const latency = n => n === null ? "—" : n.toLocaleString("zh-CN", {maximumSignificantDigits: 3}) + " ms";
  const sampleLabel = stamp => "采样时间（本地）：" + localDate.format(instant(stamp));
  function showHealth(h) {
    if (!hasTimes(h) || !hasCounts(h) || !Array.isArray(h.buckets) || h.buckets.length > 60 ||
        h.buckets.some(b => !hasCounts(b) || !validTime(b.at)) || typeof h.build?.version !== "string" ||
        typeof h.build.goVersion !== "string") throw new Error("请求指标、分钟桶或版本字段格式无效。");
    $("healthRequests").textContent = h.requests; $("healthClientErrors").textContent = h.clientErrors;
    $("healthServerErrors").textContent = h.serverErrors; $("healthAvgLatency").textContent = latency(h.avgLatencyMs);
    $("healthVersion").textContent = h.build.version || "未提供"; $("healthGoVersion").textContent = h.build.goVersion || "未提供";
    $("healthStarted").replaceChildren(timeCell(h.startedAt));
    $("healthBucketCount").textContent = h.buckets.length + " 个分钟桶";
    const newest = h.buckets.slice().sort((a, b) => instant(b.at) - instant(a.at));
    rows("healthBuckets", newest, b => [timeCell(b.at), b.requests, b.clientErrors, b.serverErrors, latency(b.avgLatencyMs)], 5, "本次快照尚无分钟桶。");
    return sampleLabel(h.sampledAt);
  }
  function showNetwork(cfg) {
    const ice = cfg?.ice, extra = ice?.stunUrls ?? [];
    if (!nonnegativeInt(cfg?.revision) || !ice || typeof ice.stun !== "string" || typeof ice.turn !== "string" ||
        !Array.isArray(extra) || extra.some(s => typeof s !== "string") || typeof ice.turnEnabled !== "boolean" ||
        typeof ice.relayOnly !== "boolean") throw new Error("服务端网络配置格式无效。");
    const peers = new Set([ice.stun, ...extra].map(s => s.trim()).filter(Boolean));
    $("healthStun").textContent = peers.size ? peers.size + " 个已配置节点（去重）" : "未配置节点";
    $("healthTurn").textContent = (ice.turnEnabled ? (ice.relayOnly ? "仅允许中继" : "允许直连或中继") : "已停用") +
      (ice.turn ? " · 已配置中继地址" : " · 未配置中继地址");
    return (cfg.revision ? "已发布配置版本 " + cfg.revision : "尚未发布 · 当前默认配置") + " · 读取于 " + clock();
  }
  const auditActions = new Map([["admin.web.login", "后台网页登录"], ["admin.web.logout", "清理网页登录"],
    ["admin.api.login", "管理 API 登录"], ["admin.api.logout", "退出管理 API 会话"],
    ["account.create", "开通客户端账号"], ["config.update", "发布服务配置"], ["admin.password", "更改管理员密码"],
    ["risk.create", "新增拒绝访问规则"], ["risk.delete", "解除拒绝访问规则"],
    ["announcement.create", "发布公告"], ["announcement.update", "编辑公告"], ["announcement.delete", "撤回公告"]]);
  const auditResults = new Map([["success", "成功"], ["denied", "未获准"], ["failed", "失败"]]);
  let auditEvents = null;
  for (const [id, choices] of [["auditAction", auditActions], ["auditResult", auditResults]]) {
    for (const [value, label] of choices) { const option = document.createElement("option"); option.value = value; option.textContent = label; $(id).append(option); }
    $(id).addEventListener("change", renderAudit);
  }
  function renderAudit() {
    const action = $("auditAction").value, result = $("auditResult").value;
    const data = (auditEvents || []).filter(e => (action === "all" || e.action === action) && (result === "all" || e.result === result));
    $("auditCount").textContent = auditEvents ? "匹配 " + data.length + " / " + auditEvents.length + " 条" : "—";
    rows("auditEvents", data, e => {
      const result = document.createElement("span");
      result.className = e.result === "success" ? "badge bg-success-subtle text-success-emphasis" : "badge bg-danger-subtle text-danger-emphasis";
      result.textContent = auditResults.get(e.result);
      return [timeCell(e.at), auditActions.get(e.action), result, e.status];
    }, 4, !auditEvents ? "尚无可显示的操作快照。" : auditEvents.length ? "没有符合当前筛选条件的操作。" : "本次快照没有可显示的管理操作。");
  }
  function showAudit(a) {
    if (!hasTimes(a) || !nonnegativeInt(a.capacity) || !Array.isArray(a.events) || a.events.length > a.capacity) throw new Error("操作快照格式无效。");
    auditEvents = a.events.filter(e => e && auditActions.has(e.action) && auditResults.has(e.result) && validTime(e.at) &&
      Number.isInteger(e.status) && e.status >= 100 && e.status < 600).map(({at, action, result, status}) => ({at, action, result, status}));
    auditEvents.sort((a, b) => instant(b.at) - instant(a.at)); renderAudit();
    $("auditWindow").textContent = "本次进程始于 " + localDate.format(instant(a.startedAt)) + "（本地），最多保留 " + a.capacity + " 条。" +
      (a.events.length === auditEvents.length ? "" : "另有 " + (a.events.length - auditEvents.length) + " 条未识别记录已省略。");
    return sampleLabel(a.sampledAt);
  }
  // One cancellable batch per visible view; one bad response never hides the other health panel.
  const opViews = {
    health: [{url: "/v1/admin/health", id: "healthNotice", show: showHealth, empty: () => rows("healthBuckets", [], () => [], 5, "尚无可显示的分钟快照。")},
      {url: configURL, id: "healthNetwork", show: showNetwork}],
    audit: [{url: "/v1/admin/audit", id: "auditNotice", show: showAudit, empty: renderAudit}]
  };
  const opFlights = new Map();
  function pauseOps(view) {
    opFlights.get(view)?.abort(); opFlights.delete(view); $(view + "Refresh").disabled = false;
  }
  async function loadOps(view, manual = false) {
    const visible = () => !document.hidden && section === view && window.location.hash.slice(1).split("?", 1)[0] === view;
    if (!visible() || opFlights.has(view)) return;
    const controller = new AbortController(), button = $(view + "Refresh");
    const active = () => opFlights.get(view) === controller && visible();
    opFlights.set(view, controller); button.disabled = true;
    const timer = window.setTimeout(() => controller.abort(), 12000);
    try {
      await Promise.all(opViews[view].map(async source => {
        if (source.url === configURL && source.last && !manual) return; // Refresh the config on entry/click, not every 15 s.
        if (!source.last) notice(source.id, "正在读取…");
        try {
          const data = await request(source.url, {signal: controller.signal});
          if (active()) { source.last = source.show(data); notice(source.id, source.last); }
        } catch (error) {
          if (!active()) return;
          if (!source.last) source.empty?.();
          const why = controller.signal.aborted ? "请求超时。" : error.status && error.status !== 401 ? "服务返回 HTTP " + error.status + "。" : error.message;
          notice(source.id, "读取失败：" + why + (source.last ? " 仍显示上次快照：" + source.last : " 尚无快照。"), true);
        }
      }));
    } finally {
      window.clearTimeout(timer);
      if (opFlights.get(view) === controller) { opFlights.delete(view); button.disabled = false; }
    }
  }
  for (const view of Object.keys(opViews)) $(view + "Refresh").addEventListener("click", () => loadOps(view, true));

  const passwordFields = ["adminCurrentPassword", "adminNewPassword", "adminConfirmPassword"].map($);
  let changingPassword = false, loginRequired = false;
  function lockPassword() {
    $("passwordFields").disabled = $("passwordSubmit").disabled = changingPassword || loginRequired || section !== "security" || document.hidden;
  }
  function clearPassword() { for (const field of passwordFields) { field.value = ""; field.removeAttribute("aria-invalid"); } }
  function leavePassword() {
    clearPassword();
    if (!loginRequired) notice("passwordNotice", changingPassword ? "更改请求正在处理…" : "更改成功后，请使用新密码重新登录。", false, !changingPassword);
  }
  function passwordProblem(field, text) { field.setAttribute("aria-invalid", "true"); notice("passwordNotice", text, true); field.focus(); }
  for (const field of passwordFields) field.addEventListener("input", () => field.removeAttribute("aria-invalid"));
  $("changeAdminPassword").addEventListener("submit", async event => {
    event.preventDefault();
    if ($("passwordSubmit").disabled || section !== "security" || document.hidden) return;
    const [current, next, confirm] = passwordFields;
    for (const [field, label] of [[current, "当前密码"], [next, "新密码"]]) {
      if (!field.value) return passwordProblem(field, "请输入" + label + "。");
      const length = new TextEncoder().encode(field.value).length;
      if (length < 12 || length > 128 || /[\n\r\v\f\u0085\u2028\u2029\uD800-\uDFFF]/u.test(field.value)) {
        return passwordProblem(field, label + "须为单行文本，长度为 12–128 个 UTF-8 字节。");
      }
    }
    if (next.value === current.value) return passwordProblem(next, "新密码应不同于当前密码。");
    if (confirm.value !== next.value) return passwordProblem(confirm, "两次输入的新密码不一致，请重新确认。");
    const body = JSON.stringify({currentPassword: current.value, newPassword: next.value});
    changingPassword = true; clearPassword(); lockPassword(); notice("passwordNotice", "正在更新密码，请勿重复提交…");
    const controller = new AbortController(), timer = window.setTimeout(() => controller.abort(), 15000);
    try {
      await request(passwordURL, {method: "POST", headers: {"Content-Type": "application/json"}, body, signal: controller.signal}, false);
      loginRequired = true; notice("passwordNotice", "密码已更改，全部管理员会话已失效，正在返回登录页…"); window.location.replace("/admin/");
    } catch (error) {
      if (error.status === 401) {
        loginRequired = true; notice("passwordNotice", passwordErrors[401], true);
        const link = document.createElement("a"); link.href = "/admin/"; link.textContent = "返回登录页"; $("passwordNotice").append(" ", link);
      } else {
        notice("passwordNotice", controller.signal.aborted ? "等待确认超时，更改结果未知；请核对登录状态后再操作。" : error.message, true);
      }
    } finally { window.clearTimeout(timer); changingPassword = false; lockPassword(); }
  });
  window.addEventListener("pagehide", leavePassword);

  // Only keep the active management view in memory. Never persist form or rule text.
  const riskKinds = new Map([["ip", "IP / 网段"], ["account", "账号"], ["device", "设备 ID"]]);
  function moderationState(route, prefix, key) {
    return {route, prefix, key, url: "/v1/admin/" + route, items: null, page: 0, read: null, writing: false, visit: 0};
  }
  const risk = moderationState("risk-rules", "risk", "rules");
  const announcements = moderationState("announcements", "announcement", "announcements");
  const moderation = new Map([[risk.route, risk], [announcements.route, announcements]]);
  let editing = null; // The version the administrator actually saw, not the latest background result.
  const field = (p, suffix) => $(p.prefix + suffix);
  const visibleModeration = p => section === p.route && window.location.hash.slice(1).split("?", 1)[0] === p.route;
  const writable = p => visibleModeration(p) && p.items !== null && !p.read && !p.writing;
  const codePoints = text => Array.from(text).length;
  function validModerationRow(p, row) {
    if (!row || typeof row.id !== "string" || !/^[a-f0-9]{32}$/.test(row.id) || (row.expiresAt != null && !validTime(row.expiresAt))) return false;
    if (p === risk) return riskKinds.has(row.kind) && typeof row.value === "string" && !!row.value &&
      (row.reason == null || typeof row.reason === "string") && validTime(row.createdAt);
    return typeof row.title === "string" && codePoints(row.title) <= 96 && typeof row.body === "string" && codePoints(row.body) <= 2048 &&
      validTime(row.publishedAt) && validTime(row.updatedAt) && Number.isSafeInteger(row.version) && row.version >= 1;
  }
  function lockModeration(p) {
    const busy = !!p.read || p.writing, locked = !writable(p), count = p.items?.length || 0;
    field(p, "Fields").disabled = locked;
    field(p, "Refresh").disabled = busy;
    field(p, "Form").setAttribute("aria-busy", String(busy));
    for (const button of field(p, "Rows").querySelectorAll("button")) button.disabled = locked;
    field(p, "Prev").disabled = locked || p.page <= 0;
    field(p, "Next").disabled = locked || (p.page + 1) * pageSize >= count;
    if (p === announcements) $("announcementSubmit").disabled = !!editing?.stale;
  }
  function refreshExpiry(tag) {
    const expires = tag.dataset.expires, expired = !!expires && Date.parse(expires) <= Date.now();
    const label = !expires ? "永不过期" : expired ? "已过期" : "未到期";
    if (tag.textContent === label) return;
    tag.textContent = label;
    tag.className = "badge " + (expired ? "bg-secondary-subtle text-secondary-emphasis" : "bg-success-subtle text-success-emphasis");
  }
  function expiryCell(stamp) {
    const wrap = document.createElement("div"), tag = document.createElement("span");
    tag.dataset.expires = stamp || ""; refreshExpiry(tag); wrap.append(tag);
    if (stamp) { const time = timeCell(stamp); time.className = "d-block small text-secondary mt-1"; wrap.append(time); }
    return wrap;
  }
  function actionButton(text, label, run, danger) {
    const button = document.createElement("button"); button.type = "button";
    button.className = "btn btn-sm " + (danger ? "btn-outline-danger" : "btn-outline-secondary");
    button.textContent = text; button.setAttribute("aria-label", label); button.addEventListener("click", run); return button;
  }
  function ruleCells(r) {
    return [riskKinds.get(r.kind), r.value, r.reason || "—", timeCell(r.createdAt), expiryCell(r.expiresAt),
      actionButton("解除", "解除规则：" + r.value, () => {
        if (writable(risk) && window.confirm("解除这条「" + riskKinds.get(r.kind) + "：" + r.value + "」规则？其他匹配规则仍然有效。")) {
          writeModeration(risk, "DELETE", r, null, "规则已解除。");
        }
      }, true)];
  }
  function announcementCells(a) {
    const content = document.createElement("div"), title = document.createElement("strong"), details = document.createElement("details");
    const summary = document.createElement("summary"), body = document.createElement("div");
    title.textContent = a.title; body.className = "notice-body mt-1"; body.textContent = a.body;
    summary.textContent = "查看正文"; details.append(summary, body); content.append(title, details);
    const dates = document.createElement("div"), published = timeCell(a.publishedAt), updated = timeCell(a.updatedAt);
    dates.append("发布 ", published, document.createElement("br"), "更新 ", updated);
    const buttons = document.createElement("div"); buttons.className = "btn-list";
    buttons.append(actionButton("编辑", "编辑公告：" + a.title, () => startEditing(a)),
      actionButton("撤回", "撤回公告：" + a.title, () => {
        if (writable(announcements) && window.confirm("撤回公告「" + a.title + "」（版本 " + a.version + "）？客户端将不再收到该公告。")) {
          writeModeration(announcements, "DELETE", a, null, "公告已撤回。");
        }
      }, true));
    return [content, dates, a.version, expiryCell(a.expiresAt), buttons];
  }
  function renderModeration(p) {
    const list = p.items || [], pages = Math.ceil(list.length / pageSize);
    p.page = Math.max(0, Math.min(p.page, pages - 1));
    rows(p.prefix + "Rows", list.slice(p.page * pageSize, (p.page + 1) * pageSize), p === risk ? ruleCells : announcementCells,
      p === risk ? 6 : 5, p.items === null ? "尚无可显示的快照。" : p === risk ? "当前没有拒绝访问规则。" : "尚未发布公告。");
    field(p, "Page").textContent = p.items === null ? "—" : "共 " + list.length + " 条" + (pages ? " · 第 " + (p.page + 1) + " / " + pages + " 页" : "");
    lockModeration(p);
  }
  function resetEditor() {
    editing = null; $("announcementForm").reset(); $("announcementFormTitle").textContent = "发布公告";
    $("announcementSubmit").textContent = "发布公告"; $("announcementCancel").hidden = true;
  }
  function riskHint() {
    const kind = $("riskKind").value, input = $("riskValue");
    const hints = {ip: ["192.0.2.0/24", "单个 IPv4、IPv6 地址或 CIDR 网段。"], account: ["lab-user", "输入客户端账号，按规范账号名匹配。"],
      device: ["000000101", "输入恰好九位数字，保留开头的零。"]};
    [input.placeholder, $("riskValueHelp").textContent] = hints[kind]; input.inputMode = kind === "device" ? "numeric" : "text";
  }
  function clearDraft(p) {
    if (p === risk) { $("riskForm").reset(); riskHint(); } else resetEditor();
  }
  function leaveModeration(p) {
    p.visit++; p.read?.abort(); p.read = null; p.items = null; p.page = 0; clearDraft(p); renderModeration(p);
    notice(p.prefix + "Notice", "等待读取…");
  }
  function moderationError(p, err, reading = false) {
    switch (err.status) {
      case 400: return p === risk ? "规则格式无效，请核对匹配值和到期时间。" : "公告格式无效，请核对标题、正文、版本和到期时间。";
      case 401: return "管理员登录已过期，请重新登录。";
      case 403: return "当前操作未获准，请核对管理权限后刷新。";
      case 404: return reading ? "当前服务没有此管理接口。" : "记录已不存在，请核对最新列表。";
      case 409: return p === risk ? "同类型的规范匹配值已存在（含过期规则）。请先解除原规则再添加。" : "公告版本冲突，操作未执行。请核对最新列表，再按当前版本操作。";
      case 422: return p === announcements ? "公告已达 128 条上限，请先撤回旧公告再发布。" : "规则未通过服务端校验。";
      default: return err.message;
    }
  }
  async function readModeration(p, message = "", warning = false) {
    if (!visibleModeration(p) || p.read || p.writing) return;
    const controller = new AbortController(); p.read = controller; lockModeration(p);
    const live = () => p.read === controller && visibleModeration(p);
    const timer = window.setTimeout(() => controller.abort(), 12000);
    notice(p.prefix + "Notice", message || "正在读取…", warning);
    try {
      const data = await request(p.url, {signal: controller.signal}), list = data?.[p.key];
      if (!live()) return;
      if (!Array.isArray(list) || (p === announcements && list.length > 128) ||
          !list.every(row => validModerationRow(p, row)) || new Set(list.map(row => row.id)).size !== list.length) throw new Error("服务端列表格式无效。");
      const stamp = p === risk ? "createdAt" : "publishedAt";
      p.items = list.sort((a, b) => instant(b[stamp]) - instant(a[stamp]) || a.id.localeCompare(b.id));
      if (p === announcements && editing && !list.some(a => a.id === editing.id && a.version === editing.version)) {
        editing.stale = true; message += " 草稿已保留；请复制要保留的改动，再从列表选择最新版本编辑，或取消编辑。"; warning = true;
      }
      notice(p.prefix + "Notice", (message ? message.trim() + " " : "") + "已读取 " + list.length + " 条 · " + clock(), warning);
    } catch (error) {
      if (!live()) return;
      p.items = null;
      if (error.status === 401 || error.status === 403) clearDraft(p);
      notice(p.prefix + "Notice", (message ? message + " " : "") + "读取失败：" + (controller.signal.aborted ? "请求超时，请刷新。" : moderationError(p, error, true)), true);
    } finally {
      window.clearTimeout(timer);
      if (live()) { p.read = null; renderModeration(p); }
    }
  }
  // Use a local civil time (including the browser's DST rules), never append 'Z' to a form value.
  function localInput(stamp) {
    const d = new Date(instant(stamp)), pad = n => String(n).padStart(2, "0");
    return String(d.getFullYear()).padStart(4, "0") + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + "T" + pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds()) + "." + String(d.getMilliseconds()).padStart(3, "0");
  }
  function expiryInput(input, original) {
    if (!input.value && !input.validity.badInput) return null;
    const d = new Date(input.value);
    if (!Number.isFinite(+d) || localInput(d.toISOString()).slice(0, 16) !== input.value.slice(0, 16)) throw new Error("请输入有效的本地日期和时间。");
    const value = original && input.value === original.local ? original.expiresAt : d.toISOString();
    if (instant(value) <= Date.now()) throw new Error("到期时间须晚于当前时间，或留空表示永不过期。");
    return value;
  }
  function startEditing(a) {
    if (!writable(announcements)) return;
    if ([$("announcementTitle"), $("announcementBody"), $("announcementExpiry")].some(el => el.value) &&
        !window.confirm("用列表中的版本替换当前公告草稿？")) return;
    $("announcementTitle").value = a.title; $("announcementBody").value = a.body;
    $("announcementExpiry").value = a.expiresAt ? localInput(a.expiresAt) : "";
    editing = {id: a.id, version: a.version, expiresAt: a.expiresAt || null, local: $("announcementExpiry").value, stale: false};
    $("announcementFormTitle").textContent = "编辑公告 · 版本 " + a.version;
    $("announcementSubmit").textContent = "保存修改"; $("announcementCancel").hidden = false;
    notice("announcementNotice", "正在编辑列表中的版本 " + a.version + "。"); lockModeration(announcements); $("announcementTitle").focus();
  }
  async function writeModeration(p, method, target, payload, success) {
    if (!writable(p)) return;
    const visit = p.visit, controller = new AbortController(), timer = window.setTimeout(() => controller.abort(), 12000);
    const live = () => p.visit === visit && visibleModeration(p);
    let message = success, warning = false, reread = true;
    p.writing = true; lockModeration(p); notice(p.prefix + "Notice", "正在提交，请稍候…");
    let url = p.url + (target ? "/" + target.id : "");
    if (p === announcements && method === "DELETE") url += "?version=" + target.version;
    const opts = {method, signal: controller.signal};
    if (payload !== null) { opts.headers = {"Content-Type": "application/json"}; opts.body = JSON.stringify(payload); }
    try {
      const status = method === "DELETE" ? 204 : method === "POST" ? 201 : 200;
      const saved = await request(url, opts, method !== "DELETE", status);
      if (!live()) return;
      if (method !== "DELETE" && !validModerationRow(p, saved)) throw new Error("服务端确认格式无效。");
      if (method !== "DELETE" || (p === announcements && editing?.id === target.id)) clearDraft(p);
      if (method === "POST") p.page = 0;
    } catch (error) {
      if (!live()) return;
      warning = true; message = moderationError(p, error);
      if (error.status === 401 || error.status === 403) { clearDraft(p); p.items = null; reread = false; }
      else if (error.status === 400 || error.status === 422) reread = false;
      else if (!error.status || error.status >= 500) message = "提交结果待核对，请先查看最新列表，勿重复提交。 " + (controller.signal.aborted ? "等待确认超时。" : message);
      if (p === announcements && method === "PUT" && (error.status === 404 || error.status === 409)) editing.stale = true;
    } finally {
      window.clearTimeout(timer); p.writing = false;
      if (visibleModeration(p)) {
        if (!live()) readModeration(p); // A fresh visit must reconcile a write that was already sent.
        else if (reread) readModeration(p, message, warning);
        else { notice(p.prefix + "Notice", message, warning); renderModeration(p); }
      }
    }
  }
  for (const p of moderation.values()) {
    field(p, "Refresh").addEventListener("click", () => readModeration(p));
    for (const [suffix, offset] of [["Prev", -1], ["Next", 1]]) field(p, suffix).addEventListener("click", () => {
      if (writable(p)) { p.page += offset; renderModeration(p); }
    });
  }
  $("riskKind").addEventListener("change", riskHint);
  $("riskForm").addEventListener("submit", event => {
    event.preventDefault(); if (!writable(risk)) return;
    try {
      const kind = $("riskKind").value, raw = $("riskValue").value, value = kind === "device" ? raw : raw.trim();
      if (!riskKinds.has(kind) || !value) throw new Error("请输入有效的匹配值。");
      if (kind === "device" && !/^\d{9}$/.test(value)) throw new Error("设备 ID 必须恰好是九位数字，保留开头的零。");
      if (kind === "account" && !/^[A-Za-z0-9._-]{3,64}$/.test(value)) throw new Error("账号限 3–64 个字母、数字、点、短横线或下划线。");
      const rule = {kind, value, expiresAt: expiryInput($("riskExpiry"))}, reason = $("riskReason").value.trim();
      if (reason) rule.reason = reason;
      writeModeration(risk, "POST", null, rule, "规则已新增。");
    } catch (error) { notice("riskNotice", error.message, true); }
  });
  $("announcementCancel").addEventListener("click", () => { resetEditor(); lockModeration(announcements); notice("announcementNotice", "已取消编辑。"); });
  $("announcementForm").addEventListener("submit", event => {
    event.preventDefault(); if (!writable(announcements) || editing?.stale) return;
    try {
      const title = $("announcementTitle").value.trim(), body = $("announcementBody").value;
      if (!title || codePoints(title) > 96 || !body.trim() || codePoints(body) > 2048) throw new Error("请填写标题（1–96 个字符）和正文（1–2048 个字符）。");
      const payload = {title, body, expiresAt: expiryInput($("announcementExpiry"), editing)};
      if (editing) payload.version = editing.version;
      writeModeration(announcements, editing ? "PUT" : "POST", editing, payload, editing ? "公告已更新。" : "公告已发布。");
    } catch (error) { notice("announcementNotice", error.message, true); }
  });
  window.addEventListener("pagehide", () => { const p = moderation.get(section); if (p) leaveModeration(p); });
  window.addEventListener("pageshow", event => { const p = moderation.get(section); if (p && event.persisted) readModeration(p); });

  function setMenu(open) {
    $("sidebar").classList.toggle("is-open", open);
    $("menuToggle").setAttribute("aria-expanded", String(open));
  }
  function activate(focusHeading) {
    const [route, params = ""] = window.location.hash.slice(1).split("?", 2);
    const next = sections.has(route) ? route : "overview";
    if (section === "accounts" && next !== section) $("newPassword").value = "";
    const was = section; section = next;
    if (was === "system" && section !== "system") pauseSystem();
    if (was === "overview" && section !== was) cancelHistory();
    if (was === "devices" && (section !== was || deviceRoute !== params)) leaveDeviceProfiles();
    if (Object.hasOwn(opViews, was) && section !== was) pauseOps(was);
    if (was === "security" && section !== was) leavePassword();
    if (moderation.has(was) && section !== was) leaveModeration(moderation.get(was));
    lockPassword(); $("activityTools").hidden = !activityViews.has(section);
    for (const key of sections.keys()) $("view-" + key).hidden = key !== section;
    for (const link of nav) {
      const active = link.dataset.section === section;
      link.classList.toggle("active", active);
      if (active) link.setAttribute("aria-current", "page");
      else link.removeAttribute("aria-current");
    }
    $("pageTitle").textContent = sections.get(section);
    document.title = sections.get(section) + " · OpenGV 管理控制台";
    setMenu(false);
    if (focusHeading) { $("pageTitle").focus({preventScroll: true}); window.scrollTo(0, 0); }
    if (section === "devices") {
      const query = new URLSearchParams(params), requested = query.get("account") || "";
      if (was !== section || deviceRoute !== params) {
        deviceRoute = params; scope = requested; page = 0;
        $("deviceQuery").value = ""; $("deviceIdentity").value = "all";
        $("deviceStatus").value = query.get("status") === "online" ? "online" : "all";
      }
      renderDevices();
    }
    if (section === "settings") { if (!current) loadConfig(); }
    else if (section === "accounts") { if (!creating && was !== section) loadAccounts(); }
    else if (moderation.has(section) && section !== was) readModeration(moderation.get(section));
    else if (section === "system") loadSystem();
    else if (Object.hasOwn(opViews, section)) loadOps(section, true);
    else if (activityViews.has(section)) loadActivity();
    if (section === "overview") loadHistory();
  }
  $("menuToggle").addEventListener("click", () => setMenu($("menuToggle").getAttribute("aria-expanded") !== "true"));
  document.addEventListener("keydown", e => {
    if (e.key === "Escape" && $("menuToggle").getAttribute("aria-expanded") === "true") { setMenu(false); $("menuToggle").focus(); }
  });
  for (const link of nav) link.addEventListener("click", () => setMenu(false));
  window.addEventListener("hashchange", () => activate(true));
  for (const [id, event] of [["deviceQuery", "input"], ["deviceStatus", "change"], ["deviceIdentity", "change"]]) {
    $(id).addEventListener(event, () => { page = 0; renderDevices(); });
  }
  $("devicePrev").addEventListener("click", () => { page--; renderDevices(); });
  $("deviceNext").addEventListener("click", () => { page++; renderDevices(); });
  $("deviceClear").addEventListener("click", () => {
    scope = ""; page = 0; $("deviceQuery").value = ""; $("deviceStatus").value = "all"; $("deviceIdentity").value = "all";
    if (window.location.hash !== "#devices") window.location.hash = "devices";
    renderDevices();
  });
  $("accountQuery").addEventListener("input", renderAccounts);
  $("reloadAccounts").addEventListener("click", () => loadAccounts());
  $("signalQuery").addEventListener("input", renderSignals);
  $("signalFilter").addEventListener("change", renderSignals);
  form.addEventListener("input", () => { configDirty = true; preview(); });
  $("reload").addEventListener("click", () => {
    if ((!configDirty && !needsReload) || window.confirm("重新读取会覆盖此页的配置草稿，继续吗？")) loadConfig();
  });
  $("refreshActivity").addEventListener("click", loadActivity);
  function refreshVisible() {
    const p = moderation.get(section);
    if (p && !document.hidden) field(p, "Rows").querySelectorAll("[data-expires]").forEach(refreshExpiry);
    if (section === "system") { if (systemVisible()) loadSystem(); else pauseSystem(); }
    if (Object.hasOwn(opViews, section)) { if (document.hidden) pauseOps(section); else loadOps(section); }
    if (!document.hidden && activityViews.has(section)) loadActivity();
    if (section === "overview") { if (document.hidden) cancelHistory(); else loadHistory(); }
  }
  document.addEventListener("visibilitychange", () => {
    if (document.hidden && section === "security") leavePassword();
    lockPassword(); refreshVisible();
  });
  window.setInterval(refreshVisible, pollMs);
  activate(false);
})();
