import test from "node:test";
import assert from "node:assert/strict";
import { receiveOffer, setReceiveOffer } from "../../web/hosted-invite/video-quality.mjs";

const line = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f";
const h264 = { mimeType: "video/H264", clockRate: 90000, sdpFmtpLine: line };
const crlf = String.fromCharCode(13,10);
const offer = {type:"offer", sdp:["v=0", "m=video 9 UDP/TLS/RTP/SAVPF 98 99", "a=recvonly", "a=rtpmap:98 H264/90000", "a=fmtp:98 "+line,
  "a=rtpmap:99 H264/90000", "a=fmtp:99 "+line.replace("mode=1", "mode=0"), "m=application 9 UDP/DTLS/SCTP webrtc-datachannel", ""].join(crlf) };
const yes = { supported:true, smooth:true }, no = { supported:false, smooth:false };
function win(answer, invalid = no) { return { navigator:{mediaCapabilities:{decodingInfo:async config => {
  assert.equal(config.type,"webrtc"); const {contentType, ...shape}=config.video;
  assert.deepEqual(shape,{width:1920, height:1080, framerate:60, bitrate:12000000});
  if (contentType.endsWith("ff002a")) return invalid;
  assert.equal(contentType,"video/H264;packetization-mode=1;profile-level-id=4d002a"); return answer;
}}}, setTimeout, clearTimeout }; }

test("evidence is exact; only validated receive payload gets max-recv-level, never a fake profile", async () => {
  assert.deepEqual(await receiveOffer(win(yes),offer,[h264]),{type:"offer",sdp:offer.sdp.replace("profile-level-id=4d001f"+crlf,"profile-level-id=4d001f;max-recv-level=002a"+crlf)});
  for (const w of [{},win(no),win({...yes,smooth:false}),win(yes,yes),win(yes,{}),win(yes,null),win(yes,{supported:0}),win(Promise.resolve(undefined))]) {
    assert.equal(await receiveOffer(w,offer,[h264]),offer);
  }
  const denied=win(yes); const positive=denied.navigator.mediaCapabilities.decodingInfo;
  denied.navigator.mediaCapabilities.decodingInfo = q => q.video.contentType.endsWith("ff002a") ? Promise.reject(Error("probe refused")) : positive(q);
  assert.equal(await receiveOffer(denied,offer,[h264]),offer);
  const fallback = [line.replace("4d001f","42e01f"),line.replace("allowed=1","allowed=0"),line.replace("mode=1","mode=0"),line+";max-recv-level=0020"];
  for (const l of fallback) { const c={...h264,sdpFmtpLine:l}, o={...offer,sdp:offer.sdp.replaceAll(line,l)}; assert.equal(await receiveOffer(win(yes),o,[c]),o); }
  for (const d of ["a=sendonly","a=inactive","a=recvonly"+crlf+"a=sendrecv"]) {const o={...offer,sdp:offer.sdp.replace("a=recvonly",d)}; assert.equal(await receiveOffer(win(yes),o,[h264]),o);}
});

test("failed or expired capability query keeps original; failed local assignment rolls back to original while stable", async () => {
  const w=win(yes); w.navigator.mediaCapabilities.decodingInfo=()=>{throw Error("unsupported query");};
  assert.equal(await receiveOffer(w,offer,[h264]),offer);
  w.navigator.mediaCapabilities.decodingInfo=()=>new Promise(()=>{}); w.setTimeout=cb=>setTimeout(cb,1);
  assert.equal(await receiveOffer(w,offer,[h264]),offer);
  const applied=[]; const pc={ signalingState:"stable", async setLocalDescription(v){applied.push(v); if(v!==offer) throw Error("rejected");} };
  await setReceiveOffer(win(yes),pc,offer,[h264]); assert.equal(applied.length,2); assert.equal(applied[1],offer);
  await setReceiveOffer(win(yes),pc,offer,[h264],()=>false); assert.equal(applied.length,2);
});
