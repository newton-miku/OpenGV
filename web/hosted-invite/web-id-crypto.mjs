// ID handoff only: successful decryption does not grant screen or input access.
import { parseInvite, fields } from "./protocol.mjs";

const text = new TextEncoder();
const kdfInfo = text.encode("OpenGV/web-id/fragment-key/v1");
const b64 = b => btoa(String.fromCharCode(...b)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
function raw(value, size) {
  if (typeof value !== "string" || value.length !== Math.ceil(size * 8 / 6) || !/^[A-Za-z0-9_-]+$/.test(value)) throw Error();
  const bytes = Uint8Array.from(atob(value.replaceAll("-", "+").replaceAll("_", "/")), c => c.charCodeAt(0));
  if (bytes.length !== size || b64(bytes) !== value) throw Error();
  return bytes;
}

export async function createWebIDKey(subtle) {
  try {
    const { privateKey, publicKey } = await subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, false, ["deriveBits"]);
    return { privateKey, viewerKey: b64(new Uint8Array(await subtle.exportKey("raw", publicKey))) };
  } catch { throw Error("OpenGV: device-ID key unavailable"); }
}

export async function openWebIDFragment(subtle, privateKey, deviceId, requestId, envelope) {
  let shared, plain;
  try {
    if (typeof deviceId !== "string" || deviceId.length !== 9 || !/^[1-9][0-9]{8}$/.test(deviceId)) throw Error();
    if (!fields(envelope, ["hostKey", "iv", "box"]) && !(fields(envelope, ["state", "hostKey", "iv", "box"]) && envelope.state === "ready")) throw Error();
    const salt = raw(requestId, 16), host = raw(envelope.hostKey, 65), iv = raw(envelope.iv, 12), box = raw(envelope.box, 133);
    if (host[0] !== 4) throw Error();
    const pub = await subtle.importKey("raw", host, { name: "ECDH", namedCurve: "P-256" }, false, []);
    shared = new Uint8Array(await subtle.deriveBits({ name: "ECDH", public: pub }, privateKey, 256));
    const material = await subtle.importKey("raw", shared, "HKDF", false, ["deriveKey"]);
    const key = await subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt, info: kdfInfo }, material, { name: "AES-GCM", length: 256 }, false, ["decrypt"]);
    const additionalData = text.encode("OpenGV/web-id/fragment/v1\n" + deviceId + "\n" + requestId + "\n" + envelope.hostKey);
    plain = new Uint8Array(await subtle.decrypt({ name: "AES-GCM", iv, additionalData, tagLength: 128 }, key, box));
    const fragment = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(plain);
    if (plain.length !== 117 || !parseInvite(fragment)) throw Error();
    return fragment;
  } catch { throw Error("OpenGV: invalid device-ID handoff"); }
  finally { shared?.fill(0); plain?.fill(0); }
}
