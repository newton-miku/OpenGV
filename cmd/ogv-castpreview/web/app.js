(() => {
  "use strict";
  const $ = (id) => document.getElementById(id);
  const role = location.pathname === "/share" ? "owner" : location.pathname === "/watch" ? "view" : "";
  const credentialName = role === "owner" ? "owner" : "invite";
  const validToken = (s) => typeof s === "string" && /^[!-~]{1,1024}$/.test(s);
  const validRound = (s) => typeof s === "string" && s.length > 0;
  let key = "";
  // Only the in-memory copy is used. Never put credentials into storage, query strings or logs.
  try {
    const values = new URLSearchParams(location.hash.slice(1)).getAll(credentialName);
    if (location.hash) history.replaceState(null, "", location.pathname + location.search);
    if (values.length === 1 && validToken(values[0])) key = values[0];
  } catch { /* A page that cannot scrub its URL stays inactive. */ }

  const pcOK = window.isSecureContext && typeof window.RTCPeerConnection === "function";
  const supported = role && pcOK && (role === "view" || typeof navigator.mediaDevices?.getDisplayMedia === "function");
  const blank = () => ({ phase: "idle", round: "", name: "", offer: "" });
  const video = $("remote-video"), status = $("status");
  let state = blank(), peer = null, link = "", linkHelp = "", known = false;
  let command = "", note = null, paused = false, closed = false, epoch = 0, ownedRound = "";
  let timer = 0, polling = false;
  const info = (text, kind = "idle") => ({ text, kind });
  const inSession = (p) => !closed && p === peer && !p.abort.signal.aborted;
  const assertCurrent = (p) => { if (!inSession(p)) throw new Problem("superseded"); };
  const networkTip = "请确认两端局域网互通，检查访客 Wi-Fi、客户端隔离、VPN 和防火墙后再生成新邀请。";
  class Problem extends Error { constructor(code) { super("cast"); this.code = code; } }
  const authFailure = (e) => e instanceof Problem && [401, 403, 410].includes(e.code);
  function reason(e) {
    if (authFailure(e)) return "邀请或凭据已失效。请通过启动器或新的完整邀请重新进入。";
    if (e?.code === 409) return "本轮已改变或申请已被处理。请检查发送端状态，使用新邀请重试。";
    if (e?.code === "ice" || e?.code === "host") return "没有完成局域网地址收集。" + networkTip;
    if (e?.code === "format") return "会话数据不符合单路只读视频格式，本轮未继续。";
    if (e?.code === "url") return "启动配置中的观看地址无效。请检查配对地址或 HTTPS 观看地址。";
    if (e?.code === "source") return "未取得一条可用的屏幕视频轨，请重新选择正在显示的窗口。";
    if (e?.name === "NotAllowedError" || e?.name === "AbortError") return "屏幕选择已取消或未获许可，本轮已结束。";
    if (e?.name === "NotReadableError") return "系统未能读取选定画面。请检查系统屏幕录制权限，再生成新邀请。";
    if (e?.code === "network" || typeof e?.code === "number") return "信令请求未完成。请检查预览程序、网络和证书，再检查状态。";
    return "浏览器未完成视频协商。请使用新版桌面浏览器并重新生成邀请。";
  }

  function message() {
    if (!role) return info("请从预览程序进入发送页或使用完整观看邀请。", "error");
    if (!supported) return info(!window.isSecureContext ? "此页面不是受信任的浏览器上下文。请使用桌面配对、受信任的 HTTPS 地址或本机回环地址。" : "当前浏览器缺少所需的 WebRTC 或屏幕选择功能。请使用新版桌面 Edge 或 Chrome。", "error");
    if (command === "creating") return info("正在生成本轮邀请…", "working");
    if (command === "stopping") return info("本机已结束本轮，正在通知对方…", "working");
    if (note) return note;
    if (role === "owner") {
      if (!key) return info("缺少本机凭据。请由预览程序重新打开发送页。", "error");
      if (!known) return info("正在检查本机投屏状态…", "working");
      if (peer) {
        if (peer.step === "picker") return info("请在浏览器选择器中选择要共享的窗口或屏幕。", "working");
        if (peer.step !== "signaled") return info("已选择画面，正在协商局域网视频通道…", "working");
        return peer.connected ? info("正在发送所选画面。是否收到首帧以接收端为准。", "on") : info("已同意，等待媒体直连…", "working");
      }
      if (state.phase === "invite") return info("邀请已生成，等待一位观看者申请（邀请有效期 5 分钟）。", "working");
      if (state.phase === "pending") return info("收到观看申请，尚未共享任何画面。", "working");
      if (state.phase === "live") return info("本轮已被处理，此页面没有开始采集。可手动结束本轮。", "working");
      return info("尚未投屏。生成邀请后，再决定是否共享画面。");
    }
    if (peer?.frame) return info("已连接 · 已收到并显示发送端画面。", "on");
    if (peer?.step === "awaiting") return info("观看申请已送达，等待发送端同意并选择屏幕。", "working");
    if (peer?.step === "receiving") return info("发送端已同意，正在等待第一帧画面…", "working");
    if (peer) return info("正在准备只读视频通道并发送申请…", "working");
    if (!key) return info("没有有效的观看邀请。请重新打开完整邀请；刷新后也需重新进入。", "error");
    return info("邀请已载入。填写称呼并申请观看，发送端同意后才开始传输。");
  }
  function draw() {
    const owner = role === "owner", view = role === "view";
    const pending = owner && known && state.phase === "pending";
    $("owner-panel").hidden = !owner; $("viewer-panel").hidden = !view; $("player-panel").hidden = !view;
    $("invite-create").disabled = !owner || !supported || !key || !known || paused || !!command || !!peer || !["idle", "invite"].includes(state.phase);
    $("invite-create").textContent = state.phase === "invite" ? "重新生成邀请" : "生成观看邀请";
    $("invite-box").hidden = !link; if ($("invite-link").value !== link) $("invite-link").value = link; $("invite-help").textContent = linkHelp;
    $("request-box").hidden = !pending; $("request-name").textContent = state.name || "这位观看者";
    $("share-approve").hidden = !pending; $("share-approve").disabled = !pending || !state.offer || !supported || !key || paused || !!command || !!peer;
    $("owner-end").hidden = !owner || !state.round || state.phase === "idle"; $("share-stop").disabled = !owner || !state.round || !key || !!command;
    $("share-stop").textContent = state.phase === "invite" ? "撤销邀请" : peer || state.phase === "live" ? "停止共享" : "结束本轮";
    $("viewer-name").disabled = !view || !supported || !key || !!peer;
    $("viewer-join").disabled = !view || !supported || !key || paused || !!peer || !!command;
    $("viewer-end").hidden = !view || !peer; $("viewer-stop").disabled = !view || !peer || !!command;
    $("retry").hidden = !owner || !key || !paused || !!command || closed;
    const picture = view && !!peer?.frame;
    video.setAttribute("aria-hidden", String(!picture)); $("video-veil").hidden = picture;
    $("picture-info").textContent = picture ? peer.frame : "无画面";
    $("play-video").hidden = !view || !peer?.playBlocked || picture;
    const m = message(); if (status.textContent !== m.text) status.textContent = m.text; status.parentElement.dataset.kind = m.kind;
  }
  function clearLink() { link = ""; linkHelp = ""; $("copy-note").textContent = ""; }
  function inviteAddress(raw, token) {
    let url; try { url = new URL(raw); } catch { throw new Problem("url"); }
    const desk = url.protocol === "ogvcast:", loop = url.protocol === "http:" && ["127.0.0.1", "localhost", "[::1]"].includes(url.hostname);
    if (!validToken(token) || url.username || url.password || url.hash || !url.hostname || url.pathname !== "/watch" || !(desk || loop || url.protocol === "https:") || (desk && !url.searchParams.get("cert"))) throw new Problem("url");
    url.hash = new URLSearchParams({ invite: token }).toString();
    return { value: url.href, help: desk ? "让观看者打开同一预览程序，选择「接收投屏」，粘贴整条邀请（包括证书和末尾邀请段）。" : loop ? "这是本机回环邀请，只能在这台设备的浏览器中打开。" : "将完整邀请交给观看者，在受信任的 HTTPS 浏览器页面打开。", };
  }

  async function api(path, token, body, { json = true, keepalive = false } = {}) {
    if (!validToken(token)) throw new Problem(401);
    const sending = body !== undefined, abort = new AbortController();
    const deadline = setTimeout(() => abort.abort(), 12000);
    try {
      const headers = { Authorization: "Bearer " + token, Accept: "application/json" };
      if (sending) headers["Content-Type"] = "application/json; charset=utf-8";
      const response = await fetch(path, { method: sending ? "POST" : "GET", headers,
        body: sending ? JSON.stringify(body) : undefined, signal: abort.signal, keepalive,
        mode: "same-origin", redirect: "error", credentials: "omit", cache: "no-store", referrerPolicy: "same-origin" });
      if (!response.ok) throw new Problem(response.status);
      return json ? await response.json() : null;
    } catch (e) { if (e instanceof Problem) throw e; throw new Problem("network"); }
    finally { clearTimeout(deadline); }
  }
  function currentStop(explicit = false) {
    if (role === "owner" && key && state.phase !== "idle" && state.round && (explicit || ownedRound === state.round)) return { path: "/api/owner/stop", token: key, round: state.round };
    if (role === "view" && peer?.lease && peer.round) return { path: "/api/view/stop", token: peer.lease, round: peer.round };
    return null;
  }
  const tellStop = (s, keepalive = false) => api(s.path, s.token, { round: s.round }, { json: false, keepalive });
  const stopTracks = (stream) => { if (stream) for (const track of stream.getTracks()) track.stop(); };
  function release() {
    const p = peer; peer = null;
    if (p) {
      p.abort.abort(); clearTimeout(p.watchdog);
      if (p.rvfc != null) video.cancelVideoFrameCallback?.(p.rvfc);
      stopTracks(p.local); stopTracks(p.remote); p.pc?.close();
      p.lease = ""; p.offer = "";
    }
    video.pause(); video.srcObject = null;
  }
  async function endRound(text, kind = "idle", explicit = false) {
    if (closed || command === "stopping") return;
    const target = currentStop(explicit); ++epoch; release(); clearLink(); state = blank(); ownedRound = "";
    if (role === "view") key = "";
    command = target ? "stopping" : ""; note = info(text, kind); draw();
    if (target) {
      try { await tellStop(target, true); }
      catch (e) {
        if (closed) return;
        if (e?.code !== 409 && e?.code !== 410) {
          if (role === "owner") { known = false; paused = true; if (e?.code === 401 || e?.code === 403) key = ""; }
          note = info(text + " 本机媒体已关闭；服务端结束状态未确认。", "error");
        }
      }
    }
    if (!closed) { command = ""; ++epoch; draw(); schedule(0); }
  }
  function newAttempt(round, offer = "") {
    ++epoch; note = null;
    peer = { round, offer, lease: "", abort: new AbortController(), pc: null, local: null, remote: null,
      rvfc: null, watchdog: 0, frame: "", connected: false, playBlocked: false, step: "", answered: false };
    return peer;
  }
  function armDeadline(p) {
    clearTimeout(p.watchdog);
    if ((role === "owner" && p.connected) || (role === "view" && p.frame)) return;
    p.watchdog = setTimeout(() => { if (inSession(p)) void endRound("没有收到" + (role === "view" ? "第一帧画面。" : "直连确认。") + networkTip, "error"); }, 45000);
  }

  // Do not answer other media sections, an incoming stream, or relay candidates.
  // Inspect (never rewrite) the browser SDP; the original string goes on the wire.
  function checkedSDP(sdp, direction, needHosts = true) {
    if (typeof sdp !== "string" || !sdp.length || sdp.length > 262144) throw new Problem("format");
    const lines = sdp.split(/\r?\n/), media = lines.filter(l => l.startsWith("m="));
    const parts = media[0]?.split(" ") || []; if (media.length !== 1 || parts[0] !== "m=video" || !/^[1-9][0-9]*$/.test(parts[1]) || !["UDP/TLS/RTP/SAVPF", "TCP/TLS/RTP/SAVPF"].includes(parts[2])) throw new Problem("format");
    const dirs = lines.filter(l => /^a=(sendrecv|recvonly|sendonly|inactive)$/.test(l));
    if (!dirs.length || dirs.some(l => l !== "a=" + direction)) throw new Problem("format");
    const candidates = lines.filter(l => l.startsWith("a=candidate:"));
    if (candidates.some(l => !/\s+typ host(?:\s|$)/.test(l))) throw new Problem("format");
    if (needHosts && !candidates.length) throw new Problem("host");
    return sdp;
  }
  function completeICE(p) {
    assertCurrent(p); const pc = p.pc, signal = p.abort.signal;
    if (pc.iceGatheringState === "complete") return Promise.resolve();
    return new Promise((resolve, reject) => {
      const finish = (error) => {
        clearTimeout(limit); pc.removeEventListener("icegatheringstatechange", check); signal.removeEventListener("abort", cancel);
        if (error) reject(error); else resolve();
      };
      const cancel = () => finish(new Problem("superseded"));
      const check = () => { if (signal.aborted) cancel(); else if (pc.iceGatheringState === "complete") finish(); };
      const limit = setTimeout(() => finish(new Problem("ice")), 20000);
      pc.addEventListener("icegatheringstatechange", check); signal.addEventListener("abort", cancel, { once: true }); check();
    });
  }
  async function localSDP(p, type, direction) {
    const pc = p.pc, desc = type === "offer" ? await pc.createOffer() : await pc.createAnswer();
    assertCurrent(p); await pc.setLocalDescription(desc); assertCurrent(p);
    await completeICE(p); assertCurrent(p);
    if (pc.iceGatheringState !== "complete" || pc.localDescription?.type !== type) throw new Problem("ice");
    return checkedSDP(pc.localDescription.sdp, direction);
  }
  function openPeer(p) {
    assertCurrent(p);
    const pc = new RTCPeerConnection({ iceServers: [] }); p.pc = pc;
    const opts = { signal: p.abort.signal };
    const check = () => {
      if (!inSession(p)) return;
      if ([pc.connectionState, pc.iceConnectionState].some(s => ["failed", "disconnected", "closed"].includes(s))) {
        void endRound("媒体直连已断开。" + networkTip, "error"); return;
      }
      p.connected = pc.connectionState === "connected" || (!pc.connectionState && ["connected", "completed"].includes(pc.iceConnectionState));
      if (role === "owner" && p.connected) clearTimeout(p.watchdog); draw();
    };
    pc.addEventListener("connectionstatechange", check, opts); pc.addEventListener("iceconnectionstatechange", check, opts);
    if (role === "view") pc.addEventListener("track", e => receiveTrack(p, e.track), opts);
    return pc;
  }
  function gotFrame(p, width, height) {
    if (!inSession(p) || video.srcObject !== p.remote || !p.remote || p.frame || width <= 0 || height <= 0) return;
    p.frame = width + " × " + height; p.playBlocked = false; clearTimeout(p.watchdog); draw();
  }
  async function play(p) {
    if (!inSession(p) || !p.remote) return;
    try { await video.play(); if (inSession(p)) { p.playBlocked = false; draw(); } }
    catch (e) {
      if (!inSession(p)) return;
      if (e?.name === "NotAllowedError") { p.playBlocked = true; draw(); }
      else void endRound("浏览器未能播放接收画面。请重新生成邀请后再试。", "error");
    }
  }
  function receiveTrack(p, track) {
    if (!inSession(p)) { track.stop(); return; }
    if (track.kind !== "video" || p.remote) { track.stop(); void endRound("收到非预期媒体轨，本轮已结束。", "error"); return; }
    const opts = { signal: p.abort.signal };
    track.addEventListener("ended", () => { if (inSession(p)) void endRound("发送端的视频轨已结束。请使用新的邀请再次观看。"); }, opts);
    p.remote = new MediaStream([track]); video.muted = true; video.srcObject = p.remote;
    // Metadata, signaling, ICE, and the track event are NOT frame evidence.
    if (typeof video.requestVideoFrameCallback === "function") {
      const frame = (_now, meta) => {
        if (!inSession(p)) return;
        p.rvfc = null;
        if (meta.width > 0 && meta.height > 0) gotFrame(p, meta.width, meta.height);
        else p.rvfc = video.requestVideoFrameCallback(frame);
      };
      p.rvfc = video.requestVideoFrameCallback(frame);
    }
    {
      // HAVE_CURRENT_DATA plus dimensions means a decoded frame, not only metadata.
      const decoded = () => {
        if (video.paused || video.readyState < 2 || !video.videoWidth || !video.videoHeight) return;
        if (typeof video.requestVideoFrameCallback === "function") {
          const quality = video.getVideoPlaybackQuality?.();
          if (!quality || !(quality.totalVideoFrames > quality.droppedVideoFrames)) return;
        }
        gotFrame(p, video.videoWidth, video.videoHeight);
      };
      for (const event of ["loadeddata", "playing", "timeupdate"]) video.addEventListener(event, decoded, opts);
    }
    video.addEventListener("error", () => { if (inSession(p)) void endRound("浏览器解码出错，本轮已结束。", "error"); }, opts);
    void play(p);
  }

  // Epoch discards late GETs across commands. Peer identity fences late RTC work.
  function schedule(delay = 1600) {
    clearTimeout(timer);
    if (closed || paused || !supported || (role === "owner" ? !key : !peer?.lease)) return;
    timer = setTimeout(poll, delay);
  }
  function applyOwner(data) {
    if (!data || !["idle", "invite", "pending", "live"].includes(data.phase) || (data.phase !== "idle" && !validRound(data.round))) throw new Problem("format");
    const n = { phase: data.phase, round: data.phase === "idle" ? "" : data.round,
      name: typeof data.viewerName === "string" ? data.viewerName.slice(0, 100) : "", offer: "" };
    if (n.phase === "pending") n.offer = checkedSDP(data.offer, "recvonly");
    const changed = n.round !== state.round || n.phase !== state.phase;
    const oldRound = state.round; const p = peer;
    const lost = p && (p.round !== n.round || (p.answered ? n.phase !== "live" : n.phase !== "pending" || n.offer !== p.offer));
    if (lost) { ++epoch; release(); }
    if (n.phase !== "invite" || oldRound !== n.round) clearLink(); if (n.round !== ownedRound) ownedRound = "";
    state = n; known = true;
    if (changed || lost) note = n.phase === "idle" && oldRound ? info("本轮已结束或邀请已过期。可手动生成新邀请。") : null;
    draw();
  }
  async function applyView(p, data) {
    assertCurrent(p);
    if (!data || data.round !== p.round || !["pending", "live"].includes(data.phase)) {
      ++epoch; release(); key = ""; note = info("发送端已结束或更换本轮。请使用新邀请。"); draw(); return;
    }
    if (data.phase === "pending") { if (p.answered) throw new Problem("format"); return; }
    if (p.answered) return;
    const sdp = checkedSDP(data.answer, "sendonly");
    p.step = "receiving"; draw();
    await p.pc.setRemoteDescription({ type: "answer", sdp }); assertCurrent(p);
    p.answered = true; armDeadline(p); draw();
  }
  async function poll() {
    if (polling || command || peer?.answerPosting) { schedule(); return; }
    if (closed || paused) return;
    const v = epoch, p = peer, owner = role === "owner", token = owner ? key : p?.lease;
    if (!token) return;
    polling = true;
    try {
      const data = await api(owner ? "/api/owner/state" : "/api/view/state", token);
      if (closed || epoch !== v) return;
      if (owner) applyOwner(data); else await applyView(p, data);
    } catch (e) {
      if (!closed && epoch === v) {
        if (owner) {
          paused = true; known = false;
          if (authFailure(e)) key = "";
        }
        await endRound(reason(e), "error");
      }
    } finally { polling = false; schedule(); }
  }

  async function createInvite() {
    if ($("invite-create").disabled || command || role !== "owner") return;
    const token = key, v = ++epoch; command = "creating"; clearLink(); note = null; draw();
    try {
      const data = await api("/api/owner/invite", token, {});
      if (!data || !validRound(data.round)) throw new Problem("format");
      if (closed || epoch !== v) {
        void tellStop({ path: "/api/owner/stop", token, round: data.round }, true).catch(() => {}); return;
      }
      state = { ...blank(), phase: "invite", round: data.round }; ownedRound = state.round; known = true;
      const address = inviteAddress(data.viewerURL, data.invite); link = address.value; linkHelp = address.help;
    } catch (e) {
      if (closed || epoch !== v) return;
      if (authFailure(e)) key = "";
      // A viewer may have joined the displayed invite before regeneration reached the server.
      // Refresh the round; neither stop it nor approve it implicitly.
      if (e?.code === 409) { known = false; note = null; return; }
      paused = true; known = false; command = ""; await endRound(reason(e), "error"); return;
    } finally { if (!closed && epoch === v) { command = ""; ++epoch; draw(); schedule(0); } }
  }
  async function copyInvite() {
    const value = link; if (!value || closed) return;
    const field = $("invite-link"), result = $("copy-note");
    try {
      await navigator.clipboard.writeText(value);
      if (value === link && !closed) result.textContent = "已复制本轮完整邀请。";
    } catch {
      if (value !== link || closed) return;
      field.focus(); field.select(); result.textContent = "邀请已选中，请手动复制整条内容。";
    }
  }
  function approve() {
    if (role !== "owner" || !key || !known || state.phase !== "pending" || !state.offer || paused || command || peer || closed || !supported) return;
    // This MUST remain a synchronous, direct consequence of the approve click.
    // Do not await a poll, a mutex, a permission query, or any signaling here.
    let selected;
    ownedRound = state.round;
    try { selected = navigator.mediaDevices.getDisplayMedia({ video: true, audio: false }); }
    catch (e) { void endRound(reason(e), "error"); return; }
    const p = newAttempt(state.round, state.offer); p.step = "picker"; draw(); schedule(0);
    void finishApproval(p, selected);
  }
  async function finishApproval(p, selected) {
    try {
      const stream = await selected;
      if (!inSession(p)) { stopTracks(stream); return; }
      p.local = stream; const track = stream.getVideoTracks()[0];
      if (stream.getTracks().length !== 1 || !track || track.readyState !== "live") throw new Problem("source");
      track.addEventListener("ended", () => { if (inSession(p)) void endRound("本机已停止共享所选画面。"); }, { once: true, signal: p.abort.signal });
      p.step = "negotiating"; draw();
      const pc = openPeer(p); await pc.setRemoteDescription({ type: "offer", sdp: p.offer }); assertCurrent(p);
      const ts = pc.getTransceivers();
      if (ts.length !== 1 || ts[0].receiver.track.kind !== "video") throw new Problem("format");
      ts[0].direction = "sendonly"; await ts[0].sender.replaceTrack(track); assertCurrent(p);
      const sdp = await localSDP(p, "answer", "sendonly"); assertCurrent(p);
      p.answerPosting = true; ++epoch;
      await api("/api/owner/answer", key, { round: p.round, sdp }, { json: false }); assertCurrent(p);
      p.answered = true; p.answerPosting = false; ++epoch; p.offer = "";
      state = { ...state, phase: "live", offer: "" }; p.step = "signaled"; armDeadline(p); draw(); schedule(0);
    } catch (e) { if (inSession(p)) await endRound(reason(e), "error"); }
  }
  async function join(event) {
    event.preventDefault();
    if (role !== "view" || !supported || !key || command || peer || closed) return;
    const input = $("viewer-name"), name = input.value.trim();
    if (!name || [...name].length > 32) { note = info("请填写 1 至 32 个字符的称呼。", "error"); input.focus(); draw(); return; }
    const token = key, p = newAttempt(""); p.step = "joining"; draw();
    try {
      const pc = openPeer(p); pc.addTransceiver("video", { direction: "recvonly" });
      const sdp = await localSDP(p, "offer", "recvonly"); assertCurrent(p);
      const data = await api("/api/view/join", token, { name, sdp });
      if (!data || !validToken(data.lease) || !validRound(data.round)) throw new Problem("format");
      if (!inSession(p)) {
        // The server may have accepted join just as the user clicked stop.
        void tellStop({ path: "/api/view/stop", token: data.lease, round: data.round }, true).catch(() => {}); return;
      }
      key = ""; p.round = data.round; p.lease = data.lease; p.step = "awaiting"; ++epoch; draw(); schedule(0);
    } catch (e) { if (inSession(p)) await endRound(reason(e), "error"); }
  }
  function teardown(text) {
    if (closed) return;
    const target = currentStop(); closed = true; ++epoch; clearTimeout(timer);
    release(); clearLink(); state = blank(); ownedRound = ""; key = ""; command = ""; known = false; paused = true;
    note = info(text); draw();
    if (target) void tellStop(target, true).catch(() => {});
  }
  document.body.dataset.role = role;
  if (role) {
    const owner = role === "owner";
    $("role-label").textContent = owner ? "本机发送端" : "只读接收端";
    $("page-title").textContent = owner ? "分享你的屏幕" : "观看屏幕镜像";
    document.title = $("page-title").textContent + " · OpenGV";
    $("intro").textContent = owner ? "每次分享都由你确认；结束本轮即可停止传输。" : "仅接收一条视频流。你的键鼠和声音不会发送给对方。";
  }
  $("invite-create").addEventListener("click", createInvite); $("invite-copy").addEventListener("click", copyInvite);
  $("share-approve").addEventListener("click", approve); $("join-form").addEventListener("submit", join);
  $("share-stop").addEventListener("click", () => { if (!$("share-stop").disabled) void endRound("本机已结束本轮。可手动生成新邀请。", "idle", true); });
  $("viewer-stop").addEventListener("click", () => { if (peer) void endRound("已结束观看。请使用新邀请再次进入。", "idle", true); });
  $("play-video").addEventListener("click", () => { if (peer?.playBlocked) void play(peer); });
  $("retry").addEventListener("click", () => { if (role === "owner" && key && paused && !closed && !command) { paused = false; known = false; note = null; ++epoch; draw(); schedule(0); } });
  window.addEventListener("pagehide", () => teardown("页面已离开，投屏已结束。请重新从启动器或新邀请进入。"));
  window.addEventListener("offline", () => { if (!closed) { paused = true; known = false; void endRound("网络已断开，本机媒体已关闭。", "error"); } });
  document.addEventListener("visibilitychange", () => { if (!document.hidden) schedule(0); });
  draw(); schedule(0);
})();
