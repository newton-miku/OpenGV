// Tests the *served* UI with trusted CDP input. Observations never replace handlers,
// create fake tracks/channels, write the DOM, or route events to an operating system.
import { setTimeout as delay } from 'node:timers/promises';
import { check, point } from './local-cdp.mjs';
import { keyboardAndFullscreen, releaseChord } from './toolbar-evidence.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';
import { click, clickAt, colors, interact, rtcStats, snapshot, videoPoint } from './browser.mjs';
import { sizePage, verifyGuide } from './web-flow-ui.mjs';

const eq=(a,b)=>JSON.stringify(a)===JSON.stringify(b);
const leftDown=[3,1,1,0,0], leftUp=[3,1,0,0,0];
const closeXY=(a,b,tolerance)=>a.every((n,i)=>Math.abs(n-b[i])<=tolerance);
const quiet=async(native,start,message)=>{await delay(160);check(native.events.length===start,message);};

// Never export raw metric strings. Match complete visible values, not leading numbers.
export function parsePanelValues({route,resolution,fps,bitrate}) {
  const rate=(value,unit)=>{const m=String(value||'').trim().match(/^(\d+(?:\.\d+)?)\s*(fps|kbps)$/i);
    const n=m && m[2].toLowerCase()===unit ? Number(m[1]) : NaN;return Number.isFinite(n) && n>=0 ? n : null;};
  const size=String(resolution||'').trim().match(/^(\d{1,5})\s*×\s*(\d{1,5})$/);
  return {route:/^直连(?:\s*·\s*UDP)?$/.test(String(route||'').trim())?'direct':null,resolution:size?[Number(size[1]),Number(size[2])]:null,
    fps:rate(fps,'fps'),receivedKbps:rate(bitrate,'kbps')};
}

export function uiState(p){return p.evaluate(()=>{
  const el=id=>document.getElementById(id);
  const visible=id=>{const e=el(id);return !!e && !e.hidden && e.getClientRects().length>0 && getComputedStyle(e).visibility!=='hidden';};
  const disabled=id=>el(id)?.disabled ?? null;
  return {toolsDisabled:disabled('session-tools'),toolsVisible:visible('tools-panel'),toolsExpanded:el('session-tools')?.getAttribute('aria-expanded')==='true',
    statsVisible:visible('network-panel'),zoomDisabled:disabled('zoom-in'),leaveDisabled:disabled('disconnect'),endVisible:visible('end-prompt'),
    virtualDisabled:disabled('virt-enter'),virtualVisible:visible('virt-enter'),touchModeDisabled:disabled('touch-mode'),relative:el('touch-mode')?.getAttribute('aria-pressed')==='true'};});}

async function ensureTools(p,wait){
  const first=await uiState(p);check(!first.toolsDisabled,'cannot open session tools before first usable frame');
  if(!first.toolsVisible)await click(p,'#session-tools');
  await wait(async()=>{const u=await uiState(p);return u.toolsVisible&&u.toolsExpanded&&!(await snapshot(p)).enabled;},'reachable unarmed floating toolbar');
}
async function arm(p,wait){const before=await snapshot(p);check(before.ready && !before.enabled && !before.disabled,'expected a rendered, unarmed session');
  await ensureTools(p,wait);await click(p,'#enable-input');await wait(async()=>{const s=await snapshot(p);return s.enabled&&s.focused&&!s.hidden;},'fresh trusted arm and focused screen');}
async function locked(p,message){check(!(await snapshot(p)).enabled,message);}

async function cancelEnd(p,native,wait,phase){
  const wire=p.audit.kinds.length, count=native.events.length, before=await snapshot(p);
  if(phase==='connected')await ensureTools(p,wait);
  await click(p,'#disconnect');await wait(async()=>{const u=await uiState(p);return u.endVisible && !(await snapshot(p)).enabled;},'end confirmation opens with controls released');
  await click(p,'#end-cancel');await wait(async()=>{const u=await uiState(p),s=await snapshot(p);return !u.endVisible && s.state===phase && !s.enabled;},'cancel closes confirmation without changing session state');
  if(phase==='connected')await wait(async()=>{const s=await snapshot(p);return s.ready && s.attached && s.frames>before.frames;},'render continues after local cancel');
  await quiet(native,count,'end prompt sent unexpected native input');check(p.audit.kinds.length===wire && !p.audit.wsClosed,'local cancel changed the signaling connection');
  return {state:phase,keptSession:true,armedAfterCancel:false,nativeInputs:0,wireChanges:0};
}

