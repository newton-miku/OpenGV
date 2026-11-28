// Launched by desktop-parity.py with original bytes from a digest-verified fixed manifest.
// Trusted UI gestures on disposable loopback targets; never attach to a user browser or arm native input.
import { check, CheckFailure, waitFor } from './local-cdp.mjs';
import { startFixture } from './native-fixture.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';
import { launchPrivate, target } from './chromium.mjs';
import { buildPeer, candidate, startSignal, startSite, startWorker } from './processes.mjs';
import { click, colors, receiverConsole, rtcStats, snapshot, storageClean, viewer } from './browser.mjs';
import { settle } from './visual-layout.mjs';

const sizes = Object.freeze({
  desktop: { width:920, height:680, deviceScaleFactor:1.25, mobile:false },
  desktop1x: { width:1150, height:850, deviceScaleFactor:1, mobile:false },
  mobile: { width:390, height:844, deviceScaleFactor:1, mobile:true }
});
const selectors = { brand:'.brand-bar', rail:'.side-rail', current:'.rail-current', page:'.page', heading:'.page-heading',
  guide:'#invite-guide', badge:'#guide-count', next:'#guide-next', invite:'#invite-card', divider:'#invite-card .card-head', display:'#display-card', join:'#join', leave:'#disconnect',
  menu:'#nav-menu', empty:'#stage-placeholder', inner:'.page-inner',
  tools:'#session-tools', panel:'#tools-panel', stats:'#network-panel', prompt:'#end-prompt', stage:'#stage',
  video:'#screen', arm:'#enable-input', keys:'#virtual-controls', enter:'#virt-enter', zoom:'#zoom-in' };
let stage = 'candidate verification';
async function sizePage(p, name) {
  const size = sizes[name]; await p.call('Emulation.setDeviceMetricsOverride', size);
  await p.call('Emulation.setTouchEmulationEnabled', {enabled:size.mobile, ...(size.mobile?{maxTouchPoints:1}:{})});
  await settle(p);
}
function measure(p) {
  return p.evaluate(sel => {
    const round = n => Math.round(n*100)/100;
    const box = q => {
      const e=document.querySelector(q); if(!e)return null;
      const r=e.getBoundingClientRect(), s=getComputedStyle(e);
      const visible = r.width>0 && r.height>0 && e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true});
      const w=Math.max(0,Math.min(innerWidth,r.right)-Math.max(0,r.left)), h=Math.max(0,Math.min(innerHeight,r.bottom)-Math.max(0,r.top));
      return {x:round(r.x), y:round(r.y), width:round(r.width), height:round(r.height), visible,
        inViewport:visible&&w>0&&h>0, insideViewport:visible&&r.x>=0&&r.y>=0&&r.right<=innerWidth+.5&&r.bottom<=innerHeight+.5,
        fill:s.backgroundColor, ink:s.color, line:s.borderTopColor, borderPx:round(parseFloat(s.borderTopWidth)),
        topLeftRadius:s.borderTopLeftRadius, padding:[s.paddingTop,s.paddingRight,s.paddingBottom,s.paddingLeft].map(parseFloat),
        ...(typeof e.disabled==='boolean'?{disabled:e.disabled}:{}) };
    };
    return {viewport:{width:innerWidth,height:innerHeight,dpr:devicePixelRatio,visualScale:visualViewport.scale,
        clientWidth:document.documentElement.clientWidth,scrollWidth:document.documentElement.scrollWidth,
        scrollX,scrollY,coarse:matchMedia('(pointer: coarse)').matches,touchPoints:navigator.maxTouchPoints},
      elements:Object.fromEntries(Object.entries(sel).map(([k,q])=>[k,box(q)]))};
  }, selectors);
}
async function layout(p, name) {
  const result=await measure(p), v=result.viewport, s=sizes[name];
  check(v.width===s.width && v.height===s.height && v.dpr===s.deviceScaleFactor && Math.abs(v.visualScale-1)<.01 &&
    v.scrollWidth<=v.clientWidth+1 && !v.scrollX && (!s.mobile||(v.coarse&&v.touchPoints>0)), 'unexpected CSS viewport, scale or horizontal overflow');
  return result;
}
function verifyReadyGeometry(l, name) {
  const e=l.elements, {guide:g,invite:i,display:d,page,rail,brand,heading}=e, desktop=!sizes[name].mobile;
  check([g,i,d,page,brand,heading].every(r=>r?.visible) && [g,i,d].every(r=>r.fill==='rgb(255, 255, 255)' && r.borderPx>0), 'three distinct white, outlined home cards required');
  check(i.y>=g.y+g.height && d.y>=i.y+i.height && Math.abs(g.x-i.x)<1 && Math.abs(i.x-d.x)<1, 'cards must stack in native order');
  check(e.join?.visible && !e.join.disabled && e.join.insideViewport, 'primary join not reachable in ready viewport');
  if(desktop) {
    check(Math.abs(rail.width-240)<=1 && Math.abs(brand.height-48)<=1 && Math.abs(page.x-rail.width)<=1 && Math.abs(page.y-48)<=1, 'desktop shell does not match fixed native 240/48 layout');
    const gutterLeft=g.x-page.x, gutterRight=page.x+page.width-g.x-g.width;
    check(Math.abs(gutterLeft-41)<=1.5 && Math.abs(gutterRight-41)<=1.5 && Math.abs(heading.y-page.y-25)<=2 &&
      Math.abs(i.y-g.y-g.height-16)<=2 && Math.abs(d.y-i.y-i.height-16)<=2, 'desktop page gutters, top inset or card spacing diverged');
  } else check(!rail?.inViewport || rail.width<200 || rail.height<120, 'mobile content squeezed by desktop rail');
}
function preMedia(l, s, label) {
  const e=l.elements; check(e.stage && e.stage.height<=40 && e.stage.height>0 && e.empty?.visible && !e.arm?.visible && !e.tools?.visible &&
    !e.panel?.visible && !e.keys?.visible && !e.enter?.visible && !e.stats?.visible, label+': large media or connected tools exposed before/after a live session');
  check(!s.attached && !s.ready && !s.enabled && s.disabled, label+': media/input not locked');
}
async function safeCapture(p, label) {
  await settle(p); check(await storageClean(p) && await p.safeSurface('body') && !p.audit.bad && !p.audit.consoleLeaks && !p.audit.exception, label+': not safe to capture');
  const {data}=await p.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
  check(typeof data==='string' && data.length>128 && data.length<2800000, label+': unexpected PNG'); return data;
}
function compact(l) {
  const e=l.elements; return {stageHeightCss:e.stage.height, joinedLeaveVisible:e.leave.visible,
    watchToolsVisible:e.tools.visible, armVisible:e.arm.visible, keysVisible:e.enter.visible, toolsPanelVisible:e.panel.visible, statsVisible:e.stats.visible};
}

