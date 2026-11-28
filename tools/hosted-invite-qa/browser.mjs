import { createHmac } from 'node:crypto';
import { inviteParts } from './invite.mjs';
import { directoryAudit } from './directory-audit.mjs';
import { target } from './chromium.mjs';
import { check, waitFor } from './local-cdp.mjs';
import { click, clickAt, key, point } from './local-cdp.mjs';
export { click, clickAt, key };

// This separate, blank, headless target is a QA receiver console, NOT an OpenGV desktop UI test.
// Only its private CDP session has the binding. No socket, service worker or HTTP approval API.
export async function receiverConsole(browser) {
  const p=await target(browser); let expected=null,pending=null,invalid=false; const seen=[];
  try {
    p.listen((method,event)=>{if(method!=='Runtime.bindingCalled')return;
      if(event.name!=='qaOwnedGesture'||event.payload!==expected||!pending){ invalid=true; return; }
      expected=null; seen.push(event.payload); const resolve=pending; pending=null; resolve(); });
    await p.call('Runtime.addBinding',{name:'qaOwnedGesture'});
    const tree=await p.call('Page.getFrameTree'); await p.call('Page.setDocumentContent',{frameId:tree.frameTree.frame.id,
      html:'<!doctype html><title>Private synthetic receiver</title><h1>Receiver fixture</h1>'+['create','allow','deny','revoke'].map(k=>'<button disabled id="'+k+'">'+k+'</button>').join('')});
    await p.evaluate(()=>{document.addEventListener('click',e=>{ const b=e.target; if(e.isTrusted && document.hasFocus() && navigator.userActivation.isActive && b instanceof HTMLButtonElement && !b.disabled){ b.disabled=true; window.qaOwnedGesture(b.id); } });});
    return {page:p,seen,async act(action,callback){ check(!invalid&&!pending&&['create','allow','deny','revoke'].includes(action),'invalid receiver gesture');
      await p.focus(); await p.evaluate(a=>{document.getElementById(a).disabled=false;},action); expected=action;
      const clicked=new Promise(resolve=>{pending=resolve;}); await click(p,'#'+action); await waitFor(()=>!pending,'trusted private receiver gesture',2000);
      await clicked; check(!invalid,'unexpected receiver gesture'); return await callback(); },close:p.close};
  }catch(e){await p.close();throw e;}
}

function validMac(key,kind,room,text,mac) {
  return createHmac('sha256',key).update(['opengv-web-v1',kind,room,text].join('\n')).digest('base64url')===mac;
}
function sdpShape(text,offer) {
  const rows=text.split(/\r?\n/),media=rows.filter(l=>l.startsWith('m=')),candidates=rows.filter(l=>l.startsWith('a=candidate:')).map(l=>l.split(/\s+/));
  return {video:media.filter(l=>l.startsWith('m=video ')).length,application:media.filter(l=>l.startsWith('m=application ')).length,mediaCount:media.length,
    hasH264:rows.some(l=>/^a=rtpmap:[0-9]+ H264\/90000/i.test(l)),direction:rows.includes(offer?'a=recvonly':'a=sendonly'),
    udpHost:candidates.filter(c=>c[2]?.toLowerCase()==='udp' && c[7]==='host').length,loopbackUDP:candidates.filter(c=>c[2]?.toLowerCase()==='udp' && c[4]==='127.0.0.1').length};
}
const mediaOffer=(s)=>s?.video===1 && s.application===1 && s.mediaCount===2 && s.hasH264 && s.direction && s.udpHost>=1;
const terminalReasons=['closed','invalid','denied','expired','busy'];

