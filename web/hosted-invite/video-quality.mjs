// The default Chromium Main receive configuration is commonly level 3.1.
// level-asymmetry-allowed alone says nothing about decoding 1080p60.
const target = Object.freeze({ width: 1920, height: 1080, framerate: 60, bitrate: 12_000_000 });
const mime = "video/H264;packetization-mode=1;profile-level-id=";
function params(text) {
  const pairs = new Map();
  for (const item of text.split(";")) {
    const at = item.indexOf("="), k = item.slice(0, at).trim().toLowerCase(), v = item.slice(at + 1).trim();
    if (at < 1 || !v || pairs.has(k)) return null;
    pairs.set(k, v);
  }
  return pairs;
}

function mainBelow42(p) {
  const id = p?.get("profile-level-id");
  return p?.get("packetization-mode") === "1" && p.get("level-asymmetry-allowed") === "1" &&
    !p.has("max-recv-level") && /^4d[0-9a-f]{4}$/i.test(id ?? "") &&
    (parseInt(id.slice(2, 4), 16) & 0xaf) === 0 && parseInt(id.slice(4), 16) < 42;
}

// Input is the browser-generated recvonly offer. Only advertise RFC 6184
// max-recv-level (profile-iop + level_idc) on a matching actual H264 PT
// if its WebRTC decoder reports this exact configuration supported AND smooth.
// An implementation that ignores codec parameters cannot pass the negative
// control. On an absent/slow/failing query, use the unchanged offer.
export async function receiveOffer(win, original, caps) {
  const probe = win.navigator?.mediaCapabilities;
  if (original?.type !== "offer" || typeof original.sdp !== "string" || typeof probe?.decodingInfo !== "function") return original;
  const eligible = new Set((caps ?? []).filter(c => c.mimeType?.toLowerCase() === "video/h264" && c.clockRate === 90000)
    .map(c => params(c.sdpFmtpLine ?? "")).filter(mainBelow42).map(p => p.get("profile-level-id").toLowerCase()));
  if (!eligible.size) return original;
  const lf = String.fromCharCode(10), both = String.fromCharCode(13, 10);
  const crlf = original.sdp.includes(both) ? both : lf;
  const lines = original.sdp.split(crlf), start = lines.findIndex(l => l.startsWith("m=video "));
  if (start < 0 || lines.filter(l => l.startsWith("m=video ")).length !== 1) return original;
  let end = lines.findIndex((l, i) => i > start && l.startsWith("m=")); if (end < 0) end = lines.length;
  const section = lines.slice(start, end), pts = new Set(section[0].split(" ").slice(3));
  if (!section.includes("a=recvonly") || section.some(l => /^a=(?:sendrecv|sendonly|inactive)$/.test(l))) return original;
  const mapped = new Set(section.flatMap(l => { const m = /^a=rtpmap:([0-9]+) (.+)$/i.exec(l); return m && m[2].toUpperCase() === "H264/90000" && pts.has(m[1]) ? [m[1]] : []; }));
  const change = [];
  for (let i = start + 1; i < end; i++) {
    const m = /^a=fmtp:([0-9]+) (.+)$/.exec(lines[i]); if (!m || !mapped.has(m[1])) continue;
    const p = params(m[2]); if (mainBelow42(p) && eligible.has(p.get("profile-level-id").toLowerCase())) change.push(i);
  }
  if (!change.length) return original;
  let timer;
  try {
    const check = id => probe.decodingInfo({ type: "webrtc", video: { ...target, contentType: mime + id } });
    const tested = await Promise.race([Promise.all([check("4d002a"), check("ff002a").catch(() => null)]),
      new Promise(resolve => { timer = win.setTimeout(() => resolve(null), 1000); })]);
    if (!tested || tested[0]?.supported !== true || tested[0]?.smooth !== true || tested[1]?.supported !== false) return original;
    for (const i of change) lines[i] += ";max-recv-level=002a";
    return { type: "offer", sdp: lines.join(crlf) };
  } catch { return original; } finally { if (timer !== undefined) win.clearTimeout(timer); }
}

// Submit to the real peer. Never sign an unaccepted speculative offer: the
// caller gathers and authenticates only peer.localDescription. Browsers that
// reject an explicit ceiling retry their original untouched configuration.
export async function setReceiveOffer(win, peer, original, caps, current = () => true) {
  const offer = await receiveOffer(win, original, caps); if (!current()) return;
  try { await peer.setLocalDescription(offer); } catch (e) {
    if (offer === original || !current() || peer.signalingState !== "stable") throw e;
    await peer.setLocalDescription(original);
  }
}
