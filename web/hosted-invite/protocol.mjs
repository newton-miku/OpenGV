// Hosted Invite v1 signaling, legacy and compact share links. All diagnostics at the UI boundary are fixed local strings.
export const MAX_SDP = 128 * 1024, MAX_SIGNAL = 256 * 1024;
const utf8 = new TextEncoder();
function fits(s, n) { return typeof s === "string" && s.length > 0 && s.length <= n && utf8.encode(s).length <= n; }
const b64 = bytes => btoa(String.fromCharCode(...bytes)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
function bytesOf(raw, size) {
  if (typeof raw !== "string" || raw.length !== Math.ceil(size * 8 / 6) || !/^[A-Za-z0-9_-]+$/.test(raw)) return null;
  try {
    const bits = Uint8Array.from(atob(raw.replaceAll("-", "+").replaceAll("_", "/")), c => c.charCodeAt(0));
    return bits.length === size && b64(bits) === raw ? bits : null; // reject noncanonical pad bits
  } catch { return null; }
}
export function parseInvite(hash) {
  if (typeof hash !== "string" || hash.length !== 117) return null;
  const m = /^#r=([A-Za-z0-9_-]{22})&t=([A-Za-z0-9_-]{43})&k=([A-Za-z0-9_-]{43})$/.exec(hash);
  if (!m || !bytesOf(m[1], 16) || !bytesOf(m[2], 32)) return null;
  const rawKey = bytesOf(m[3], 32);
  return rawKey && { room: m[1], ticket: m[2], rawKey };
}
// The Web-ID envelope always contains the v1 form; direct links may instead
// carry a private 128-bit seed. Derive locally, never include seed/key in a request.
export async function resolveInvite(hash, subtle) {
  if (typeof hash !== "string" || !hash.startsWith("#2.")) return parseInvite(hash);
  if (hash.length !== 46) return null;
  const payload = bytesOf(hash.slice(3), 32);
  if (!payload) return null;
  const room = b64(payload.subarray(16));
  let t;
  try {
    const key = await subtle.importKey("raw", payload.subarray(0, 16), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    const field = async label => new Uint8Array(await subtle.sign("HMAC", key, utf8.encode("OpenGV/hosted-invite/v2/" + label + "\n" + room)));
    t = await field("ticket");
    return { room, ticket: b64(t), rawKey: await field("key") };
  } finally { payload.fill(0); t?.fill(0); }
}
export function pageMode(loc, secure) {
  if (!secure) return null;
  if (loc.protocol === "https:") return "tls";
  return loc.protocol === "http:" && loc.hostname === "127.0.0.1" ? "loopback" : null;
}
export function fields(obj, names) {
  return obj !== null && typeof obj === "object" && !Array.isArray(obj) &&
    Object.keys(obj).length === names.length && names.every(k => Object.hasOwn(obj, k));
}
// Accept the native three-group display or nine ungrouped ASCII digits, never links or credentials.
export function deviceID(value) {
  if (typeof value !== "string" || (value.length !== 9 && value.length !== 11)) return null;
  if (!/^(?:[1-9][0-9]{8}|[1-9][0-9]{2} [0-9]{3} [0-9]{3})$/.test(value)) return null;
  return value.replaceAll(" ", "");
}
export function deviceAPI(config, mode) {
  if (!fields(config, ["signalingUrl", "deviceApiUrl"]) || typeof config.signalingUrl !== "string") return null;
  const raw = config.deviceApiUrl;
  if (typeof raw !== "string" || !raw || raw.length > 2048 || /[\s\\?#@]/.test(raw)) return null;
  if (mode === "loopback") { if (!/^http:\/\/127\.0\.0\.1(:[1-9]\d{0,4})?\/v1\/web-id\/request$/.test(raw)) return null; }
  else if (mode !== "tls" || !/^https:\/\/[^/]+\/v1\/web-id\/request$/.test(raw)) return null;
  try {
    const u = new URL(raw);
    return u.host && u.port !== "0" && !u.username && !u.password && u.pathname === "/v1/web-id/request" ? u.href : null;
  } catch { return null; }
}
export function deviceReceipt(obj) {
  return fields(obj, ["requestId", "accessToken"]) && !!bytesOf(obj.requestId, 16) && !!bytesOf(obj.accessToken, 32);
}
export function brokerURL(config, mode) {
  if ((!fields(config, ["signalingUrl"]) && !deviceAPI(config, mode)) || typeof config.signalingUrl !== "string") return null;
  const raw = config.signalingUrl;
  if (!raw || raw.length > 2048 || /[\s\\?#@]/.test(raw)) return null;
  if (mode === "loopback") { if (!/^ws:\/\/127\.0\.0\.1(:[1-9]\d{0,4})?\/v1\/viewer$/.test(raw)) return null; }
  else if (mode !== "tls" || !/^wss:\/\/[^/]+\/v1\/viewer$/.test(raw)) return null;
  try {
    const u = new URL(raw);
    return u.host && u.port !== "0" && !u.username && !u.password && u.pathname === "/v1/viewer" ? u.href : null;
  } catch { return null; }
}
export function iceList(list, loopback) {
  if (!Array.isArray(list) || list.length > 8 || (loopback && list.length)) throw Error();
  let count = 0;
  return list.map(s => {
    const auth = fields(s, ["urls", "username", "credential"]);
    if (!auth && !fields(s, ["urls"])) throw Error();
    if (!Array.isArray(s.urls) || !s.urls.length || (count += s.urls.length) > 8) throw Error();
    const urls = s.urls.map(u => {
      if (typeof u !== "string" || !u || u.length > 512) throw Error();
      const m = /^(stun|turns?):([a-zA-Z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::([0-9]{1,5}))?(?:\?transport=(tcp|udp))?$/.exec(u);
      if (!m || auth !== m[1].startsWith("turn") || (m[3] && (+m[3] < 1 || +m[3] > 65535)) ||
          (m[4] && (!auth || (m[1] === "turns" && m[4] !== "tcp")))) throw Error();
      if (m[2].startsWith("[")) { new URL("https://" + m[2]); } // literal IPv6 validation only; never fetched
      else if (m[2].length > 253 || !m[2].split(".").every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label))) throw Error();
      return u;
    });
    if (!auth) return { urls };
    if (![s.username, s.credential].every(v => typeof v === "string" && /^[!-~]{1,512}$/.test(v))) throw Error();
    return { urls, username: s.username, credential: s.credential };
  });
}
export function wirePacket(raw) {
  if (!fits(raw, MAX_SIGNAL)) throw Error();
  const p = JSON.parse(raw);
  if (p === null || typeof p !== "object" || Array.isArray(p) || typeof p.type !== "string") throw Error();
  return p;
}
export function boundedSDP(s) { return fits(s, MAX_SDP); }
function bodyBytes(kind, room, body) {
  if (!(kind === "join" ? body === "" : (kind === "offer" || kind === "answer") && boundedSDP(body)) || !bytesOf(room, 16)) throw Error();
  return utf8.encode(["opengv-web-v1", kind, room, body].join(String.fromCharCode(10)));
}
export async function importSecret(subtle, bytes) {
  try { return await subtle.importKey("raw", bytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]); }
  finally { bytes.fill(0); }
}
export async function sign(subtle, key, kind, room, body) {
  return b64(new Uint8Array(await subtle.sign("HMAC", key, bodyBytes(kind, room, body))));
}
export async function verifyAnswer(subtle, key, room, sdp, tag) {
  const mac = bytesOf(tag, 32);
  return !!mac && boundedSDP(sdp) && subtle.verify("HMAC", key, mac, bodyBytes("answer", room, sdp));
}
