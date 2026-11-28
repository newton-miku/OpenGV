import { setTimeout as delay } from 'node:timers/promises';
import { viewerAssetCount } from './processes.mjs';
import { check, CheckFailure, waitFor } from './local-cdp.mjs';
import { startFixture } from './native-fixture.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';
import { launchPrivate } from './chromium.mjs';
import { candidate, buildPeer, startSite, startSignal, startWorker } from './processes.mjs';
import { receiverConsole,viewer,click,key,snapshot,interact,interactEnded,colors,rtcStats,dataChannel,storageClean } from './browser.mjs';
import { inactiveUI, pendingUI, terminalUI, desktopTools, mobileTools } from './session-ui.mjs';
import { deviceJourneys } from './device-journey.mjs';
import { publicEntry, sampleViews, sizePage, verifyGuide } from './web-flow-ui.mjs';

let stage='candidate verification', diagnostics=null; const samples=[];
const eq=(a,b)=>JSON.stringify(a)===JSON.stringify(b);
const terminal=p=>['error','closed'].includes(p.state);
const pendingView=p=>p.state==='waiting' && p.width===0 && p.height===0 && !p.ready && !p.frames && p.disabled && !p.enabled && !p.attached;
const endedView=p=>terminal(p) && !p.ready && !p.attached && p.disabled && !p.enabled;
function inputEvidence(events,fx,fy){
  const edges=events.map((e,i)=>({e,i})).filter(v=>v.e[0]===3);const pos=i=>{const e=events[i-1];check(e?.[0]===1 && e[1]>=0 && e[1]<=65535 && e[2]>=0 && e[2]<=65535 && Math.abs(e[1]-fx*65535)<1500 && Math.abs(e[2]-fy*65535)<1500,'normalized native pointer mismatch');return e.slice(1,3);};
  check(edges.length===2 && eq(edges[0].e,[3,1,1,0,0]) && eq(edges[1].e,[3,1,0,0,0]),'native mouse press/release mismatch');
  const xy=pos(edges[0].i);pos(edges[1].i);const wi=events.findIndex(e=>e[0]===4);check(wi>=0 && [-120,-240,-360].includes(events[wi][1]),'native wheel down mismatch');pos(wi);
  const keys=events.filter(e=>e[0]===5);check(eq(keys,[[5,65,30,1,0],[5,65,30,0,0]]),'native KeyA down/up mismatch');
  return {normalizedClick:xy,leftButton:edges.map(({e})=>e[2]),wheelDelta:events[wi][1],keyA:keys.map(e=>e.slice(1))};
}
function audit(page,expected,reason){const a=page.audit;check(!a.bad && !a.exception && !a.consoleLeaks && !a.beforeJoin && a.webSockets===1 && a.wsClosed===1 && a.handshakes===1 && a.joinPackets===1 && a.scrubChecks>=3 && a.configs===1,'browser isolation, fragment or signal integrity failed');
  if(reason)check(a.terminal===reason,'unexpected broker terminal reason');check(eq(a.kinds,expected),'unexpected broker negotiation count or ordering');
  return {httpRequests:a.requests,externalRequests:0,checkedPostScrubRequests:a.scrubChecks,configFetches:a.configs,viewerOriginVerified:a.handshakes,webSockets:a.webSockets,orderedSignalKinds:[...a.kinds],brokerReason:a.terminal,macsVerified:a.joinPackets+Object.keys(a.sdp).length};}
