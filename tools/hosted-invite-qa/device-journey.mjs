// End-to-end real HTTP/WebCrypto/WS/RTC observation, on loopback. No directory response or page handler is faked.
import { setTimeout as delay } from 'node:timers/promises';
import { launchPrivate } from './chromium.mjs';
import { check, waitFor } from './local-cdp.mjs';
import { startWorker } from './processes.mjs';
import { colors, dataChannel, receiverConsole, rtcStats, snapshot, storageClean, viewer } from './browser.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';

async function journey(env, directory, owner, active){
  const {site,signal,f,browser,peer}=env,before=f.sessions.length;let worker,page;const path=active?'active invite':'no active invite';
  const wait=(fn,label,ms=9500)=>waitFor(async()=>{directory.health();signal.health();worker?.health();
    check(!f.failure&&!site.audit.errors&&!page?.audit.bad&&!page?.audit.exception&&!page?.audit.consoleLeaks,'Web-ID '+path+' audit failed at '+label+' ['+(page?.directory?.error()||'transport')+']');return fn();},'Web-ID '+path+': '+label,ms);
  const noRTC=async()=>!(await rtcStats(page)).observedPeers&&!(await dataChannel(page)).open;
  try {
    let link=null;const counters=directory.health();
    if(active){worker=startWorker(peer.file,site,signal,f);await owner.act('create',()=>worker.create());link=await wait(()=>worker.state.link,'trusted receiver published one active host-issued invite');}
    page=await viewer(browser,site,signal,link,f.credential.toString(),directory);const a=page.audit,d=page.directory.facts;
    check(!a.configs&&!a.webSockets&&!d.requests&&!d.beforeSubmit&&f.sessions.length===before&&await noRTC(),'Web-ID landing implicitly opened a session');
    await page.join();await wait(async()=>d.accepted202===1&&await page.evaluate(()=>document.querySelector('#workspace').dataset.detail==='deviceWaiting'),'actual 202 from accountd and visible device-wait');
    await wait(()=>d.waiting>=1,'sealed directory still waiting before host action');
    const pre=await snapshot(page);check(pre.disabled&&!pre.ready&&!pre.enabled&&!pre.attached&&!pre.frames&&a.configs===1&&!a.webSockets&&!a.approved&&f.sessions.length===before&&await noRTC(),'directory 202 bypassed the host/broker gate');
    const answer=await directory.answer(active?link.href:null);check(answer.claimed===counters.claimed+1&&(active?answer.delivered===counters.delivered+1&&answer.declined===counters.declined:answer.declined===counters.declined+1&&answer.delivered===counters.delivered),'real host did not answer exactly its leased device');
    if(!active){await wait(async()=>d.unavailable===1&&await page.evaluate(()=>document.querySelector('#workspace').dataset.detail==='deviceUnavailable'&&!document.querySelector('#device-form').hidden),'explicit host decline shows unavailable');
      await delay(180);const after=await snapshot(page);check(after.state==='idle'&&after.disabled&&!after.ready&&!after.attached&&!after.enabled&&!after.frames&&d.ready===0&&!a.webSockets&&f.sessions.length===before&&await noRTC()&&await page.safeSurface('body')&&await storageClean(page),'unavailable directory exposed a native session or a secret');
      return {state:'deviceUnavailable',credentiallessOnLoad:true,hostDeclined:1,configFetches:a.configs,directory:await page.directory.receipt(),webSockets:a.webSockets,nativeSessionsAdded:f.sessions.length-before,livePeers:0,openDataChannels:0};
    }
    const native=await wait(()=>f.sessions[before]?.stage==='waiting'&&f.sessions[before],'delivered envelope decrypted into authenticated join and native AuthWait');
    await wait(async()=>d.ready===1&&a.joinPackets===1&&a.handshakes===1&&(await snapshot(page)).state==='waiting','browser broker waiting after real authenticated Web-ID delivery');
    check(native.trace.join(',')==='required,wait'&&!native.bound&&!native.frames&&!native.events.length&&!a.approved&&!a.sdp.offer&&await noRTC(),'directory ready envelope granted a video or an input session');
    // A separate headless PROCESS models the receiver, so its genuine local click cannot blur the ID viewer into cancelling.
    await owner.act('allow',()=>native.answer(true));
    const media=await wait(async()=>{const s=await snapshot(page);if(s.state!=='connected'||!s.ready||s.frames<2||s.disabled||s.enabled)return false;const pix=await colors(page);return pix?.width===WIDTH&&pix.height===HEIGHT&&matchesPattern(pix.rgb)&&{...pix,painted:s.frames};},'trusted native approval produces a true decoded quadrant frame',18000);
    const stats=await rtcStats(page),dc=await dataChannel(page);check(native.trace.join(',')==='required,wait,ok'&&native.bound&&native.frames>=2&&!native.events.length&&a.approved===1&&a.sdp.offer&&a.sdp.answer&&a.configs===1&&a.webSockets===1&&stats.peers===1&&stats.direction==='recvonly'&&!stats.localTrack&&!stats.sentMedia&&stats.codec?.toLowerCase()==='video/h264'&&stats.pairs?.some(p=>p.nominated&&p.localAdvertisedLoopback&&p.remoteLoopback&&p.udp)&&dc.open===1&&dc.ordered&&dc.reliable&&await page.safeSurface('body')&&await storageClean(page),'approved Web-ID H264/loopback/read-only invariants failed');
    const receipt=await page.directory.receipt();check(receipt.ready===1&&!receipt.unavailable,'ready envelope not observed on actual accountd HTTP');
    await owner.act('revoke',()=>native.revoke());await wait(async()=>{const s=await snapshot(page);return native.closed&&worker.state.exited&&a.wsClosed===1&&['closed','error'].includes(s.state)&&!s.attached&&s.disabled&&!s.enabled;},'receiver revoked actual device-ID session');
    check(await noRTC()&&f.sessions.length===before+1&&!native.events.length,'Web-ID receiver left a live channel or unexpected input');
    return {state:'approvedThenRevoked',credentiallessOnLoad:true,configFetches:a.configs,hostDelivered:1,directory:receipt,verifiedJoinMACs:a.joinPackets,verifiedSDPMACs:Object.keys(a.sdp).length,nativeAuth:[...native.trace],nativeInputs:0,webSockets:a.webSockets,wsClosed:a.wsClosed,media:{...media,codec:stats.codec,direction:stats.direction,selectedLoopback:true},nativeSessionsAdded:1,livePeersAfterRevoke:0};
  } finally {try {await page?.close();}finally{await worker?.close();}}
}

export async function deviceJourneys(env){
  const {startDirectory}=await import('./device-directory.mjs');let dir,hostBrowser,owner;
  try {dir=await startDirectory(env.site.origin);env.site.enableDirectory(dir.requestURL);
    hostBrowser=await launchPrivate('default_public_interface_only');owner=await receiverConsole(hostBrowser);
    const declined=await journey(env,dir,owner,false),approved=await journey(env,dir,owner,true);const counts=dir.health();
    check(counts.claimed===2&&counts.delivered===1&&counts.declined===1,'wrong number of real directory host operations');
    return {scope:'Current local ogv-accountd, real guest receiving lease and HTTP/WebCrypto browser, synthetic host relay, independent native approval. No production service.',hostCounts:counts,declined,approved};
  }finally{try{await owner?.close();}finally{try{await hostBrowser?.close();}finally{await dir?.close();}}}
}
