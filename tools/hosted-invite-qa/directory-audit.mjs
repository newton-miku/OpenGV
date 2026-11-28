// No emulation or fulfillment: allow only known real accountd operations; observe status/box shapes, never persist secrets.
import { check } from './local-cdp.mjs';
const fields=(o,ks)=>o&&typeof o==='object'&&Object.keys(o).sort().join(',')===[...ks].sort().join(',');
const token=(s,n)=>typeof s==='string'&&s.length===Math.ceil(n*8/6)&&Buffer.from(s,'base64url').length===n&&Buffer.from(s,'base64url').toString('base64url')===s;
const header=(h,k)=>Object.entries(h??{}).find(([name])=>name.toLowerCase()===k)?.[1];

export function directoryAudit(page, opts, site, submitted, fail) {
  if(!opts)return null;
  const url=new URL(opts.requestURL),origin=url.origin;check(url.protocol==='http:'&&url.hostname==='127.0.0.1'&&url.port&&url.pathname==='/v1/web-id/request'&&!url.search&&!url.hash&&!url.username&&!url.password&&site.origin!==origin,'directory must be separate literal loopback');
  const routes=new Map(['request','status','cancel'].map(name=>[origin+'/v1/web-id/'+name,name]));
  const requests=new Map(),pending=new Set(),auth=new Set(),refs=new Set(),secrets=new Set(); let issuedRef=null,issuedToken=null;
  let errorCode=null;const record=why=>{errorCode??=why;fail();};
  const facts={beforeSubmit:0,preflights:0,requests:0,statusPosts:0,cancels:0,accepted202:0,waiting:0,ready:0,unavailable:0,cors:true,cookieFree:true};
  function validate(q,leaks){const name=routes.get(q.url);if(!name)return false;
    if(!submitted()){facts.beforeSubmit++;return false;}
    const h=q.headers??{};if(header(h,'cookie')||header(h,'referer')||leaks(q.postData??'')||Object.values(h).some(leaks))return false;
    if(q.method==='OPTIONS')return true;if(q.method!=='POST')return false;
    let data;try{data=JSON.parse(q.postData??'');}catch{return false;}
    if(name==='request')return !header(h,'authorization')&&fields(data,['viewerKey','deviceId'])&&data.deviceId===opts.deviceID&&token(data.viewerKey,65);
    const bearer=header(h,'authorization');if(typeof bearer!=='string'||!bearer.startsWith('Bearer ')||!token(bearer.slice(7),32)||!fields(data,['requestId'])||!token(data.requestId,16))return false;
    refs.add(data.requestId);auth.add(bearer.slice(7));return true;
  }
  function request(e,leaks){const name=routes.get(e.request.url);if(!name)return false;
    if(!validate(e.request,leaks))record('client headers/body');const method=e.request.method;requests.set(e.requestId,{method,name});
    if(method==='OPTIONS')facts.preflights++;else if(name==='request')facts.requests++;else if(name==='status')facts.statusPosts++;else facts.cancels++;return true;
  }
  function response(e){const rec=requests.get(e.requestId);if(!rec)return;rec.status=e.response.status;
    if(header(e.response.headers,'access-control-allow-origin')!=='*'||header(e.response.headers,'set-cookie'))record('CORS headers');
    if(rec.method==='OPTIONS'){if(rec.status!==204)record('preflight status');return;}
    if(rec.status!==({request:202,status:200,cancel:204})[rec.name])record('HTTP status');
  }
  async function finished(id){const rec=requests.get(id);requests.delete(id);if(!rec||rec.method==='OPTIONS'||rec.name==='cancel')return;
    const res=await page.call('Network.getResponseBody',{requestId:id});check(!res.base64Encoded&&typeof res.body==='string'&&res.body.length<4096,'unexpected Web-ID HTTP body');
    const o=JSON.parse(res.body);if(rec.name==='request'){check(fields(o,['requestId','accessToken'])&&token(o.requestId,16)&&token(o.accessToken,32),'invalid Web-ID create receipt');
      issuedRef=o.requestId;issuedToken=o.accessToken;secrets.add(issuedRef);secrets.add(issuedToken);facts.accepted202++;return;}
    if(['waiting','unavailable'].includes(o.state)&&fields(o,['state']))facts[o.state]++;
    else {check(o?.state==='ready'&&fields(o,['state','hostKey','iv','box'])&&token(o.hostKey,65)&&token(o.iv,12)&&token(o.box,133),'unsealed or malformed Web-ID response');secrets.add(o.box);facts.ready++;}
  }
  function event(m,e){if(m==='Network.responseReceived')response(e);if(m==='Network.loadingFinished'&&requests.has(e.requestId)){const promise=finished(e.requestId).catch(()=>record('receipt/box shape or lifecycle'));pending.add(promise);promise.finally(()=>pending.delete(promise));}}
  const leaks=a=>typeof a==='string'&&[...secrets].some(s=>s&&a.includes(s));
  async function receipt(){await Promise.all([...pending]);check(facts.requests===1&&facts.accepted202===1&&facts.statusPosts>=1&&refs.size===1&&refs.has(issuedRef)&&auth.size===1&&auth.has(issuedToken)&&!facts.beforeSubmit,'directory authority or before-submit check failed');return {...facts};}
  return {error:()=>errorCode,privateValues:()=>Array.from(secrets),route:raw=>routes.has(raw),validate,request,event,facts,leaks,receipt,clear(){requests.clear();auth.clear();refs.clear();secrets.clear();issuedRef=issuedToken=null;}};
}