// A direct visit to the public entry without an invite must not create a native session or open signaling.
async function bareEntry(env) {
  const {browser,site,fixture}=env, p=await target(browser), n=fixture.sessions.length;
  let bad=0, sockets=0, exceptions=0; const paths=new Set(['/assist/',...Object.keys(site.hashes).map(k=>'/assist/'+k)]);
  function allowed(s) { try {const u=new URL(s);return u.origin===site.origin && paths.has(u.pathname) && !u.search && !u.hash && !u.username && !u.password;}catch{return false;} }
  p.listen((method,e)=>{
    if(method==='Fetch.requestPaused') {const ok=allowed(e.request.url)&&e.request.method==='GET'; if(!ok)bad++;
      p.call(ok?'Fetch.continueRequest':'Fetch.failRequest',ok?{requestId:e.requestId}:{requestId:e.requestId,errorReason:'BlockedByClient'}).catch(()=>bad++); }
    if(method==='Network.requestWillBeSent'&&!allowed(e.request.url))bad++;
    if(method==='Network.webSocketCreated')sockets++; if(method==='Runtime.exceptionThrown')exceptions++;
  });
  try {
    await sizePage(p,'desktop'); await p.call('Fetch.enable',{patterns:[{urlPattern:'http*',requestStage:'Request'}]});
    const nav=await p.call('Page.navigate',{url:site.base});check(!nav.errorText,'empty invite page failed navigation');
    const s=await waitFor(async()=>{const s=await snapshot(p); return s.state==='error' && s.reason==='invalid' && s;},'no invite endpoint locked',7000);
    await settle(p);const l=await layout(p,'desktop');preMedia(l,s,'empty invite');
    check(l.elements.join.disabled && !sockets && !exceptions && !bad && n===fixture.sessions.length && await storageClean(p),'public entry inadvertently enabled joining');
    // No fragment or user data exists on this disposable public-entry target.
    const {data:png}=await p.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
    return {png,view:l,summary:{state:s.state,reason:s.reason,stageHeightCss:l.elements.stage.height,signalingSockets:sockets,nativeSessionsCreated:fixture.sessions.length-n,joinDisabled:l.elements.join.disabled}};
  } finally {await p.close();}
}