// Waiting leaves only Disconnect actionable. After termination there are no session
// actions; ordinary page navigation/help must still work. Never click a hidden target.
function forbiddenSessionUI(waiting) {
  const actions = '#session-actions :is(button, a[href], input, select, textarea, [tabindex], [role=button])';
  return [waiting ? actions + ':not(#disconnect)' : actions, '#enable-input', '#session-tools', '#join',
    '#virtual-controls', '#tools-panel', '#network-panel', '#end-prompt', ...(!waiting ? ['#disconnect','#view-shell'] : [])].join(',');
}

async function inactiveLayout(p, selector, waiting, width) {
  const layout = await p.evaluate((selector, waiting) => {
    const byId = id => document.getElementById(id), stage = byId('stage'), label = byId('stage-placeholder');
    if (!['session-actions','join','disconnect','session-tools','enable-input','tools-panel','network-panel',
      'end-prompt','virtual-controls','touch-mode','virt-enter','screen','stage','stage-placeholder'].every(id => byId(id))) return null;
    const roots = [...document.querySelectorAll(selector)];
    // A hidden container cannot offer a hit box through an overflowing/positioned child either.
    const nodes = new Set(roots.flatMap(el => [el, ...el.querySelectorAll('*')]));
    const hitBoxes = [...nodes].filter(el => [...el.getClientRects()].some(r => r.width > 0 && r.height > 0)).length;
    const targets = waiting ? [stage, byId('disconnect'), byId('header-help')] : [byId('status'), byId('header-help')];
    const unobscured = targets.every(el => {
      el.scrollIntoView({block:'center',inline:'nearest',behavior:'instant'});
      const r = el.getBoundingClientRect(), stack = document.elementsFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return el.contains(stack[0]) && !stack.some(hit => hit.closest(selector));
    });
    const range = document.createRange(); range.selectNodeContents(label);
    const rect = stage.getBoundingClientRect();
    const lines = [...range.getClientRects()].filter(r => r.width > 0 && r.height > 0);
    return {width:innerWidth, view:byId('workspace').dataset.view, stageCssPx:rect.height, singleLine:!!label.innerText.trim() && lines.length > 0 &&
      getComputedStyle(label).visibility === 'visible' && new Set(lines.map(r => r.top)).size === 1 &&
      lines.every(r => r.top >= rect.top && r.bottom <= rect.bottom && r.left >= rect.left && r.right <= rect.right),
      hitBoxes, unobscured};
  }, selector, waiting);
  check(layout?.width === width && layout.view === 'invite', 'unrendered or ended session expanded the watch workspace');
  check(waiting ? layout.singleLine && layout.stageCssPx >= 28 && layout.stageCssPx <= 34 : layout.stageCssPx === 0,
    'unrendered session must retain only a compact status row; terminal must hide the player');
  check(layout.hitBoxes === 0 && layout.unobscured, 'hidden session UI has a hit box or covers a live target');
  return {viewportCssPx:width, view:layout.view, stageCssPx:layout.stageCssPx, placeholderLines:waiting?1:0, forbiddenHitBoxes:layout.hitBoxes};
}

async function tabCycle(p, selector, waiting) {
  // Observe one full trusted forward traversal between two visits to the same visible
  // header Help opener. Do not infer Tab order from tabindex or call focus() on elements.
  const tab = {key:'Tab',code:'Tab',windowsVirtualKeyCode:9,nativeVirtualKeyCode:9,modifiers:0};
  let entered = false, sawHelp = false, sawLeave = false, stops = 0;
  for (let i = 0; i < 64; i++) {
    await p.call('Input.dispatchKeyEvent',{type:'rawKeyDown',...tab});
    await p.call('Input.dispatchKeyEvent',{type:'keyUp',...tab});
    const focus = await p.evaluate(selector => {
      const e = document.activeElement;
      return {forbidden:!!e?.closest(selector + ',#stage'), start:e?.id === 'header-help',
        help:e?.id === 'header-help', leave:e?.id === 'disconnect'};
    }, selector);
    check(!focus.forbidden, 'trusted Tab reached an unavailable session control or empty stage');
    if (entered) {
      stops++; sawHelp ||= focus.help; sawLeave ||= focus.leave;
      if (focus.start) {
        check(sawHelp && sawLeave === waiting, 'Tab skipped an available action or reached a terminal session action');
        return {trustedTabCycle:true, tabSteps:stops, forbiddenTabStops:0, leaveTabStop:sawLeave};
      }
    } else if (focus.start) entered = true;
  }
  check(false, 'could not observe a complete trusted Tab cycle');
}