// Inspect only visible UI/text labels in the already-isolated target. Return a boolean;
// never place actual room, credentials, raw stats, endpoint strings, or page text in a receipt.
function safeDisplayText(text, secrets) {
  return typeof text === 'string' && text.length < 32000 && secrets.every(s=>!s || !text.includes(s)) &&
    !/(?:\b(?:https?|wss?|stun|turns?):|\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b|(?:[a-f0-9]{1,4}:){2,}[a-f0-9]{0,4}|::[a-f0-9]+|\b(?:ssrc|ice-ufrag|ice-pwd|sdpMid|candidate-pair|selectedCandidatePairId|localCandidateId|remoteCandidateId|transportId|trackIdentifier|networkType)\b|(?:a=candidate:|m=video|v=0\s+o=)|[A-Za-z0-9+_\/-]{40,}={0,2})/i.test(text);
}

export async function safeSurface(p,selector,secrets) {
  const text=await p.evaluate(q=>{const root=document.querySelector(q); if(!root)return null;
    return [root.innerText, ...Array.from(root.querySelectorAll('[aria-label],[title],[alt]'), e=>[e.ariaLabel,e.title,e.getAttribute('alt')].filter(Boolean).join(' '))].join('\n');},selector);
  return safeDisplayText(text,secrets);
}

