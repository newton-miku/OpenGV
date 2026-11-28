// Observation only: private, disposable Chromium contexts, literal loopback and self-owned synthetic media.
import { check, waitFor } from './local-cdp.mjs';
import { WIDTH, HEIGHT, matchesPattern } from './pattern.mjs';
import { target } from './chromium.mjs';
import { click, colors, dataChannel, interactEnded, rtcStats, safeSurface, snapshot, storageClean } from './browser.mjs';

const sizes={desktop:[1280,800],phone:[390,844]};
const present=r=>r && r.width>0 && r.height>0;
const fully=(r,w,h)=>present(r)&&r.x>=-.5&&r.y>=-.5&&r.x+r.width<=w+.5&&r.y+r.height<=h+.5;
const eq=(a,b)=>JSON.stringify(a)===JSON.stringify(b);
export async function sizePage(p,device){const [width,height]=sizes[device];
  await p.call('Emulation.setDeviceMetricsOverride',{width,height,deviceScaleFactor:1,mobile:device==='phone'});
  await p.call('Emulation.setTouchEmulationEnabled',device==='phone'?{enabled:true,maxTouchPoints:2}:{enabled:false});
}
async function settle(p){await p.evaluate(async()=>{await document.fonts.ready;window.scrollTo({top:0,left:0,behavior:'instant'});
  await new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));});}

// A local Help control must survive an invalid/ended invite, support a trusted keyboard dismissal, and return focus.
export async function verifyGuide(p){
  const observed=()=>p.evaluate(()=>{const h=document.querySelector('#header-help'),g=document.querySelector('#invite-guide'),c=document.querySelector('#guide-close');
    const on=e=>!!e?.getClientRects().length && getComputedStyle(e).visibility==='visible';
    return {controls:h?.getAttribute('aria-controls')==='invite-guide',open:h?.getAttribute('aria-expanded')==='true',closed:h?.getAttribute('aria-expanded')==='false',
      hidden:g?.hidden===true,visible:on(g),closeVisible:on(c),text:!!g?.innerText.trim(),titleFocused:document.activeElement?.id==='guide-title',returnFocused:document.activeElement===h};});
  const closed=s=>s.controls&&s.closed&&s.hidden&&!s.visible&&!s.closeVisible;
  const open=async()=>{await click(p,'#header-help');const s=await observed();check(s.controls&&s.open&&!s.hidden&&s.visible&&s.closeVisible&&s.text&&s.titleFocused,'Help opener did not reveal or focus a local guide');
    check(await p.safeSurface('#invite-guide')&&await p.safeSurface('body'),'unsafe visible guide');};
  check(closed(await observed()),'Help guide should start and remain collapsed until opened');
  await open();await click(p,'#guide-close');let s=await observed();check(closed(s)&&s.returnFocused,'guide Close did not collapse and restore focus');
  await open();const key={key:'Escape',code:'Escape',windowsVirtualKeyCode:27,nativeVirtualKeyCode:27,modifiers:0};
  for(const type of ['rawKeyDown','keyUp'])await p.call('Input.dispatchKeyEvent',{type,...key});
  s=await observed();check(closed(s)&&s.returnFocused&&await storageClean(p),'guide Escape did not safely restore its opener');
  return {initiallyCollapsed:true,keyboardAccessibleOpener:true,titleFocused:true,closeReturnedFocus:true,escapeReturnedFocus:true};
}