async function runRound(env,mode){const {f,signal,site,browser,owner,peer}=env;stage=mode+': foreground receiver create';const n=f.sessions.length,actions=owner.seen.length;
  let page,replay,worker,observed,atTerminal; const result={scenario:mode};
  const wait=(fn,label,ms=7500)=>waitFor(async()=>{signal.health();worker?.health();check(!f.failure,'synthetic native fixture detected invalid control traffic');
    check(!page?.audit.bad && !replay?.audit.bad,'invalid cross-origin, signed signal or browser traffic');return await fn();},label,ms);
  try{
    // Even the test peer reads only a private pipe. Starting binary alone opens no native or signaling connection.
    worker=startWorker(peer.file,site,signal,f);await delay(175);worker.health();check(!worker.state.events.length && f.sessions.length===n,'round began without a receiver gesture');
    await owner.act('create',()=>worker.create());const link=await wait(()=>worker.state.link,'host-generated fragment invite',8000);
    check(eq(worker.state.events,['creating','invited']) && site.origin!==new URL(signal.viewer.replace('ws:','http:')).origin,'host create did not yield a separate-origin invitation');
    stage=mode+': launch independent viewer'; page=await viewer(browser,site,signal,link,f.credential.toString());const initial=await snapshot(page);
    check(!initial.ready && initial.disabled && !initial.frames && !initial.attached && !initial.enabled && !page.audit.webSockets && f.sessions.length===n,'join or media started before viewer click');
    await sizePage(page,'desktop'); const wsBefore=page.audit.webSockets;
    if(mode==='receiver-revokes'){result.arrival=await sampleViews(page,'invite',env.collect);result.guide=await verifyGuide(page);}
    check(page.audit.webSockets===wsBefore&&!wsBefore&&f.sessions.length===n&&!(await rtcStats(page)).observedPeers&&!(await dataChannel(page)).open,'arrival or Help negotiated a peer or session');
    stage=mode+': join and wait for native manual decision';await page.join();const native=await wait(()=>f.sessions[n]?.stage==='waiting' && f.sessions[n],'missing native AuthWait');
    const pending=await wait(async()=>{const v=await snapshot(page);return pendingView(v)&&worker.state.events.includes('waiting')&&v;},'visible wait, real AuthWait, no attached video');
    check(eq(native.trace,['required','wait']) && worker.state.events.filter(s=>s==='acquire').length===1,'native acquire was early or repeated');
    await interact(page,.4,.6);await delay(250);check(pendingView(await snapshot(page)) && !native.bound && !native.frames && !native.events.length && !native.rx.length && !page.audit.approved && !page.audit.sdp.offer,'fixture emitted frames/input/SDP before explicit approval');
    result.pending={state:pending.state,paintedFrames:pending.frames,nativeUDPRegistered:native.bound,nativeFrames:native.frames,nativeInputs:native.events.length,offers:0};
    stage=mode+': pending session controls, local cancel and closed input gate';result.pending.tools=await pendingUI(page,native,wait);
    if(mode==='receiver-denies'){stage=mode+': explicit receiver refusal';await owner.act('deny',()=>{atTerminal={frames:native.frames,packets:native.packets,inputs:native.events.length};native.answer(false);});
      const end=await wait(async()=>{const v=await snapshot(page);return endedView(v)&&v.reason==='denied'&&native.closed&&worker.state.exited&&page.audit.wsClosed===1&&v;},'visible denied and native+browser closure');
      check(!native.bound && !native.frames && !native.events.length && eq(native.trace,['required','wait','rejected']),'denied receiver opened media/input');
      result.denied={visible:end.reason,nativeFrames:native.frames,nativeInputs:native.events.length,udpRegistered:native.bound};result.network=audit(page,['tx:join','rx:waiting','rx:end'],'denied');
    } else{stage=mode+': explicit receiver acceptance';
      // Production derives its codec profile from one real approved IDR before constructing Pion. Let that IDR reach the host only.
      // Withhold subsequent *synthetic source* units until Chrome has real ICE/DC and has proved its still-unpainted UI.
      const sendFrame=native.sendFrame; let blockedTicks=0;
      native.sendFrame=function(){if(this.frames===0)sendFrame.call(this);else blockedTicks++;};
      try{await owner.act('allow',()=>native.answer(true));await page.focus();
      await wait(()=>page.audit.approved===1 && !!page.audit.sdp.offer,'approved real offer',12500);
      await wait(()=>!!page.audit.sdp.answer,'signed host answer',15000);
        stage=mode+': approved, connected transport, no browser frame';
        const unpainted=await wait(async()=>{const v=await snapshot(page),r=await rtcStats(page),d=await dataChannel(page);
          return native.frames===1&&blockedTicks>0&&v.state==='waiting'&&v.disabled&&!v.enabled&&!v.ready&&!v.frames&&!v.width&&!v.height&&r.peers===1&&!r.decoded&&d.open===1&&d.ordered&&d.reliable&&{v,r,d};},'approved signed transport is live but has no decoded or painted frame',12000);
        const surface=await inactiveUI(page,true);await interact(page,.42,.6);await delay(175);
        const after=await snapshot(page);check(after.state==='waiting'&&!after.ready&&!after.frames&&!after.width&&!after.height&&after.disabled&&!after.enabled&&native.frames===1&&!native.events.length,'withheld picture allowed native input, browser frames or early transition');
        result.approvedBeforePaint={fixtureProfileIDRs:native.frames,withheldSourceTicks:blockedTicks,approved:page.audit.approved,verifiedAnswer:!!page.audit.sdp.answer,connectedPeers:unpainted.r.peers,openDataChannels:unpainted.d.open,videoAttached:after.attached,decoded:unpainted.r.decoded,painted:after.frames,inputs:native.events.length,surface};
      }finally{delete native.sendFrame;}
      stage=mode+': real decoder, selected ICE pair and four RGB probes';
      const drawn=await wait(async()=>{const v=await snapshot(page);if(v.state!=='connected'||!v.ready||v.frames<2||v.disabled)return false;const pixels=await colors(page);return pixels?.width===WIDTH && pixels.height===HEIGHT && matchesPattern(pixels.rgb) && {...pixels,frames:v.frames};},'colored H.264 video presented after consent',18000);
      check(native.bound && native.declaredBinding && native.peers.V>0 && native.peers.A>0 && native.frames>=2 && eq(native.trace,['required','wait','ok']) && worker.state.events.includes('connected'),'native approved stream missing');
      const stats=await rtcStats(page),dc=await dataChannel(page);check(stats.peers===1 && stats.transceivers===1 && stats.videoTrack && stats.direction==='recvonly' && !stats.localTrack && !stats.sentMedia && stats.iceServers===0 && stats.completeICE && stats.pairs.length===1 && stats.pairs[0].nominated && stats.pairs[0].localAdvertisedLoopback && stats.pairs[0].remoteLoopback && stats.pairs[0].udp && stats.codec?.toLowerCase()==='video/h264' && stats.decoded>=1,'selected loopback ICE pair, recvonly H.264 or RTC media invariants failed');
      check(dc.open===1 && dc.labelOK && dc.ordered && dc.reliable,'expected one ordered reliable control channel');result.media={...drawn,nativeRequested1080p60:native.requested1080p60===true,selectedPair:stats.pairs[0],codec:stats.codec,decoded:stats.decoded,transceivers:stats.transceivers,direction:stats.direction,iceServers:stats.iceServers,completeICE:stats.completeICE,sentMediaPackets:stats.sentMedia,dataChannel:dc,nativeFrames:native.frames,nativeFragments:native.packets};
      result.liveReadonly=await sampleViews(page,'live',env.collect);
      stage=mode+': view-only until trusted arm';await interact(page,.45,.55);await delay(175);check(!native.events.length && !(await snapshot(page)).enabled,'view-only interactivity reached native host');result.inputsBeforeArm=native.events.length;
      await click(page,'#session-tools');await click(page,'#enable-input');await wait(async()=>{const v=await snapshot(page);return v.enabled&&v.focused&&!v.hidden;},'focus-gated manual arm');const fx=.27,fy=.71;await interact(page,fx,fy);
      await wait(()=>native.events.some(e=>eq(e,[5,65,30,0,0])),'focused native key up');result.input=inputEvidence(native.events,fx,fy);
      stage=mode+': release held key on blur';await key(page,'B',true);await wait(()=>native.events.some(e=>eq(e,[5,66,48,1,0])),'held native KeyB missing');
      // Trusted click outside video changes element focus (no simulated JS blur or keyboard interception).
      await click(page,'#status');await wait(async()=>!(await snapshot(page)).enabled && native.events.some(e=>eq(e,[5,66,48,0,0])),'held key not released on loss of focus');
      await key(page,'B',false);const endCount=native.events.length;await interact(page,.5,.5);await delay(175);check(native.events.length===endCount,'unarmed input reached receiver after blur');result.blur={heldKeyB:native.events.filter(e=>e[0]===5 && e[1]===66).map(e=>e.slice(1)),afterDisable:native.events.length-endCount};check(eq(result.blur.heldKeyB,[[66,48,1,0],[66,48,0,0]]),'duplicate or missing held release');
      stage=mode+': visible interval metrics, local zoom and cancel';result.sessionTools=await desktopTools(page,native,wait,env.capture,env.captureToolbar);
      stage=mode+': isolated mobile touch and paired on-screen Enter';Object.assign(result.sessionTools,await mobileTools(page,native,wait));
      stage=mode+': receiver revokes native session';await owner.act('revoke',()=>{atTerminal={frames:native.frames,packets:native.packets,inputs:native.events.length};native.revoke();});
      const end=await wait(async()=>{const v=await snapshot(page);return endedView(v)&&native.closed&&worker.state.exited&&page.audit.wsClosed===1&&v;},'native revoke and disabled terminal viewer');
      // Native revoke tears down RTC and WS independently. Either the broker ends first, or a closed RTC channel makes the viewer end first.
      const brokerFirst=end.state==='closed' && end.reason==='closed'; const rtcFirst=end.state==='error' && end.reason==='network';
      check(brokerFirst || rtcFirst,'receiver revoke must surface a locked terminal screen');const order=['tx:join','rx:waiting','rx:approved','tx:offer','rx:answer'];
      result.revoke={visible:end.state,reason:end.reason,attached:end.attached,armed:end.enabled,terminalPath:brokerFirst?'broker-first':'rtc-first'};
      result.network=audit(page,[...order,...(rtcFirst?['tx:end']:[]),'rx:end'],'closed');
      stage=mode+': fresh browser cannot reuse invite';replay=await viewer(browser,site,signal,link,f.credential.toString());await replay.join();
      const dead=await wait(async()=>{const v=await snapshot(replay);return endedView(v) && v.reason==='invalid' && replay.audit.wsClosed===1&&v;},'used invitation fails in fresh browser context');
      check(!dead.frames && !dead.width && !replay.audit.approved && f.sessions.length===n+1,'used link admitted a second viewer');
    const reusedTools=await terminalUI(replay,native,wait);result.reused={visible:dead.reason,nativeConnectionsAdded:f.sessions.length-n-1,newFrames:dead.frames,tools:reusedTools,network:audit(replay,['tx:join','rx:end'],'invalid')};
    }
    stage=mode+': no automatic reattach, storage or late input';await page.focus();const prior=native.events.length;await interactEnded(page);await delay(200);
    const terminalTools=await terminalUI(page,native,wait);
    observed=await snapshot(page);const afterRTC=await rtcStats(page),afterDC=await dataChannel(page);
    const late={nativeFrames:native.frames-atTerminal.frames,nativeFragments:native.packets-atTerminal.packets,nativeInputs:native.events.length-atTerminal.inputs};
    check(native.closed && Object.values(late).every(n=>n===0) && afterRTC.observedPeers===0 && afterDC.open===0,'native or RTC traffic survived explicit receiver termination');
    result.terminal={nativeClosed:native.closed,late,tools:terminalTools,lock:{disabled:observed.disabled,attached:observed.attached,armed:observed.enabled},livePeers:afterRTC.observedPeers,openDataChannels:afterDC.open,automaticWebSockets:page.audit.webSockets-1,lateInteractionWindowMs:200};check(endedView(observed) && native.closed && page.audit.webSockets===1 && prior===native.events.length && f.sessions.length===n+1 && !f.failure && !site.audit.errors && await storageClean(page) && (!replay||await storageClean(replay)),'terminal cleanup, input gate or credential retention failed');
    result.gestures=owner.seen.slice(actions);result.hostStates=[...worker.state.events];result.nativeAuth=[...native.trace];result.nativeInputsTotal=native.events.length;return result;
  } catch(e){
    // Safe counters only. Never copy dynamic text, native values, CDP event payloads, URLs, codes or SDP into diagnostics.
    const v=page?await snapshot(page).catch(()=>null):null;const native=f.sessions[n],a=page?.audit;
    const state=['idle','connecting','waiting','connected','closed','error'].includes(v?.state)?v.state:null;
    const reason=['closed','invalid','denied','expired','busy','network','timeout','deployment','protocol','unsupported'].includes(v?.reason)?v.reason:null;
    const rtc=page?await rtcStats(page).catch(()=>null):null;
    diagnostics={scenario:mode,states:[...(worker?.state.events||[])],viewer:{state,reason,ready:v?.ready===true,attached:v?.attached===true,frames:v?.frames??0},
      signal:a?{kinds:[...a.kinds],bad:a.bad,exceptions:a.exception,handshakes:a.handshakes,join:a.joinPackets,offer:a.sdp.offer||null,answer:a.sdp.answer||null,terminal:a.terminal,wsClosed:a.wsClosed}:null,
      native:native?{auth:[...native.trace],frames:native.frames,inputs:native.events.length,bound:native.bound,closed:native.closed}:null,rtc:rtc?{connectedPeers:rtc.peers,observedPeers:rtc.observedPeers,connection:rtc.connection,ice:rtc.ice,pairStates:rtc.pairStates,selected:(rtc.pairs||[]),decoded:rtc.decoded||0}:null};
    throw e;
  } finally{try{await replay?.close();}finally{try{await page?.close();}finally{await worker?.close();}}}
}

