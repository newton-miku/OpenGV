// Read-only measurements in an isolated Chromium target; never patch markup, styles or app state.
import { check } from './local-cdp.mjs';
export const sizes = { desktop: { width: 1280, height: 900 }, mobile: { width: 390, height: 844 } };
const mark = [ // internal/desktopui/icons.go, iconBrand
  ['#2c73f3','M3.5 5A2 2 0 0 1 5.5 3h13A2 2 0 0 1 20.5 5v10h-2V6a1 1 0 0 0-1-1h-11a1 1 0 0 0-1 1v7.5h-2z'],
  ['#198ddc','M2 15.5h6.5l2 2H18l2.5-2H22v1.25A3.25 3.25 0 0 1 18.75 20h-13.5A3.25 3.25 0 0 1 2 16.75z'],
  ['#35cef3','M10 7h4l-1.35 3H16l-5.3 5 .95-3.6H9z'],
];

export async function settle(p) {
  await p.evaluate(async () => { await document.fonts.ready; await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r))); });
}
export async function setViewport(p, mode) {
  const mobile = mode === 'mobile';
  await p.call('Emulation.setDeviceMetricsOverride', { ...sizes[mode], deviceScaleFactor: 1, mobile });
  await p.call('Emulation.setTouchEmulationEnabled', { enabled: mobile, ...(mobile ? { maxTouchPoints: 1 } : {}) });
  await settle(p);
}
export async function navigationKey(p, key) {
  const code = { Tab: 9, Escape: 27 }[key]; check(code, 'unrecognized navigation key');
  for (const type of ['rawKeyDown','keyUp']) await p.call('Input.dispatchKeyEvent', {type, key, code: key, windowsVirtualKeyCode: code, nativeVirtualKeyCode: code});
}
export async function keyboardFocus(p) {
  for (let i = 0; i < 10; i++) {
    await navigationKey(p, 'Tab');
    const f = await p.evaluate(() => {
      const e = document.querySelector('#join'); if (document.activeElement !== e) return null;
      const s = getComputedStyle(e), b=e.getBoundingClientRect();
      return { focusVisible:e.matches(':focus-visible'), outlineWidth:parseFloat(s.outlineWidth), outlineStyle:s.outlineStyle, outlineColor:s.outlineColor,
        unobscured:b.top>2 && b.bottom<innerHeight-2 && e.contains(document.elementFromPoint(b.x+b.width/2,b.y+b.height/2)) };
    });
    if (f) { check(f.focusVisible && f.outlineStyle==='solid' && f.outlineWidth>=2 && f.unobscured, 'join keyboard focus ring not visible'); return f; }
  }
  check(false, 'real Tab could not reach join');
}