export async function inactiveUI(p, waiting) {
  const selector = forbiddenSessionUI(waiting);
  const sample = async width => ({...await inactiveLayout(p, selector, waiting, width), ...await tabCycle(p, selector, waiting)});
  await sizePage(p,'desktop'); const desktop = await sample(1280);
  try { await sizePage(p,'phone'); return {desktop, narrow:await sample(390)}; }
  finally { await sizePage(p,'desktop'); }
}

export async function pendingUI(p,native,wait){
  const count = native.events.length, first = await uiState(p);
  check(first.toolsDisabled && !first.toolsExpanded && !first.toolsVisible && !first.statsVisible && first.zoomDisabled &&
    !first.virtualVisible && first.virtualDisabled && !first.leaveDisabled && !first.endVisible, 'pending controls not initially locked');
  const surface = await inactiveUI(p,true), cancel = await cancelEnd(p,native,wait,'waiting');
  const s = await snapshot(p);
  check(s.disabled && !s.enabled && !s.attached && !s.ready && !s.width && !s.height && !s.frames &&
    !native.bound && !native.frames && !native.closed && p.audit.approved === 0 && p.audit.sdp.offer === undefined, 'pending gestures enabled media or control');
  await quiet(native,count,'pending session tool reached native fixture');
  return {toolsHiddenAndDisabled:true, zoomLocked:true, virtualEnterLocked:true, surface, endCancellation:cancel};
}

export async function terminalUI(p,native,wait){
  const before = await snapshot(p), wire = p.audit.kinds.length, count = native.events.length;
  const u = await uiState(p);
  check(u.toolsDisabled && u.leaveDisabled && u.virtualDisabled && u.touchModeDisabled && !u.virtualVisible &&
    !u.endVisible && !u.statsVisible && !u.toolsVisible && !u.toolsExpanded, 'terminal tools remained active');
  const surface = await inactiveUI(p,false); const guide = await verifyGuide(p);
  await wait(async()=>{const s=await snapshot(p),after=await uiState(p);return s.state===before.state && s.reason===before.reason && s.disabled && !s.enabled && !s.attached && !s.ready && !s.width && !s.height && after.touchModeDisabled && after.relative===u.relative && !after.endVisible && !after.toolsVisible;},'ended controls stay locked after trusted focus traversal');
  await quiet(native,count,'terminal controls sent late native input');
  check(p.audit.kinds.length === wire && p.audit.wsClosed === 1 && p.audit.webSockets === 1, 'terminal tool reconnected');
  return {toolsLocked:true, virtualEnterLocked:true, touchModeLocked:true, endPromptClosed:true, surface, guide};
}

async function intervalPanel(p,wait){
  const before=await rtcStats(p);check(before.peers===1&&before.sampleMs>0,'independent RTP baseline unavailable');
  await click(p,'#stats-toggle');await wait(async()=>(await uiState(p)).statsVisible,'real network panel visible');
  const metrics=await wait(async()=>{const raw=await p.evaluate(()=>{const t=n=>document.getElementById('metric-'+n)?.innerText;
    return {route:t('route'),resolution:t('resolution'),fps:t('fps'),bitrate:t('bitrate')};});const m=parsePanelValues(raw);
    return m.route==='direct'&&eq(m.resolution,[WIDTH,HEIGHT])&&m.fps>0&&m.receivedKbps>0&&m;},'direct route, decoded size and two active interval samples',8000);
  const after=await rtcStats(p),ms=after.sampleMs-before.sampleMs;
  const fps=(after.decoded-before.decoded)*1000/ms,kbps=(after.receivedBytes-before.receivedBytes)*8/ms;
  // Same steady synthetic stream, but intentionally not the very same RTC polling instant.
  check(after.peers===1 && ms>0 && fps>0 && kbps>0 && metrics.fps/fps>0.4 && metrics.fps/fps<2.5 && metrics.receivedKbps/kbps>0.4 && metrics.receivedKbps/kbps<2.5,'visible metrics inconsistent with independent inbound RTP interval');
  check(await p.safeSurface('#network-panel') && await p.safeSurface('body'),'visible UI contains sensitive transport/session data');
  return {...metrics,intervalMs:Math.round(ms),observedFps:Math.round(fps*10)/10,observedKbps:Math.round(kbps*10)/10,privacyChecked:true};
}