async function journey(env) {
  const {receiver,browser,site,signal,peer,fixture}=env;let w,p,replay;const png={},views={},states={};
  const wait=(f,label,ms=8500)=>waitFor(async()=>{signal.health();w?.health();check(!fixture.failure&&!site.audit.errors&&!p?.audit.bad&&!replay?.audit.bad,'private network audit failed');return await f();},label,ms);
  try {
    stage='create synthetic invite'; w=startWorker(peer.file,site,signal,fixture);await receiver.act('create',()=>w.create());
    const link=await wait(()=>w.state.link,'private worker created invite'); p=await viewer(browser,site,signal,link,fixture.credential.toString());
    for(const name of Object.keys(sizes)) {
      stage=name+' before join';await sizePage(p,name);const s=await snapshot(p), l=await layout(p,name);
      check(s.state==='idle' && !s.frames && !p.audit.webSockets && !p.audit.beforeJoin && !fixture.sessions.length,'session joined without a gesture');
      verifyReadyGeometry(l,name);preMedia(l,s,name+' ready');png[name]=await safeCapture(p,name+' ready');views[name]=l;
    }
    stage='mobile navigation and guide'; const ml=views.mobile.elements;
    check(ml.menu.insideViewport && ml.menu.height>=44 && ml.join.height>=44, 'mobile menu/join touch targets not reachable');
    await click(p,'#nav-menu');await wait(()=>p.evaluate(()=>document.querySelector('#nav-menu').ariaExpanded==='true' && document.querySelector('#main-page').inert && document.activeElement.id==='nav-invite'),'mobile drawer opened');
    await click(p,'#nav-invite');await wait(()=>p.evaluate(()=>document.querySelector('#nav-menu').ariaExpanded==='false' && !document.querySelector('#main-page').inert && document.activeElement.id==='invite-card'),'mobile drawer target focused');
    await click(p,'#header-help');await click(p,'#guide-next');await wait(()=>p.evaluate(()=>!document.querySelector('#guide-prev').hidden && document.querySelector('#guide-count').innerText.includes('2 / 3')),'mobile guide advanced');
    await click(p,'#guide-prev');await wait(()=>p.evaluate(()=>document.querySelector('#guide-prev').hidden && document.querySelector('#guide-count').innerText.includes('1 / 3')),'mobile guide restored');
    check(!fixture.sessions.length&&!p.audit.webSockets,'local navigation/guide joined a session');
    states.mobileNavigation={toggledDrawer:true,jumpedAndMovedFocus:true,guideNextAndPrevious:true,nativeSessionsBeforeJoin:fixture.sessions.length,signalingSocketsBeforeJoin:p.audit.webSockets};
    await sizePage(p,'desktop');stage='native consent waiting';await p.join();
    const n=await wait(()=>fixture.sessions[0]?.stage==='waiting'&&fixture.sessions[0],'native waiter');
    const pending=await wait(async()=>{const s=await snapshot(p);return s.state==='waiting'&&s;},'viewer waiting');
    const l=await layout(p,'desktop');preMedia(l,pending,'waiting');
    const noRTC=await rtcStats(p);check(!(noRTC.observedPeers||noRTC.peers) && !pending.frames && !n.bound && !n.frames && !n.events.length && !p.audit.approved && !p.audit.sdp.offer,'pre-consent transport, video or input observed');
    states.waiting={...compact(l),nativeFrames:n.frames,nativeInputs:n.events.length,rtcPeers:noRTC.observedPeers??noRTC.peers,approvedPackets:p.audit.approved};
    stage='real synthetic decoder';await receiver.act('allow',()=>n.answer(true));await p.focus();
    const fitted=await wait(async()=>{const s=await snapshot(p);if(s.state!=='connected'||!s.ready||s.frames<2||s.enabled||s.disabled)return false;const c=await colors(p);return c?.width===WIDTH&&c?.height===HEIGHT&&matchesPattern(c.rgb)&&c;},'four genuine H264 quadrants',18000);
    const rtc=await rtcStats(p);check(rtc.codec?.toLowerCase()==='video/h264' && rtc.decoded>0 && rtc.direction==='recvonly' && !rtc.localTrack && !rtc.sentMedia && rtc.iceServers===0 && rtc.pairs?.some(a=>a.nominated&&a.remoteLoopback&&a.udp),'not a receive-only H264/loopback session');
    stage='actual connected tools';await sizePage(p,'desktop1x');await click(p,'#session-tools');
    const opened=await wait(async()=>{const l=await layout(p,'desktop1x');return l.elements.panel?.visible&&l;},'tools panel visibly expanded');
    check(opened.elements.stage.height>40 && opened.elements.arm.visible && opened.elements.tools.visible && opened.elements.zoom?.visible &&
      !opened.elements.zoom.disabled && opened.elements.panel.inViewport && opened.elements.video.inViewport,'no live tool tray and video in actual viewport');
    const s=await snapshot(p);check(s.ready&&s.attached&&!s.enabled&&!n.events.length,'not read-only when capturing tools');
    png.connected=await safeCapture(p,'connected tools');views.connected=opened;
    states.connected={codec:rtc.codec,direction:rtc.direction,iceServers:rtc.iceServers,nominatedRemoteLoopbackUDP:true,decodedFrames:rtc.decoded,
      nativeFramesAtCapture:n.frames,decodedPattern:fitted,nativeInputs:n.events.length,armed:s.enabled,viewToolsOpened:true,stageHeightCss:opened.elements.stage.height};
    stage='mobile read-only live view'; await sizePage(p,'mobile');
    const mobileLive=await layout(p,'mobile'), live=await snapshot(p);
    check(live.ready && !live.enabled && !n.events.length && mobileLive.elements.video.inViewport && mobileLive.elements.panel.inViewport && !mobileLive.elements.empty.visible,'mobile stream/tray not visible and read-only');
    png.connectedMobile=await safeCapture(p,'mobile connected tools'); views.connectedMobile=mobileLive;
    await sizePage(p,'desktop1x');stage='explicit viewer close';await click(p,'#disconnect');await wait(()=>p.evaluate(()=>!document.querySelector('#end-prompt').hidden),'local confirmation');
    check(!n.closed&&!(await snapshot(p)).enabled,'disconnect asked ended or armed immediately');await click(p,'#end-confirm');
    const closed=await wait(async()=>{const s=await snapshot(p);return s.state==='closed' && s.reason==='closed' && n.closed && w.state.exited && p.audit.wsClosed===1 && s;},'explicit confirmation stopped all legs');
    const term=await layout(p,'desktop1x');preMedia(term,closed,'closed');check(w.state.events.includes('closed') && p.audit.kinds.includes('tx:end') && !n.events.length,'incomplete or uncontrolled end');
    states.closed={...compact(term),state:closed.state,reason:closed.reason,detached:!closed.attached,workerClosed:true,nativeClosed:n.closed,wsClosed:p.audit.wsClosed,nativeInputs:n.events.length};
    stage='consumed invite replay';replay=await viewer(browser,site,signal,link,fixture.credential.toString());await sizePage(replay,'desktop');await replay.join();
    const rejected=await wait(async()=>{const s=await snapshot(replay);return s.state==='error'&&s.reason==='invalid'&&replay.audit.wsClosed===1&&s;},'fresh context replay rejected');
    preMedia(await layout(replay,'desktop'),rejected,'replay');check(fixture.sessions.length===1 && await storageClean(replay) && await replay.safeSurface('body') && !replay.audit.consoleLeaks&&!replay.audit.exception,'replay escaped terminal gates');
    states.replay={state:rejected.state,reason:rejected.reason,nativeSessionsAdded:fixture.sessions.length-1,attached:rejected.attached};
    return {png,views,states,receiverGestures:receiver.seen,viewerJoined:p.audit.joinPackets,approvedPackets:p.audit.approved,nativeInputs:n.events.length};
  } finally {try{await replay?.close();}finally{try{await p?.close();}finally{await w?.close();}}}
}