// Only fixed selector names, metrics, palette and checks leave the page. No text/attributes from negotiation.
export async function inspectLayout(p, mode, state) {
  const result = await p.evaluate(({mode,state,size,mark}) => {
    const el=q=>document.querySelector(q), css=e=>getComputedStyle(e);
    const visible=e=>!!e && !!e.getClientRects().length && e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true});
    const rgba=s=>(s.match(/[0-9.]+/g)||[]).map(Number), round=n=>Math.round(n*100)/100;
    const hex=a=>'#'+a.slice(0,3).map(x=>Math.round(x).toString(16).padStart(2,'0')).join('');
    const over=(a,b)=>b.map((x,i)=>a[i]*(a[3]??1)+x*(1-(a[3]??1)));
    const surface=e=>e?over(rgba(css(e).backgroundColor),surface(e.parentElement)):[255,255,255];
    const lum=a=>a.map(n=>{const c=n/255; return c<=.04045?c/12.92:((c+.055)/1.055)**2.4;}).reduce((s,n,i)=>s+n*[.2126,.7152,.0722][i],0);
    const ratio=e=>{const b=surface(e), x=lum(b), y=lum(over(rgba(css(e).color),b));return (Math.max(x,y)+.05)/(Math.min(x,y)+.05);};
    const problems=[]; const req=(ok,msg)=>{if(!ok)problems.push(msg);};
    const root=document.documentElement, card=el('#workspace'), aside=el('.side-rail'), page=el('main'), brand=el('.brand-mark');
    const vp={width:innerWidth,height:innerHeight,deviceScaleFactor:devicePixelRatio,visualScale:visualViewport.scale,documentWidth:root.scrollWidth,clientWidth:root.clientWidth,bodyWidth:document.body.scrollWidth,documentHeight:root.scrollHeight};
    req(vp.width===size.width && vp.height===size.height && vp.deviceScaleFactor===1 && vp.visualScale===1,'viewport size or scale');
    req(vp.documentWidth===vp.clientWidth && vp.bodyWidth<=vp.clientWidth,'page horizontal overflow');
    const layout=mode==='desktop'?(visible(aside)&&aside.getBoundingClientRect().width>=150&&page.getBoundingClientRect().left>=aside.getBoundingClientRect().right-1?'side-by-side':'wrong'):(!visible(aside)&&Math.abs(page.getBoundingClientRect().left)<1?'single-column':'wrong'); req(layout!=='wrong','layout breakpoint');
    const phase=card.dataset.phase, ready=el('#screen').dataset.ready==='true', armed=el('#enable-input').getAttribute('aria-pressed')==='true';
    const expected={ready:'idle',waiting:'waiting',approved:'connected',network:'connected',confirmation:'connected',invalid:'error'}[state];
    req(phase===expected && el('#status').dataset.state===expected && !armed,'gated phase or readonly');
    req(ready===['approved','network','confirmation'].includes(state),'decoded readiness');
    req(el('#join').disabled===(state!=='ready') && (state==='confirmation'?el('#session-actions').inert:el('#enable-input').disabled===!ready),'join or input gate');
    req(state!=='invalid'||el('#status').dataset.reason==='invalid','invalid replay reason');
    req(visible(el('#stage-placeholder'))===!ready,'empty state overlay');
    req(visible(el('#network-panel'))===(state==='network')&&visible(el('#end-prompt'))===(state==='confirmation'),'disclosures');
    const ink=q=>hex(rgba(css(el(q)).color)), bg=q=>hex(surface(el(q)));
    const theme={root:bg('body'),brandBar:bg('.brand-bar'),main:bg('main'),card:bg('#workspace'),cardBorder:hex(rgba(css(card).borderTopColor)),cardBorderPx:parseFloat(css(card).borderTopWidth),cardRadiusPx:parseFloat(css(card).borderTopLeftRadius),headingPx:parseFloat(css(el('h1')).fontSize),headingInk:ink('h1'),secondaryInk:ink('.intro'),statusAccent:hex(rgba(css(el('#status')).borderLeftColor)),activeAction:state==='ready'?bg('#join'):null,placeholder:ready?null:bg('.stage-empty')};
    req(theme.root==='#f2f7fa'&&theme.brandBar==='#edf2f5'&&theme.main==='#f6f9fb'&&theme.card==='#ffffff'&&theme.cardBorder==='#e2e5e8'&&theme.cardBorderPx===1&&theme.cardRadiusPx===4&&theme.headingInk==='#1f2329','native palette/card');
    req(mode==='desktop'?theme.headingPx===24:theme.headingPx>=20,'title'); req(state==='invalid'||theme.statusAccent==='#3786f7','signature blue'); req(ready||theme.placeholder==='#f5f7f9','empty stage field');
    const paths=brand?Array.from(brand.querySelectorAll('path'),e=>[hex(rgba(css(e).fill)),e.getAttribute('d')]):[];
    const nativeBrand=visible(brand)&&brand.getAttribute('viewBox')==='0 0 24 24'&&JSON.stringify(paths)===JSON.stringify(mark);req(nativeBrand,'native lightning mark');
    const first=['.brand span','.platform-label','h1','.intro','#workspace-title','#phase-label','#status','#join','#enable-input','#disconnect','#session-tools'];
    const normal=['.view-heading h3','.view-heading span','#input-help','footer span',...Array.from(el('#virtual-controls').querySelectorAll('button'),e=>'#'+e.id),ready?'#screen':'#stage-placeholder'];
    const network=['#network-title','#zoom-in','#zoom-out','#zoom-fit','#zoom-label','#fullscreen','#stats-toggle','.view-tools .legend','#network-panel .hint'];
    for(let i=1;i<=8;i++)network.push('.metrics > div:nth-child('+i+') > dt','.metrics > div:nth-child('+i+') > dd');
    const selectors=state==='confirmation'?['#end-title','#end-info','#end-cancel','#end-confirm']:[...first,...normal,...(state==='network'?network:[])];
    if(mode==='desktop'&&state!=='confirmation')selectors.push('.rail-current','.rail-help summary');
    const controls=[],contrasts=[]; let textLineRects=0,hitPoints=0,smallestTouch=null;
    for(const q of selectors) {
      const e=el(q); if(!visible(e)){problems.push('not rendered: '+q); continue;}
      e.scrollIntoView({block:'center',inline:'nearest',behavior:'instant'}); const r=e.getBoundingClientRect();
      req(r.left>=-1&&r.right<=vp.clientWidth+1&&r.height>0&&r.width>0,'geometry: '+q);
      const ctrl=e.matches('button,summary'), hitRoot=q==='#stage-placeholder'?el('#stage'):e;
      for(const x of ctrl?[.22,.5,.78]:[.5]){const h=document.elementFromPoint(r.left+r.width*x,r.top+r.height/2);req(hitRoot.contains(h),'covered: '+q);hitPoints++;}
      if(ctrl){controls.push({q,x:r.left+scrollX,y:r.top+scrollY,w:r.width,h:r.height});if(mode==='mobile'&&e.matches('button'))smallestTouch=Math.min(smallestTouch??Infinity,r.height);}
      if(q==='#screen')continue; req(e.innerText.trim().length>0,'wording: '+q);
      const walker=document.createTreeWalker(e,NodeFilter.SHOW_TEXT);for(let node=walker.nextNode();node;node=walker.nextNode()){
        if(!node.textContent.trim())continue;const range=document.createRange();range.selectNodeContents(node);
        for(const t of range.getClientRects()){textLineRects++;req(t.left>=r.left-1&&t.right<=r.right+1&&t.top>=r.top-2&&t.bottom<=r.bottom+2,'text clipped: '+q);}
      }
      if(!e.matches(':disabled')){const v=ratio(e);req(v>=4.5,'active contrast: '+q);contrasts.push([q,v]);}
    }
    for(let i=0;i<controls.length;i++) for(const b of controls.slice(i+1)){const a=controls[i];req(Math.min(a.x+a.w,b.x+b.w)-Math.max(a.x,b.x)<1||Math.min(a.y+a.h,b.y+b.h)-Math.max(a.y,b.y)<1,'overlap: '+a.q+'/'+b.q);}
    if(smallestTouch!==null)req(smallestTouch>=44,'mobile button height below 44');
    const worst=contrasts.sort((a,b)=>a[1]-b[1])[0];window.scrollTo({top:0,left:0,behavior:'instant'});
    return {viewport:vp,layout,phase,ready,inputArmed:armed,nativeBrand,theme,visibleTargets:selectors.length,hitPoints,textLineRects,controlCount:controls.length,minimumActiveContrast:worst?{selector:worst[0],ratio:round(worst[1])}:null,smallestMobileButtonHeight:smallestTouch,problems:[...new Set(problems)]};
  },{mode,state,size:sizes[mode],mark});
  check(!result.problems.length,mode+' '+state+': '+result.problems.join(', '));delete result.problems;return result;
}