async function clickEvidence(p,native,wait,fx,fy){
  const count=native.events.length,pos=await videoPoint(p,fx,fy);check(pos.hit&&pos.iw===WIDTH&&pos.ih===HEIGHT,'actual contained video target unavailable');
  await clickAt(p,{x:pos.x,y:pos.y});await wait(()=>native.events.slice(count).some(e=>eq(e,leftUp)),'native click after fresh zoom-specific arm');
  const xy=nativeClick(native.events.slice(count));check(closeXY(xy,[fx*65535,fy*65535],900),'zoom changed normalized remote hit');return {xy,w:pos.w,h:pos.h};
}
function nativeClick(events){const edges=events.map((e,i)=>({e,i})).filter(({e})=>e[0]===3);
  check(edges.length===2&&eq(edges[0].e,leftDown)&&eq(edges[1].e,leftUp)&&events.every(e=>e[0]===1||e[0]===3),'expected exactly one basic left press/release');
  const positions=edges.map(({i})=>{const v=events[i-1];check(v?.[0]===1 && v[1]>=0 && v[1]<=65535 && v[2]>=0 && v[2]<=65535,'native left edge lacks a valid pointer location');return v.slice(1,3);});
  check(closeXY(positions[0],positions[1],2),'native tap press/release location differs');return positions[0];
}

async function takePreview(p){
  // Viewport only, no browser chrome. Do not paint labels into the page or modify its DOM.
  const pixel=await colors(p);check(pixel?.width===WIDTH&&pixel?.height===HEIGHT&&matchesPattern(pixel.rgb)&&await p.safeSurface('body'),'preview is not safe visible synthetic media');
  const visible=await p.evaluate(()=>{const onScreen=id=>{const r=document.querySelector(id)?.getBoundingClientRect();return r&&r.left<innerWidth&&r.right>0&&r.bottom>0&&r.top<innerHeight;};return onScreen('#screen')&&onScreen('#network-panel')&&!location.hash&&!location.search;});
  check(visible,'synthetic video and metrics are not both in the preview viewport');const png=await p.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
  check(typeof png.data==='string' && png.data.length>100 && png.data.length<2800000,'unexpected preview image size');return png.data;
}

export async function desktopTools(p,native,wait,capture,captureToolbar){
  const toolbar=await keyboardAndFullscreen(p,native,wait,captureToolbar);
  await arm(p,wait);toolbar.releaseChord=await releaseChord(p,native,wait);await locked(p,'release chord left remote input armed');
  check((await uiState(p)).toolsVisible,'release chord did not expose the local tools');
  const panel=await intervalPanel(p,wait);if(capture)await capture(await takePreview(p));
  await click(p,'#stats-toggle');check(!(await uiState(p)).statsVisible,'stats panel did not collapse');
  const fx=.41,fy=.54;await arm(p,wait);const fit=await clickEvidence(p,native,wait,fx,fy);
  const count=native.events.length;await click(p,'#session-tools');await locked(p,'opening zoom tools retained control');await click(p,'#zoom-in');await locked(p,'zoom did not keep input locked');
  const magnified=await videoPoint(p,fx,fy);check(magnified.w>fit.w*1.05 && magnified.h>fit.h*1.05 && magnified.iw===WIDTH && magnified.ih===HEIGHT,'zoom did not magnify only the local rendered area');
  await interact(p,fx,fy);await quiet(native,count,'zoom implicitly rearmed native input');await arm(p,wait);
  const zoomed=await clickEvidence(p,native,wait,fx,fy);check(closeXY(fit.xy,zoomed.xy,800),'same image point after zoom changed native target');
  const newCount=native.events.length;await click(p,'#session-tools');await locked(p,'opening fit tools retained control');await click(p,'#zoom-fit');await locked(p,'fit rearmed control');
  const restored=await videoPoint(p,fx,fy);check(Math.abs(restored.w-fit.w)<2&&Math.abs(restored.h-fit.h)<2,'fit did not restore contained image geometry');
  await quiet(native,newCount,'fit sent unexpected native input');await arm(p,wait);const endConfirmation=await cancelEnd(p,native,wait,'connected');
  return {toolbar,panel,zoom:{fitNative:fit.xy,zoomedNative:zoomed.xy,localScale:Math.round(zoomed.w/fit.w*100)/100,fitRestored:true,unarmedInputs:0},menuReleased:true,endConfirmation};
}

async function contact(p,type,x,y){const touchPoints=type==='touchEnd'?[]:[{x,y,id:1,radiusX:1,radiusY:1,force:1}];await p.call('Input.dispatchTouchEvent',{type,touchPoints,modifiers:0});}
async function tap(p,pos){await contact(p,'touchStart',pos.x,pos.y);await contact(p,'touchEnd');}
async function drag(p,a,b){await contact(p,'touchStart',a.x,a.y);await contact(p,'touchMove',(a.x+b.x)/2,(a.y+b.y)/2);await contact(p,'touchMove',b.x,b.y);await contact(p,'touchEnd');}
const validXY=n=>[1,2].every(i=>Number.isInteger(n[i])&&n[i]>=0&&n[i]<=65535);