async function main() {
  check(process.argv.includes('--assets'),'verified archive assets are required');const c=await candidate(process.argv.slice(2));
  const startedUTC=new Date().toISOString();let peer,site,signal,fixture,browser,receiver;
  try {stage='isolated harness';peer=await buildPeer();site=await startSite(c.assets);signal=await startSignal(c.binary,site.origin);site.configure(signal.viewer);
    fixture=await startFixture();browser=await launchPrivate('default_public_interface_only');receiver=await receiverConsole(browser);
    const env={receiver,browser,site,signal,peer,fixture};stage='bare public entry';const noInvite=await bareEntry(env), result=await journey(env);
    check(site.audit.servedNames.size===Object.keys(site.hashes).length && !site.audit.errors && !fixture.failure && result.viewerJoined===1 && result.approvedPackets===1, 'archive request/gesture audit incomplete');
    return {suite:'desktop-parity-readonly',passed:true,startedUTC,endedUTC:new Date().toISOString(),chromiumMajor:browser.major,
      assetsRequested:site.audit.servedNames.size,assetSHA256:site.hashes,signalSHA256:c.sha256,peerSHA256:peer.sha256,...result,
      noInvite:noInvite.summary,png:{...result.png,publicEntry:noInvite.png},views:{...result.views,publicEntry:noInvite.view}};
  } finally {try{await receiver?.close();}finally{try{await browser?.close();}finally{try{await fixture?.close();}finally{try{await signal?.close();}finally{try{await site?.close();}finally{await peer?.close();}}}}}}
}
main().then(r=>process.stdout.write(JSON.stringify(r)+'\n'),e=>{process.stderr.write('FAIL '+stage+': '+(e instanceof CheckFailure?e.message:'private parity operation failed')+'\n');process.exitCode=1;});