async function main(){const startedUTC=new Date().toISOString(),args=process.argv.slice(2);const flag=args[0]?.startsWith('--case=')?args.shift():null;
  check(flag===null || ['--case=deny','--case=revoke','--case=device-id'].includes(flag),'unknown diagnostic case');
  const modes=flag==='--case=device-id'?[]:flag==='--case=deny'?['receiver-denies']:flag==='--case=revoke'?['receiver-revokes']:['receiver-revokes','receiver-denies'];
  const compactArg=args.indexOf('--compact-invites'), compact=compactArg!==-1; if(compact)args.splice(compactArg,1);
  const c=await candidate(args);let peer,site,signal,f,browser,owner;
  try{stage='offline worker build';peer=await buildPeer();stage='independent static origin';site=await startSite(c.assets);stage='candidate signal';signal=await startSignal(c.binary,site.origin,compact);site.configure(signal.viewer);
    stage='private native fixture';f=await startFixture();stage='isolated Chromium';browser=await launchPrivate('default_public_interface_only');owner=await receiverConsole(browser);
    let panelPreview;const capture=process.env.OGV_QA_ARCHIVE_PANEL==='1' && !flag ? async png=>{check(!panelPreview,'duplicate panel preview');panelPreview=png;} : null;
    const privateFlowPNGs={};const collect=process.env.OGV_QA_WEB_FLOW==='1' && !flag ? (key,data)=>{check(!Object.hasOwn(privateFlowPNGs,key),'duplicate public-flow viewport');privateFlowPNGs[key]=data;} : null;
    const privateToolbarPNGs={};const captureToolbar=process.env.OGV_QA_TOOLBAR_PNG==='1'? (key,data)=>{check(!Object.hasOwn(privateToolbarPNGs,key),'duplicate toolbar preview');privateToolbarPNGs[key]=data;}:null;
    const env={site,signal,f,browser,owner,peer,capture,collect,captureToolbar};stage='direct no-invite and malformed public entry';
    const noInvite=await publicEntry(env,'noInvite',collect),malformed=await publicEntry(env,'malformed',null);
    for(const mode of modes)samples.push(await runRound(env,mode));
    stage='real guest device-ID directory: no active host decline then encrypted delivery and independent native approval';
    const deviceDirectory=!flag||flag==='--case=device-id'?await deviceJourneys(env):null;
    if(collect)check(Object.keys(privateFlowPNGs).length===6,'missing desktop or phone public-flow view');
    check(f.sessions.length===modes.length+(deviceDirectory?1:0) && f.sessions.every(s=>s.closed),'native sessions did not all close');signal.health();stage='cleanup';
    const assetCount=Object.keys(site.hashes).length,assetsRequested=site.audit.servedNames.size;
    check(assetCount===viewerAssetCount && assetsRequested===assetCount && (!capture||panelPreview),'not all expected viewer assets or requested preview observed');
    return {schema:3,linkFormat:compact?'compact':'legacy',suite:flag?'diagnostic-single-case':'complete',passed:true,startedUTC,endedUTC:new Date().toISOString(),signalSHA256:c.sha256,peerSHA256:peer.sha256,assetCount,assetsRequested,assetSHA256:site.hashes,configInMemoryOnly:true,chromiumMajor:browser.major,
      ...(panelPreview ? {privateArchivePanelPNG:panelPreview} : {}), ...(captureToolbar ? {privateToolbarPNGs}: {}),
      publicEntry:noInvite,malformedEntry:malformed,deviceDirectory,...(collect?{privateFlowPNGs}:{}),
      scope:'Separate loopback HTTP site and standalone ws signal, private headless Chromium, production hostedinvite worker and webnative.DialInvite, synthetic v2 gated TCP/UDP receiver. No desktop, existing browser, network peer or OS input.',
      notTested:['actual OpenGV desktop window/real capture/OS input','public HTTPS/WSS/CDN','physical second device, NAT/STUN/TURN and WAN performance'],cases:samples};
  }finally{try{await owner?.close();}finally{try{await browser?.close();}finally{try{await f?.close();}finally{try{await signal?.close();}finally{try{await site?.close();}finally{await peer?.close();}}}}}}
}
main().then(r=>process.stdout.write(JSON.stringify(r,null,2)+'\n'),e=>{ const reason=e instanceof CheckFailure?e.message:'operation failed';
  // Never print exception objects, paths, a URL/room/ticket, SDP, MAC, password, or page/peer logs.
  process.stderr.write('FAIL '+stage+': '+reason+'\n');if(diagnostics)process.stderr.write(JSON.stringify(diagnostics)+'\n');process.exitCode=1;});