export async function viewer(browser,site,signal,link,separateSecret,device=null) {
  const parts=link?inviteParts(link.hash):null;check(parts||(!link&&device),'invalid QA invitation');
  const {room,ticket,proofKey,seed,payload}=parts??{}, p=await target(browser);
  const b=Buffer.from(proofKey??'','base64url'),audit={bad:0,exception:0,requests:0,configs:0,scrubChecks:0,webSockets:0,wsClosed:0,handshakes:0,
    beforeJoin:0,joinPackets:0,terminal:null,kinds:[],sdp:{},approved:0,consoleLeaks:0}; let joinClicked=false, wsId=null;
  const directory=directoryAudit(p,device,site,()=>joinClicked,()=>audit.bad++);
  const containsSecret = a => [room,ticket,proofKey,seed,payload,separateSecret].some(k=>k && (a||'').includes(k));
  const allowedPath=new Set(['/assist/',...Object.keys(site.hashes).map(n=>'/assist/'+n)]);
  function httpOK(raw){ try{const u=new URL(raw);return u.origin===site.origin&&allowedPath.has(u.pathname)&&!u.search&&!u.username&&!u.password&&!u.hash;}catch{return false;} }
  function headerLeaks(headers){return Object.values(headers||{}).some(v=>typeof v==='string'&&containsSecret(v));}
  function frame(out,data){
    check(parts,'signaling must not start without a live invitation');
    check(data.opcode===1 && data.payloadData.length<150000,'unexpected broker payload');const packet=JSON.parse(data.payloadData);
    check([proofKey,seed,payload,separateSecret].every(k=>!k || !data.payloadData.includes(k)),'session secret exposed to broker');
    const keys=Object.keys(packet).sort().join(','); if(['ping','pong'].includes(packet.type)){check(keys==='type','unexpected heartbeat');return;}
    check((out?['join','offer','end']:['waiting','approved','answer','end']).includes(packet.type),'unexpected broker opcode');
    audit.kinds.push((out?'tx:':'rx:')+packet.type);check(audit.kinds.length<=10,'too many signal exchanges');
    if(packet.type==='join'){check(joinClicked && audit.kinds.length===1 && keys==='proof,room,ticket,type' && packet.room===room && packet.ticket===ticket && validMac(b,'join',room,'',packet.proof),'invalid first join/membership proof');audit.joinPackets++;}
    else if(packet.type==='waiting')check(keys==='type','bad waiting packet');
    else if(packet.type==='approved'){check(keys==='iceServers,type' && Array.isArray(packet.iceServers) && packet.iceServers.length===0,'QA must use zero ICE servers');audit.approved++;}
    else if(packet.type==='offer'||packet.type==='answer'){check(keys==='mac,sdp,type' && typeof packet.sdp==='string' && validMac(b,packet.type,room,packet.sdp,packet.mac),'bad signed media description');
      const info=sdpShape(packet.sdp,packet.type==='offer');check(!audit.sdp[packet.type] && mediaOffer(info),'unexpected media shape');
      if(packet.type==='answer')check(info.loopbackUDP===info.udpHost && info.loopbackUDP>0,'QA host did not offer only literal loopback UDP');audit.sdp[packet.type]=info;}
    else {check(keys==='reason,type' && (out?packet.reason==='closed':terminalReasons.includes(packet.reason)),'unrecognized terminal reason');if(!out)audit.terminal=packet.reason;}
  }
  function event(method,e){
    directory?.event(method,e);
    if(method==='Fetch.requestPaused'){(async()=>{const viaID=directory?.route(e.request.url);const ok=viaID?directory.validate(e.request,containsSecret):httpOK(e.request.url) && e.request.method==='GET' && !headerLeaks(e.request.headers);
      if(!ok){audit.bad++; await p.call('Fetch.failRequest',{requestId:e.requestId,errorReason:'BlockedByClient'});return;}
      const path=new URL(e.request.url).pathname; if(!viaID&&path!=='/assist/' && path!=='/assist/boot.js'){
        if(!(await p.evaluate(()=>!location.hash&&!location.search)))audit.bad++; else audit.scrubChecks++;
      } await p.call('Fetch.continueRequest',{requestId:e.requestId});})().catch(()=>{audit.bad++;});return;}
    if(method==='Network.requestWillBeSent'){ if(directory?.request(e,containsSecret)){}else if(!httpOK(e.request.url)||headerLeaks(e.request.headers))audit.bad++;else audit.requests++; }
    if(method==='Network.requestWillBeSentExtraInfo'&&headerLeaks(e.headers))audit.bad++;
    if(method==='Network.responseReceived' && httpOK(e.response.url) && new URL(e.response.url).pathname==='/assist/config.json' && e.response.status===200){audit.configs++;if(!joinClicked)audit.beforeJoin++;}
    if(method==='Network.webSocketCreated'){audit.webSockets++;wsId=e.requestId;if(e.url!==signal.viewer)audit.bad++;if(!joinClicked)audit.beforeJoin++;}
    if(method==='Network.webSocketWillSendHandshakeRequest'){const h=e.request.headers,origin=Object.entries(h).find(([k])=>k.toLowerCase()==='origin');
      if(!origin || origin[1]!==site.origin || headerLeaks(h))audit.bad++;else audit.handshakes++;}
    if(method==='Network.webSocketClosed')audit.wsClosed++;
    if(method==='Network.webSocketFrameSent'||method==='Network.webSocketFrameReceived'){if(e.requestId!==wsId)audit.bad++;else try{frame(method==='Network.webSocketFrameSent',e.response);}catch{audit.bad++;}}
    if(method==='Runtime.exceptionThrown')audit.exception++;
    if(method==='Runtime.consoleAPICalled' && (containsSecret(JSON.stringify(e.args))||directory?.leaks(JSON.stringify(e.args))))audit.consoleLeaks++;
  }
  p.listen(event);
  async function close(){b.fill(0);directory?.clear();await p.close();}
  try {
    await p.call('Fetch.enable',{patterns:[{urlPattern:'http*',requestStage:'Request'}]}); await p.focus();
    const nav=await p.call('Page.navigate',{url:device?site.base:link.href});check(!nav.errorText,'private viewer navigation failed');
    if(device)await waitFor(()=>p.evaluate(()=>document.readyState==='complete'&&document.querySelector('#workspace')?.dataset.detail==='deviceEntry'&&document.querySelector('#join')?.disabled===true&&document.querySelector('#device-form')?.hidden===false),'empty device form ready',6500);
    else await waitFor(()=>p.evaluate(()=>document.readyState==='complete' && document.querySelector('#join')?.disabled===false),'hosted viewer join enabled',6500);
    check(await storageClean(p) && audit.configs===0 && audit.scrubChecks>=3 && !audit.bad && !audit.webSockets && !audit.exception,'scrub or pre-click isolation check failed');
    const inspectSurface=selector=>safeSurface(p,selector,[room,ticket,proofKey,seed,payload,separateSecret,site.origin,signal.viewer,...(directory?.privateValues()??[])]);
    return {...p,audit,safeSurface:inspectSurface,close,directory,join:async()=>{check(!joinClicked,'viewer join already consumed');await p.focus();
      if(device){await click(p,'#remote-device-id');await p.call('Input.insertText',{text:device.deviceID});check(await p.evaluate(()=>document.querySelector('#join').disabled===false),'accountd synthetic lease ID not accepted by browser');}
      check(!audit.configs&&!audit.webSockets&&!directory?.facts.requests,'typing caused a configuration fetch or connection');joinClicked=true;await click(p,'#join');}};
  }catch(e){await close();throw e;}
}
export function storageClean(p){return p.evaluate(()=>!location.hash&&!location.search&&!window.name&&!document.cookie&&!localStorage.length&&!sessionStorage.length);}
export function snapshot(p){return p.evaluate(()=>{const v=document.querySelector('#screen'),t=document.querySelector('#enable-input'),s=document.querySelector('#status');return {state:s?.dataset.state,reason:s?.dataset.reason||null,ready:v?.dataset.ready==='true',frames:v?.getVideoPlaybackQuality().totalVideoFrames||0,
  width:v?.videoWidth||0,height:v?.videoHeight||0,attached:!!v?.srcObject,enabled:t?.getAttribute('aria-pressed')==='true',disabled:!!t?.disabled,focused:document.activeElement===v,hidden:document.hidden};});}