function surface(p){return p.evaluate(()=>{const $=q=>document.querySelector(q);
  const on=e=>!!e && !e.hidden && getComputedStyle(e).visibility==='visible' && [...e.getClientRects()].some(r=>r.width>0&&r.height>0);
  const num=n=>Math.round(n*100)/100;const rect=e=>{const r=e.getBoundingClientRect();return {x:num(r.x),y:num(r.y),width:num(r.width),height:num(r.height)};};
  const rgb=s=>{const m=String(s).match(/^rgb\((\d+), (\d+), (\d+)\)$/);return m?m.slice(1).map(Number):null;};
  const first=e=>[...e.children].find(on);
  const ws=$('#workspace'),main=$('main'),card=$('#invite-card'),heading=$('#invite-heading'),join=$('#join'),stage=$('#stage'),screen=$('#screen'),help=$('#header-help'),guide=$('#invite-guide');
  const ids=['#open-desktop','#device-form','#remote-device-id','#desktop-launch-help','#floating-actions','#enable-input','#disconnect','#session-tools','#virt-enter','#touch-mode','#tools-panel','#network-panel','#guide-close','#session-actions'];
  if([ws,main,card,heading,join,stage,screen,help,guide,...ids.map($)].some(e=>!e))return null;
  const act=[...$('#session-actions').querySelectorAll('button,a[href],input,select,textarea,[tabindex],[role=button]')].filter(on);
  const mainAct=[...main.querySelectorAll('button,a[href],input,select,textarea,[tabindex],[role=button]')].filter(e=>on(e)&&!e.disabled&&e.tabIndex>=0);
  const virtualKeys=[...$('#virtual-controls').querySelectorAll('button:not(#touch-mode)')];
  const phase=['idle','connecting','waiting','connected','closed','error'].find(s=>s===ws.dataset.phase)||null;
  const detail=['deviceEntry','deviceDeployment','noInvite','invalid','first','connected','denied','closed','interrupted','network','idle','waiting','armed','paused'].find(s=>s===ws.dataset.detail)||null;
  return {view:['invite','session'].find(s=>s===ws.dataset.view)||null,phase,detail,viewport:[innerWidth,innerHeight],contentWidth:document.documentElement.clientWidth,dpr:devicePixelRatio,wideScroll:Math.max(0,document.documentElement.scrollWidth-document.documentElement.clientWidth,document.body.scrollWidth-document.documentElement.clientWidth),
    firstCard:first(main)===ws&&first(ws)===card&&card.contains(heading),oldDesktopChrome:document.querySelectorAll('.side-rail,#app-navigation,#nav-menu,.display-tab,[role=tablist]').length,
    helpVisible:on(help),guideCollapsed:help.getAttribute('aria-expanded')==='false'&&help.getAttribute('aria-controls')==='invite-guide'&&guide.hidden&&!on(guide),
    primaryCount:main.querySelectorAll('button.primary').length,joinIsPrimary:join.matches('button.primary')&&card.contains(join),mainActions:mainAct.map(e=>e.id).sort(),
    visibleActions:act.length,joinVisible:on(join),joinDisabled:join.disabled,mainActionable:mainAct.length,
    mediaChildrenWithBoxes:[...$('#view-shell').querySelectorAll('*')].filter(on).length,virtualEnterVisible:on($('#virt-enter')),virtualKeys:virtualKeys.length,virtualLocked:virtualKeys.every(e=>e.disabled),
    desktopAvailable:on($('#open-desktop'))&&!$('#open-desktop').disabled&&$('#desktop-launch-help').hidden,
    deviceField:on($('#remote-device-id'))&&!$('#remote-device-id').disabled&&on($('#device-form')),
    handleVisible:on($('#session-tools'))&&!$('#session-tools').disabled, armVisible:on($('#enable-input')),
    oneLiveLeave:document.querySelectorAll('#disconnect').length===1&&$('#floating-actions').contains($('#disconnect')),
    toolsFolded:$('#session-tools').getAttribute('aria-expanded')==='false'&&!on($('#tools-panel'))&&!on($('#network-panel')),
    arm:!$('#enable-input').disabled,armed:$('#enable-input').getAttribute('aria-pressed')==='true',
    rects:{workspace:rect(ws),card:rect(card),heading:rect(heading),help:rect(help),status:rect($('#status')),join:rect(join),stage:rect(stage),video:rect(screen)},
    colors:{page:rgb(getComputedStyle(document.documentElement).backgroundColor),panel:rgb(getComputedStyle(ws).backgroundColor),line:rgb(getComputedStyle(ws).borderTopColor),ink:rgb(getComputedStyle(heading).color),primary:rgb(getComputedStyle(join).backgroundColor)},
    fontPx:{heading:parseFloat(getComputedStyle(heading).fontSize),status:parseFloat(getComputedStyle($('#status')).fontSize),help:parseFloat(getComputedStyle(help).fontSize),join:parseFloat(getComputedStyle(join).fontSize)}};});}

