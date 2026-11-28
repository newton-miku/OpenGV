// No JS-generated input, fake fullscreen or DOM patching. CDP drives a disposable headless target.
import { createHash } from 'node:crypto';
import { check, click, key } from './local-cdp.mjs';

export async function controlKey(page, name, pressed=true, modifiers=0) {
  const spec={Tab:['Tab',9],Enter:['Enter',13],Escape:['Escape',27],Shift:['ShiftLeft',16]}[name];
  check(spec,'unknown local control key');
  const text=pressed&&name==='Enter'?'\r':null;
  await page.call('Input.dispatchKeyEvent',{type:pressed?(text?'keyDown':'rawKeyDown'):'keyUp',key:name,code:spec[0],
    windowsVirtualKeyCode:spec[1],nativeVirtualKeyCode:spec[1],modifiers,...(text?{text,unmodifiedText:text}:{})});
}
async function stroke(page,name,modifiers=0){await controlKey(page,name,true,modifiers);await controlKey(page,name,false,modifiers);}
const focus=p=>p.evaluate(()=>document.activeElement?.id);
const open=p=>p.evaluate(()=>document.querySelector('#session-tools').getAttribute('aria-expanded')==='true'&&!document.querySelector('#tools-panel').hidden);
const owned=p=>p.evaluate(()=>document.fullscreenElement===document.querySelector('#workspace'));

async function surface(page,full,capture){
  const view=await page.evaluate(()=>{const $=id=>document.getElementById(id);
    const rect=el=>{const {left,top,right,bottom,width,height}=el.getBoundingClientRect();return {left,top,right,bottom,width,height};};
    const root=$('workspace'),shell=$('tools-shell'),handle=$('session-tools'),stage=$('stage'),video=$('screen'),r=rect(handle),s=rect(stage);
    return {viewport:[innerWidth,innerHeight],handle:r,stage:s,fullscreen:document.fullscreenElement===root,
      stageSibling:shell.parentElement===stage.parentElement&&!stage.contains(handle),handleHit:handle.contains(document.elementFromPoint((r.left+r.right)/2,(r.top+r.bottom)/2)),
      videoHit:document.elementFromPoint((s.left+s.right)/2,(s.top+s.bottom)/2)===video,folded:$('tools-panel').hidden,focus:document.activeElement?.id,armed:$('enable-input').getAttribute('aria-pressed')==='true'};});
  const s=view.stage,r=view.handle,[w,h]=view.viewport;
  check(view.fullscreen===full&&view.stageSibling&&view.handleHit&&view.videoHit&&view.folded&&!view.armed, 'floating handle is occluded, nested in remote input, or unexpectedly armed');
  check(r.width>0&&r.height>=40&&r.left>=0&&r.right<=w+1&&r.top>=0&&r.bottom<=h+1&&s.right-r.right>=0&&s.right-r.right<=32&&r.top-s.top>=0&&r.top-s.top<=32,'floating handle is not anchored to the viewing surface');
  if(full)check(view.focus==='session-tools'&&Math.abs(s.width-w)<4&&Math.abs(s.height-h)<4,'fullscreen lost the reachable local handle or failed to fill its viewport');
  // A real compositor capture from the same verified state; never expose a raw screenshot of an unverified surface.
  check(await page.safeSurface('body'),'unsafe toolbar screenshot');
  const png=await page.call('Page.captureScreenshot',{format:'png',fromSurface:true,captureBeyondViewport:false});
  const bytes=Buffer.from(png.data,'base64');check(bytes.length>=128&&bytes.length<=2800000&&bytes.readUInt32BE(0)===0x89504e47,'unexpected compositor image');
  const screenshot={dimensions:[bytes.readUInt32BE(16),bytes.readUInt32BE(20)],sha256:createHash('sha256').update(bytes).digest('hex')};
  check(screenshot.dimensions[0]===w&&screenshot.dimensions[1]===h,'toolbar evidence viewport/PNG mismatch');
  if(capture)capture(full?'fullscreen':'window',png.data);
  return {viewport:view.viewport,stage:s,handle:r,fullscreen:view.fullscreen,accessibleHandle:true,unobstructedPicture:true,inputSurfaceSeparate:true,armed:false,screenshot};
}

export async function keyboardAndFullscreen(p,native,wait,capture){
  const count=native.events.length;check(!await open(p)&&!await owned(p),'expected a folded windowed session');
  let tabs=0;do {await stroke(p,'Tab');tabs++;} while(await focus(p)!=='session-tools'&&tabs<32);
  check(await focus(p)==='session-tools','trusted Tab traversal could not reach floating handle');
  await stroke(p,'Enter');await wait(async()=>await open(p)&&await focus(p)==='session-tools','trusted Enter opens local toolbar');
  await key(p,'A',true);await key(p,'A',false);await stroke(p,'Escape');await wait(async()=>!await open(p)&&await focus(p)==='session-tools','Escape restores folded handle focus');
  const windowed=await surface(p,false,capture);
  await click(p,'#session-tools');await click(p,'#fullscreen');await wait(async()=>await owned(p)&&!await open(p)&&await focus(p)==='session-tools','actual workspace fullscreen with a reachable folded handle');
  const fullscreen=await surface(p,true,capture);
  await stroke(p,'Enter');await wait(()=>open(p),'local controls reachable while fullscreen');await key(p,'A',true);await key(p,'A',false);
  await click(p,'#fullscreen');await wait(async()=>!await owned(p)&&!await open(p)&&await focus(p)==='session-tools','return to windowed view keeps handle focus');
  check(native.events.length===count,'local toolbar keyboard/fullscreen sent unexpected native input');
  return {windowed,fullscreen,tabSteps:tabs,enterExpanded:true,escapeRestoredFocus:true,fullscreenExitRestoredFocus:true,localNativeInputs:0};
}

export async function releaseChord(p,native,wait){
  const start=native.events.length;await key(p,'B',true);await wait(()=>native.events.slice(start).some(e=>e[0]===5&&e[1]===66&&e[3]===1),'held B reached private receiver');
  // Generate the complete physical chord. Shift can reach the focused remote screen; Escape is reserved and must never reach it.
  await controlKey(p,'Shift',true,8);await stroke(p,'Escape',8);await controlKey(p,'Shift',false);await key(p,'B',false);
  await wait(async()=>await open(p)&&await focus(p)==='session-tools'&&native.events.slice(start).some(e=>e[0]===5&&e[1]===66&&e[3]===0),'release chord opens tools and resets held key');
  const got=native.events.slice(start),held=got.filter(e=>e[0]===5&&e[1]===66).map(e=>e[3]);
  check(held.join(',')==='1,0'&&!got.some(e=>e[0]===5&&e[1]===27),'release chord sent Escape or failed to release B exactly once');
  return {trustedChord:true,heldB:held,escapedToLocalHandle:true,remoteEscape:0};
}
