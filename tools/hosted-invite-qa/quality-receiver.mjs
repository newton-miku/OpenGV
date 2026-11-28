// Companion of TestBrowserDecodesMeasuredWebInviteVideo. A private synthetic
// fixture: never connects to a user session, a signaling broker, STUN or TURN.
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { launchPrivate, target } from "./chromium.mjs";
import { waitFor } from "./local-cdp.mjs";

async function main(){
  const compat=process.argv[2] === "compat", origin=new URL(process.argv[3]);
  if (!["compat","probe"].includes(process.argv[2]) || origin.protocol!=="http:" || origin.hostname!=="127.0.0.1" || origin.pathname!=="/" || origin.search || origin.hash || origin.username || origin.password) throw Error();
  const pipe=createInterface({input:process.stdin,terminal:false}), read=pipe[Symbol.asyncIterator]();
  const browser=await launchPrivate("default_public_interface_only"); let p;
  try {
    p=await target(browser); await p.call("Page.navigate",{url:origin.href});
    const offer=await p.evaluate(async compat=>{
      const {setReceiveOffer}=await import("/video-quality.mjs");
      const pc=new RTCPeerConnection({iceServers:[],bundlePolicy:"max-bundle"}); window.fixture=pc;
      const v=document.createElement("video"); v.autoplay=true; v.muted=true; document.body.append(v);
      const caps=RTCRtpReceiver.getCapabilities("video").codecs.filter(c=>c.mimeType.toLowerCase()==="video/h264");
      pc.addTransceiver("video",{direction:"recvonly"}).setCodecPreferences(caps); pc.createDataChannel("ogv-input-v1");
      pc.ontrack=e=>{v.srcObject=new MediaStream([e.track]);void v.play();};
      const offer=await pc.createOffer();
      if(compat) await pc.setLocalDescription(offer); // genuine, unmodified default receive ceiling
      else await setReceiveOffer(window,pc,offer,caps);
      if(pc.iceGatheringState!=="complete") await new Promise(resolve=>pc.addEventListener("icegatheringstatechange",()=>{if(pc.iceGatheringState==="complete")resolve();}));
      return pc.localDescription.sdp;
    },compat);
    process.stdout.write(JSON.stringify({offer})+String.fromCharCode(10));
    const {value}=await read.next(); const {answer}=JSON.parse(value); if(typeof answer!=="string" || answer.length>131072) throw Error();
    await p.evaluate(answer=>window.fixture.setRemoteDescription({type:"answer",sdp:answer}),answer);
    const sample=()=>p.evaluate(async()=>{const video=document.querySelector("video"), stats=await window.fixture.getStats();
      const r=[...stats.values()].find(r=>r.type==="inbound-rtp" && r.kind==="video");
      if(!r || !video.videoWidth || video.readyState<2)return null;
      const c=new OffscreenCanvas(4,4),ctx=c.getContext("2d",{willReadFrequently:true});ctx.drawImage(video,0,0,4,4);
      const rgb=[0,2].flatMap(y=>[0,2].map(x=>ctx.getImageData(x,y,1,1).data[0]));
      const transport=stats.get(r.transportId),pair=stats.get(transport?.selectedCandidatePairId),remote=stats.get(pair?.remoteCandidateId);
      return {w:video.videoWidth,h:video.videoHeight,n:r.framesDecoded,ms:r.timestamp,rgb,codec:stats.get(r.codecId)?.mimeType?.toLowerCase(),loop:pair?.state==="succeeded" && remote?.address==="127.0.0.1" && remote?.protocol==="udp"};});
    const a=await waitFor(sample,"synthetic decoded frame",10000); await delay(3000); const b=await sample();
    if(!b?.loop || b.codec!=="video/h264" || !(b.ms>a.ms && b.n>a.n) || ![32,92,164,232].every((v,i)=>Math.abs(b.rgb[i]-v)<=18)) throw Error();
    process.stdout.write(JSON.stringify({chromium:browser.major,w:b.w,h:b.h,decoded:b.n-a.n,ms:b.ms-a.ms,rgb:b.rgb})+String.fromCharCode(10));
    // Wait for the owner to close stdin before tearing down ICE and the temporary browser profile.
    await read.next();
  } finally {pipe.close();try{await p?.close();}finally{await browser.close();}}
}
main().catch(()=>{process.stderr.write("private HD receiver failed"+String.fromCharCode(10));process.exitCode=1;});
