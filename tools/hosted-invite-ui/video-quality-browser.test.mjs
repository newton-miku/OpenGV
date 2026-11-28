import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { launchPrivate, target } from "../hosted-invite-qa/chromium.mjs";

// Loopback, ephemeral profile, synthetic RFC offer only. No screen, camera,
// microphone, host credential, user browser, or input injection.
test("real recvonly Main offer advertises only browser-verified 1080p60 capability", { skip: process.env.OGV_TEST_INVITE_RTC !== "1" }, async t => {
  const js = await readFile(new URL("../../web/hosted-invite/video-quality.mjs", import.meta.url));
  const server = createServer((req, res) => {
    if (req.url === "/video-quality.mjs") { res.setHeader("Content-Type", "text/javascript"); res.end(js); }
    else if (req.url === "/") { res.setHeader("Content-Type", "text/html"); res.end("<!doctype html><title>RTC capability fixture</title>"); }
    else { res.statusCode = 404; res.end(); }
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => { server.closeAllConnections(); return new Promise(resolve => server.close(resolve)); });
  const browser = await launchPrivate(); t.after(() => browser.close());
  const page = await target(browser); t.after(() => page.close().catch(() => {}));
  const base = `http://127.0.0.1:${server.address().port}`; await page.call("Page.navigate", { url: base });
  const facts = await page.evaluate(async () => {
    const {setReceiveOffer} = await import("/video-quality.mjs");
    const caps = RTCRtpReceiver.getCapabilities("video").codecs.filter(c => c.mimeType.toLowerCase() === "video/h264");
    if (!caps.length) return { offered: false };
    const pc = new RTCPeerConnection({ iceServers: [] });
    try {
      pc.addTransceiver("video", {direction:"recvonly"}).setCodecPreferences(caps); pc.createDataChannel("ogv-input-v1");
      const original = await pc.createOffer(), before = original.sdp.includes("max-recv-level=002a");
      const q = async id => { try { const r = await navigator.mediaCapabilities.decodingInfo({type:"webrtc",video:{contentType:"video/H264;packetization-mode=1;profile-level-id="+id,width:1920,height:1080,framerate:60,bitrate:12000000}}); return [r.supported,r.smooth]; } catch { return [false,false]; } };
      const [supported, smooth] = await q("4d002a"), [invalid] = await q("ff002a");
      await setReceiveOffer(window, pc, original, caps);
      const main = pc.localDescription.sdp.split(String.fromCharCode(13, 10)).filter(s=>s.startsWith("a=fmtp:") && /profile-level-id=4d/i.test(s));
      return {offered:true, before, supported, smooth, invalid, main, explicit:main.some(s=>s.includes("max-recv-level=002a"))};
    } finally { pc.close(); }
  });
  t.diagnostic(JSON.stringify({ chromium:browser.major, ...facts }));
  if (facts.offered && !facts.before && facts.explicit) assert.ok(facts.supported && facts.smooth && !facts.invalid);
});