function base(l,device){const [w,h]=sizes[device];
  check(l&&eq(l.viewport,[w,h])&&l.dpr===1&&l.wideScroll===0,'unexpected or horizontally overflowing viewport');
  check(l.firstCard&&l.helpVisible&&fully(l.rects.help,w,h)&&l.guideCollapsed&&l.oldDesktopChrome===0,'entry content is not first, Help is not a disclosure, or desktop navigation was copied');
  check(l.primaryCount===1&&l.joinIsPrimary&&l.toolsFolded,'unexpected primary controls in web flow');
  check(eq(l.colors.page,[246,249,251])&&eq(l.colors.panel,[255,255,255])&&eq(l.colors.line,[226,229,232])&&eq(l.colors.ink,[31,35,41]),'served surface lost OpenGV semantic colors');
  check(l.fontPx.heading>l.fontPx.status&&l.fontPx.status>=12&&l.fontPx.help>=12,'reading hierarchy missing');
  const r=l.rects.workspace;check(Math.abs(r.x-(l.contentWidth-r.width)/2)<2 && r.x>=5,'workspace not centered: content/left/card '+[l.contentWidth,r.x,r.width].join('/'));
}
function entry(l,device,kind){const [w,h]=sizes[device],r=l.rects;
  check(l.view==='invite'&&!l.arm&&!l.armed&&r.stage.height===0&&r.video.height===0&&l.mediaChildrenWithBoxes===0&&!l.virtualEnterVisible,'pre-session page contains an empty player or live controls');
  check(r.workspace.width<=(device==='desktop'?720:w)&&fully(r.heading,w,h)&&fully(r.status,w,h)&&fully(r.card,w,h),'entry headline, guidance or card exceed first screen');
  check(l.desktopAvailable&&!l.handleVisible,'expected only a local desktop handoff, not a hidden session handle');
  if(kind==='invite')check(l.phase==='idle'&&!l.joinDisabled&&l.joinVisible&&!l.deviceField&&eq(l.mainActions,['join','open-desktop'])&&l.visibleActions===1&&fully(r.join,w,h)&&r.join.height>=44&&eq(l.colors.primary,[53,127,245]),'valid invite lacks one visible blue primary action within first screen');
  else if(kind==='noInvite')check(l.phase==='idle'&&l.detail==='deviceEntry'&&l.deviceField&&l.joinVisible&&l.joinDisabled&&eq(l.mainActions,['open-desktop','remote-device-id']),'empty link lacks a locked ID request form');
  else check(l.phase==='error'&&l.detail==='invalid'&&!l.deviceField&&!l.joinVisible&&l.joinDisabled&&l.visibleActions===0&&eq(l.mainActions,['open-desktop']),'malformed entry exposed a join path or selected wrong guidance');
}
function live(l,device,decoded){const [w,h]=sizes[device],r=l.rects;
  check(l.view==='session'&&l.phase==='connected'&&!l.joinVisible&&l.arm&&!l.armVisible&&!l.armed&&l.handleVisible&&l.oneLiveLeave&&l.visibleActions===0,'presented session not in read-only watch flow');
  check(r.workspace.width>=w*.85&&r.stage.width>=r.workspace.width*.94&&r.stage.height>=160&&fully(r.video,w,h),'live watch area is narrow, offscreen or still invite-sized');
  const scale=Math.min(r.video.width/decoded.width,r.video.height/decoded.height),pw=decoded.width*scale,ph=decoded.height*scale;
  check(pw>=r.stage.width*.52&&ph>=r.stage.height*.90,'contained 4:3 synthetic picture does not occupy the watch surface');
  check(!l.virtualEnterVisible&&l.virtualKeys>=2&&l.virtualLocked,'unarmed viewport exposed virtual remote inputs');
  return {containedWidth:Math.round(pw*100)/100,containedHeight:Math.round(ph*100)/100,stageToWorkspace:Math.round(r.stage.width/r.workspace.width*1000)/1000,decodedPictureToStage:Math.round(pw/r.stage.width*1000)/1000};
}

export async function sampleViews(p,kind,collect){const views={};try{
  for(const device of ['desktop','phone']){await sizePage(p,device);await settle(p);const l=await surface(p);base(l,device);
    if(kind==='live'){const s=await snapshot(p),pixel=await colors(p);check(s.ready&&s.frames>=2&&s.attached&&!s.enabled&&!s.disabled&&pixel?.width===WIDTH&&pixel.height===HEIGHT&&matchesPattern(pixel.rgb),'captured media is not a real painted read-only synthetic stream');
      l.paint=live(l,device,pixel);l.decoder={...pixel,frames:s.frames};
    }else entry(l,device,kind);
    check(await storageClean(p)&&await p.safeSurface('body'),'viewport contains secrets, transport identifiers or persisted invitation');
    if(collect){const {data}=await p.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
      check(typeof data==='string'&&data.length>100&&data.length<2800000,'unexpected private viewport PNG size');collect(kind+'-'+device,data);}
    views[device]=l;
  }return views;
}finally{await sizePage(p,'desktop');await settle(p);}}

