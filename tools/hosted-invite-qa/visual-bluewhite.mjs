// Frozen ZIP bytes only: the Python entrypoint extracts verified fixed members into a private tempdir.
// Shares the non-invasive local HTTP, broker, H.264 peer + synthetic receiver fixtures with the complete suite.
import { check, CheckFailure, waitFor } from './local-cdp.mjs';
import { startFixture } from './native-fixture.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';
import { launchPrivate } from './chromium.mjs';
import { candidate, buildPeer, startSite, startSignal, startWorker } from './processes.mjs';
import { receiverConsole, viewer, click, snapshot, colors, storageClean } from './browser.mjs';
import { parsePanelValues, uiState } from './session-ui.mjs';
import { setViewport, settle, keyboardFocus, inspectLayout, navigationKey } from './visual-layout.mjs';

let stage='frozen candidate';
async function readyScreenshot(page) {
  const safe=await page.safeSurface('body'); const clean=await page.evaluate(()=>{
    const inView=id=>{const r=document.getElementById(id).getBoundingClientRect();return r.top>=0&&r.left>=0&&r.right<=innerWidth&&r.bottom<=innerHeight;};
    const s=document.querySelector('#screen'), j=document.querySelector('#join');
    return !scrollX&&!scrollY&&!location.search&&!location.hash&&!s.srcObject&&!s.videoWidth&&!j.disabled&&j!==document.activeElement&&['join','status','phase-label','workspace-title','session-tools'].every(inView);
  });
  check(safe&&clean&&!page.audit.bad&&!page.audit.webSockets,'no pristine redacted pre-join viewport');
  const {data}=await page.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
  check(typeof data==='string'&&data.length>128&&data.length<2800000,'invalid viewport screenshot');return data;
}
async function confirmFullscreen(page,wait) {
  // Isolated desktop-only session, not an existing browser or the complete-suite target. True browser click + state.
  await click(page,'#fullscreen'); await wait(()=>page.evaluate(()=>document.fullscreenElement===document.getElementById('workspace')),'native workspace fullscreen entry');
  const inner=await page.evaluate(()=>{const w=document.fullscreenElement, b=w.getBoundingClientRect();return {width:b.width,height:b.height,viewportWidth:innerWidth,viewportHeight:innerHeight,overflowX:w.scrollWidth>w.clientWidth,pressed:document.querySelector('#fullscreen').getAttribute('aria-pressed')==='true',armed:document.querySelector('#enable-input').getAttribute('aria-pressed')==='true'};});
  check(inner.pressed&&!inner.armed&&!inner.overflowX&&Math.abs(inner.width-inner.viewportWidth)<=1&&Math.abs(inner.height-inner.viewportHeight)<=1,'incorrect real fullscreen layout');
  await click(page,'#fullscreen');await wait(()=>page.evaluate(()=>!document.fullscreenElement&&document.querySelector('#fullscreen').getAttribute('aria-pressed')==='false'),'native fullscreen exit');
  await settle(page);return {entered:true,exited:true,viewport:[inner.width,inner.height],overflowX:false,armed:false};
}
async function round(env,mode) {
  const {receiver,site,signal,peer,fixture,browser}=env, n=fixture.sessions.length; let page,replay,worker; const states={};
  const wait=(probe,label,ms=8500)=>waitFor(async()=>{signal.health();worker?.health();check(!fixture.failure&&!site.audit.errors&&!page?.audit.bad&&!replay?.audit.bad,'invalid fixture or browser isolation');return await probe();},label,ms);
  const inspect=async(p,name)=>{stage=mode+' '+name;check(await p.safeSurface('body')&&await storageClean(p),'viewer exposed private session detail');states[name]=await inspectLayout(p,mode,name);};
  try {
    stage=mode+' create isolated invitation';worker=startWorker(peer.file,site,signal,fixture);
    await receiver.act('create',()=>worker.create());const link=await wait(()=>worker.state.link,'synthetic worker issued invite');
    page=await viewer(browser,site,signal,link,fixture.credential.toString());await setViewport(page,mode);
    check(fixture.sessions.length===n&&!page.audit.webSockets,'invitation joined without gesture');
    await inspect(page,'ready');await settle(page);const png=await readyScreenshot(page);const joinFocus=await keyboardFocus(page);
    stage=mode+' real receiver waiting';await page.join();const native=await wait(()=>fixture.sessions[n]?.stage==='waiting'&&fixture.sessions[n],'manual approval pending');
    await wait(async()=>{const v=await snapshot(page);return v.state==='waiting'&&!v.ready&&v.disabled&&!v.attached;},'unapproved non-media state');await inspect(page,'waiting');
    check(!native.events.length&&!native.bound&&!native.frames&&!page.audit.approved,'early video/input before consent');
    stage=mode+' real approved decoder';await receiver.act('allow',()=>native.answer(true));await page.focus();
    const frames=await wait(async()=>{const v=await snapshot(page);if(v.state!=='connected'||!v.ready||v.frames<2||v.disabled||v.enabled)return false;const pix=await colors(page);return pix?.width===WIDTH&&pix?.height===HEIGHT&&matchesPattern(pix.rgb)&&v.frames;},'real H264 four-quadrant synthetic stream decoded',18000);
    await inspect(page,'approved');await click(page,'#session-tools');await click(page,'#stats-toggle');
    stage=mode+' network panel';const metrics=await wait(async()=>{const raw=await page.evaluate(()=>{const t=n=>document.getElementById('metric-'+n).innerText;return {route:t('route'),resolution:t('resolution'),fps:t('fps'),bitrate:t('bitrate')};});const v=parsePanelValues(raw);return v.route==='direct'&&v.resolution[0]===WIDTH&&v.resolution[1]===HEIGHT&&v.fps>0&&v.receivedKbps>0&&v;},'intervals, dimensions and route ready');
    await inspect(page,'network');let fullscreen=null;if(mode==='desktop'){stage='desktop separate fullscreen';fullscreen=await confirmFullscreen(page,wait);} 
    await click(page,'#disconnect');await wait(async()=>(await uiState(page)).endVisible,'local confirmation visible');await inspect(page,'confirmation');
    const initiallyCancel=await page.evaluate(()=>document.activeElement===document.getElementById('end-cancel'));await navigationKey(page,'Tab');const tabToConfirm=await page.evaluate(()=>document.activeElement===document.getElementById('end-confirm'));
    await navigationKey(page,'Tab');const wrapsToCancel=await page.evaluate(()=>document.activeElement===document.getElementById('end-cancel'));await navigationKey(page,'Escape');
    const after=await wait(async()=>{const u=await uiState(page),v=await snapshot(page);return !u.endVisible&&v.ready&&v.attached&&!v.enabled;},'Escape keeps streaming readonly');
    check(initiallyCancel&&tabToConfirm&&wrapsToCancel&&after&&!native.events.length&&!page.audit.wsClosed,'broken dialog focus, leaked input or canceled session');
    stage=mode+' revoke and replay';await receiver.act('revoke',()=>native.revoke());await wait(()=>native.closed&&worker.state.exited&&page.audit.wsClosed===1,'all fixture links closed');
    replay=await viewer(browser,site,signal,link,fixture.credential.toString());await setViewport(replay,mode);await replay.join();
    await wait(async()=>{const v=await snapshot(replay);return v.state==='error'&&v.reason==='invalid'&&!v.attached&&!v.ready&&!v.enabled&&v.disabled&&replay.audit.wsClosed===1;},'consumed invite rejected');
    await inspect(replay,'invalid');check(fixture.sessions.length===n+1&&native.events.length===0&&!native.failure&&!page.audit.exception&&!replay.audit.exception&&!page.audit.consoleLeaks&&!replay.audit.consoleLeaks,'session/input audit');
    return {states,keyboardFocus:joinFocus,dialogFocus:{initiallyCancel,tabToConfirm,wrapsToCancel,escapeKeepsWatching:!!after},fullscreen,observedMedia:{decodedFramesAtGate:frames,quadrantsMatched:true,receivedDimensions:metrics.resolution,route:metrics.route,framesPerSecond:metrics.fps,receivedKbps:metrics.receivedKbps},nativeInputsInVisualSession:native.events.length,expiredReplayOpenedNativeSessions:fixture.sessions.length-n-1,privacyChecked:true,privatePNG:png};
  } finally {try{await replay?.close();}finally{try{await page?.close();}finally{await worker?.close();}}}
}
async function main(){
  const c=await candidate(process.argv.slice(2)), startedUTC=new Date().toISOString(), views={};let site,signal,peer,fixture,browser,receiver;
  try {stage='private offline Go worker';peer=await buildPeer();site=await startSite(c.assets);signal=await startSignal(c.binary,site.origin);site.configure(signal.viewer);fixture=await startFixture();browser=await launchPrivate('default_public_interface_only');receiver=await receiverConsole(browser);
    for(const mode of ['desktop','mobile'])views[mode]=await round({receiver,site,signal,peer,fixture,browser},mode);
    const requested=site.audit.servedNames.size;check(fixture.sessions.length===2&&fixture.sessions.every(s=>s.closed)&&requested===Object.keys(site.hashes).length&&!site.audit.errors,'visual run must close two independent local sessions and request all pinned assets');
    return {passed:true,startedUTC,endedUTC:new Date().toISOString(),chromiumMajor:browser.major,signalSHA256:c.sha256,peerSHA256:peer.sha256,assetsRequested:requested,assetSHA256:site.hashes,views};
  } finally {try{await receiver?.close();}finally{try{await browser?.close();}finally{try{await fixture?.close();}finally{try{await signal?.close();}finally{try{await site?.close();}finally{await peer?.close();}}}}}}
}
main().then(r=>process.stdout.write(JSON.stringify(r)+'\n'),e=>{process.stderr.write('FAIL '+stage+': '+(e instanceof CheckFailure?e.message:'private operation failed')+'\n');process.exitCode=1;});