export function colors(p){return p.evaluate(()=>{const v=document.querySelector('#screen');if(!v.videoWidth||v.readyState<2)return null;
  const c=new OffscreenCanvas(v.videoWidth,v.videoHeight),ctx=c.getContext('2d',{willReadFrequently:true});ctx.drawImage(v,0,0);
  const rgb=[[.25,.25],[.75,.25],[.25,.75],[.75,.75]].map(([x,y])=>Array.from(ctx.getImageData(Math.floor(x*c.width),Math.floor(y*c.height),1,1).data).slice(0,3));return {width:c.width,height:c.height,rgb};});}
// CSS-pixel coordinates of the centered, contained video (not the stage). No page globals,
// style rewrites or fake DOM events; hit testing rejects clipped or overlaid targets.
export function videoPoint(p,fx,fy){return p.evaluate((fx,fy)=>{const v=document.querySelector('#screen');(document.querySelector('#stage')||v).scrollIntoView({block:'center',inline:'nearest',behavior:'instant'});
  const r=v.getBoundingClientRect(),s=getComputedStyle(v),px=a=>parseFloat(a)||0;
  const bx=px(s.borderLeftWidth)+px(s.paddingLeft),by=px(s.borderTopWidth)+px(s.paddingTop),
    bw=r.width-bx-px(s.borderRightWidth)-px(s.paddingRight),bh=r.height-by-px(s.borderBottomWidth)-px(s.paddingBottom);
  const iw=v.videoWidth||bw,ih=v.videoHeight||bh,k=Math.min(bw/iw,bh/ih),w=iw*k,h=ih*k;
  const x=r.left+bx+(bw-w)/2+fx*w,y=r.top+by+(bh-h)/2+fy*h;
  return {x,y,w,h,iw:v.videoWidth,ih:v.videoHeight,hit:document.elementFromPoint(x,y)===v};},fx,fy);}
async function attemptInput(p,xy){await clickAt(p,xy);await p.call('Input.dispatchMouseEvent',{type:'mouseWheel',...xy,deltaX:0,deltaY:120,modifiers:0});await key(p,'A',true);await key(p,'A',false);}
export async function interact(p,fx=.27,fy=.71){const pos=await videoPoint(p,fx,fy);check(pos.hit,'private rendered region occluded');await attemptInput(p,{x:pos.x,y:pos.y});}
// A terminal UI must offer *no* video hit target. Still issue genuine click, wheel and key attempts on its visible status.
export async function interactEnded(p){await attemptInput(p,await point(p,'#status'));}