// Empty and deliberately malformed non-secret fragments use separate disposable contexts, before any receiver gesture.
// No production signal changes: the page must render safe guidance without even fetching an endpoint config.
export async function publicEntry(env,kind,collect){const {site,browser,f,signal}=env,p=await target(browser),n=f.sessions.length;
  let bad=0,sockets=0,configs=0,exceptions=0;const paths=new Set(['/assist/',...Object.keys(site.hashes).map(n=>'/assist/'+n)]);
  const allowed=raw=>{try{const u=new URL(raw);return u.origin===site.origin&&paths.has(u.pathname)&&!u.search&&!u.hash&&!u.username&&!u.password;}catch{return false;}};
  p.listen((method,e)=>{if(method==='Fetch.requestPaused'){const ok=allowed(e.request.url)&&e.request.method==='GET';if(!ok)bad++;
    p.call(ok?'Fetch.continueRequest':'Fetch.failRequest',ok?{requestId:e.requestId}:{requestId:e.requestId,errorReason:'BlockedByClient'}).catch(()=>bad++);}
    if(method==='Network.requestWillBeSent'){if(!allowed(e.request.url))bad++;else if(new URL(e.request.url).pathname.endsWith('/config.json'))configs++;}
    if(method==='Network.webSocketCreated')sockets++;if(method==='Runtime.exceptionThrown')exceptions++;});
  p.safeSurface=q=>safeSurface(p,q,[f.credential.toString(),site.origin,signal.viewer]);
  try{await p.call('Fetch.enable',{patterns:[{urlPattern:'http*',requestStage:'Request'}]});await p.focus();
    const nav=await p.call('Page.navigate',{url:site.base+(kind==='noInvite'?'':'#bad-format')});check(!nav.errorText,'public invite entry failed navigation');
    const device=kind==='noInvite',state=device?'idle':'error',reason=device?null:'invalid',detail=device?'deviceEntry':'invalid';
    await waitFor(async()=>{const s=await snapshot(p);return s.state===state&&s.reason===reason&&s.disabled&&!s.enabled&&!s.ready&&!s.frames&&!s.attached&&await p.evaluate(detail=>document.querySelector('#workspace').dataset.detail===detail,detail);},'public entry ready without media or input',6500);
    const views=await sampleViews(p,kind,collect),guide=await verifyGuide(p);await interactEnded(p);
    const inert=async(expected)=>{const after=await snapshot(p),rtc=await rtcStats(p),dc=await dataChannel(p);
      check(!bad&&configs===expected&&!sockets&&!exceptions&&n===f.sessions.length&&!rtc.observedPeers&&!dc.open&&after.disabled&&!after.enabled&&!after.attached&&!after.frames&&await storageClean(p),'public entry negotiated without consent, requested unexpected config or retained sensitive state');};
    await inert(0);let deviceSubmit=null;
    if(device){
      // Only deliberate foreground input in this disposable tab. No POST/WS destination is configured for device IDs.
      await click(p,'#remote-device-id');await p.call('Input.insertText',{text:'23456789'});
      const disabled=()=>p.evaluate(()=>document.querySelector('#join').disabled);check(await disabled(),'short device ID enabled submission');
      const enter={key:'Enter',code:'Enter',windowsVirtualKeyCode:13,nativeVirtualKeyCode:13};
      for(const type of ['rawKeyDown','keyUp'])await p.call('Input.dispatchKeyEvent',{type,...enter});await inert(0);
      await p.call('Input.insertText',{text:'1'});check(!await disabled(),'valid synthetic ID left the request disabled');await inert(0);
      await click(p,'#join');await waitFor(()=>p.evaluate(()=>document.querySelector('#workspace').dataset.detail==='deviceDeployment'&&!document.querySelector('#device-form').hidden),'missing ID service returns local deployment guidance');
      await inert(1);deviceSubmit={invalidBlocked:true,validEnabled:true,configBeforeGesture:0,configAfterSubmit:configs,postRequests:0,detail:'deviceDeployment'};
    }
    return {state,reason,detail,views,guide,configRequestsBeforeSubmit:0,configRequests:configs,deviceSubmit,webSockets:sockets,livePeers:0,openChannels:0,nativeSessionsCreated:f.sessions.length-n};
  }finally{await p.close();}}