export async function mobileTools(p,native,wait){
  // Emulate only this ephemeral viewer target. The private receiver console and OS are untouched.
  await sizePage(p,'phone');
  try {
    check(await p.evaluate(()=>navigator.maxTouchPoints>=1&&innerWidth<=500),'private mobile viewport or touch emulation unavailable');
    const handle=()=>point(p,'#session-tools');let initial=await uiState(p);
    if(initial.toolsVisible){await tap(p,await handle());await wait(async()=>!(await uiState(p)).toolsVisible,'fold previous desktop end prompt controls');}
    initial=await uiState(p);check(!initial.relative&&initial.virtualDisabled&&!initial.virtualVisible&&!initial.toolsExpanded,'unarmed phone must not expose virtual input');
    const base=native.events.length;await tap(p,await handle());await wait(async()=>(await uiState(p)).toolsVisible,'touch reached floating toolbar handle');
    await tap(p,await point(p,'#touch-mode'));await wait(async()=>(await uiState(p)).relative,'trusted local relative-mode selection');await locked(p,'touch-mode switch must not arm');
    if((await uiState(p)).toolsVisible)await tap(p,await handle());const a=await videoPoint(p,.34,.42),b=await videoPoint(p,.44,.48);check(a.hit&&b.hit,'mobile video drag target occluded');
    await drag(p,a,b);await tap(p,a);await quiet(native,base,'unarmed touch or virtual key reached private receiver');
    await tap(p,await handle());await tap(p,await point(p,'#enable-input'));await wait(async()=>{const s=await snapshot(p),u=await uiState(p);return s.enabled&&s.focused&&u.virtualVisible&&!u.virtualDisabled&&!u.toolsVisible;},'trusted touch arm exposes virtual Enter and folds tools');
    const keyIndex=native.events.length;await tap(p,await point(p,'#virt-enter'));await wait(()=>native.events.slice(keyIndex).some(e=>eq(e,[5,13,28,0,0])),'trusted virtual Enter reached native input');
    const virtual=native.events.slice(keyIndex);check(eq(virtual,[[5,13,28,1,0],[5,13,28,0,0]])&&(await snapshot(p)).focused,'virtual Enter was not one paired main-key down/up with screen focus');
    const start=await videoPoint(p,.34,.42),stop=await videoPoint(p,.44,.48);check(start.hit && stop.hit,'relative endpoints occluded');
    const t0=native.events.length;await tap(p,start);await wait(()=>native.events.slice(t0).some(e=>eq(e,leftUp)),'first relative tap reached private native receiver');const anchor=nativeClick(native.events.slice(t0));
    const td=native.events.length;await drag(p,start,stop);await wait(()=>native.events.length>td,'relative drag motion reached receiver');await delay(90);
    const moves=native.events.slice(td);check(moves.length>0&&moves.every(e=>e[0]===1&&validXY(e)),'relative drag produced a click, key or malformed move');
    const last=moves.at(-1).slice(1,3),delta=[(stop.x-start.x)*65535/start.w,(stop.y-start.y)*65535/start.h];
    const expected=anchor.map((n,i)=>Math.max(0,Math.min(65535,n+delta[i])));check(closeXY(last,expected,750),'relative finger deltas did not move the prior cursor by contained image dimensions');
    const other=await videoPoint(p,.62,.63),t1=native.events.length;check(other.hit,'alternate relative tap target unavailable');await tap(p,other);
    await wait(()=>native.events.slice(t1).some(e=>eq(e,leftUp)),'relative tap paired left release');const tapXY=nativeClick(native.events.slice(t1));
    check(closeXY(tapXY,last,15),'relative tap incorrectly jumped to absolute finger position');
    await click(p,'#status');await locked(p,'mobile focus loss did not close input gate');
    return {touchHandleVerified:true,virtualEnter:{hiddenBeforeArm:true,unarmedInputs:0,downUp:virtual.map(e=>e.slice(1)),focusedAfter:true},relativeTouch:{privateMobileCDP:true,unarmedInputs:0,anchor,dragTo:last,expectedDelta:delta.map(Math.round),moveCount:moves.length,tapAt:tapXY,leftEdges:[1,0]}};
  } finally {await sizePage(p,'desktop');}
}