// Inspect existing native peer objects through CDP. No page globals, prototype patching or SDP rewriting.
export async function rtcStats(p){const group='qa-native-rtc';try{
  const r=await p.call('Runtime.evaluate',{expression:'RTCPeerConnection.prototype',objectGroup:group});check(r.result?.objectId,'native peer prototype missing');
  const refs=await p.call('Runtime.queryObjects',{prototypeObjectId:r.result.objectId,objectGroup:group});
  const fn=async function(){const found=Array.from(this).filter(pc=>pc.connectionState!=='closed'),peers=found.filter(pc=>pc.connectionState==='connected');if(found.length!==1)return {peers:peers.length,observedPeers:found.length};
    const pc=found[0],tx=pc.getTransceivers(),s=await pc.getStats(),pairs=[],pairStates={};let codec=null,decoded=0,receivedBytes=0,sampleMs=0,sentMedia=0;
    for(const r of s.values()){if(r.type==='candidate-pair' && ['waiting','in-progress','succeeded','failed','frozen'].includes(r.state))pairStates[r.state]=(pairStates[r.state]||0)+1; if(r.type==='transport'&&r.selectedCandidatePairId){const pair=s.get(r.selectedCandidatePairId);if(pair?.state==='succeeded'){const l=s.get(pair.localCandidateId),v=s.get(pair.remoteCandidateId);
      pairs.push({localKind:l?.candidateType,localAdvertisedLoopback:l?.address==='127.0.0.1',remoteKind:v?.candidateType,remoteLoopback:v?.address==='127.0.0.1',udp:v?.protocol==='udp',nominated:pair.nominated===true});}}
      if(r.type==='outbound-rtp')sentMedia+=r.packetsSent||0; if(r.type==='inbound-rtp' && r.kind==='video'){codec=s.get(r.codecId)?.mimeType;decoded+=r.framesDecoded||0;receivedBytes+=r.bytesReceived||0;sampleMs=r.timestamp||0;}}
    return {peers:peers.length,observedPeers:found.length,connection:pc.connectionState,ice:pc.iceConnectionState,pairStates,transceivers:tx.length,direction:tx[0]?.currentDirection,videoTrack:tx[0]?.receiver?.track?.kind==='video',localTrack:tx.some(t=>!!t.sender.track),completeICE:pc.iceGatheringState==='complete',iceServers:pc.getConfiguration().iceServers?.length,pairs,codec,decoded,receivedBytes,sampleMs,sentMedia};};
  const result=await p.call('Runtime.callFunctionOn',{functionDeclaration:fn.toString(),objectId:refs.objects.objectId,returnByValue:true,awaitPromise:true});check(!result.exceptionDetails,'could not inspect selected ICE pair');return result.result.value;
}finally{await p.call('Runtime.releaseObjectGroup',{objectGroup:group});}}
export async function dataChannel(p){const group='qa-native-dc';try{const r=await p.call('Runtime.evaluate',{expression:'RTCDataChannel.prototype',objectGroup:group});const refs=await p.call('Runtime.queryObjects',{prototypeObjectId:r.result.objectId,objectGroup:group});
  const fn=function(){const all=Array.from(this).filter(x=>x.readyState==='open');return {open:all.length,labelOK:all[0]?.label==='ogv-input-v1',ordered:all[0]?.ordered===true,reliable:all[0]?.maxRetransmits===null&&all[0]?.maxPacketLifeTime===null};};
  const result=await p.call('Runtime.callFunctionOn',{functionDeclaration:fn.toString(),objectId:refs.objects.objectId,returnByValue:true});check(!result.exceptionDetails,'cannot inspect opened input channel');return result.result.value;
}finally{await p.call('Runtime.releaseObjectGroup',{objectGroup:group});}}
