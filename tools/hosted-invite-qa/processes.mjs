import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { createReadStream } from 'node:fs';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { check, CheckFailure, waitFor, stopChild } from './local-cdp.mjs';

import { inviteParts } from './invite.mjs';

const root=fileURLToPath(new URL('../../',import.meta.url));
const names = JSON.parse(await readFile(new URL('./viewer-assets.json', import.meta.url), 'utf8'));
export const viewerAssetCount = names.length;
const types={'html':'text/html; charset=utf-8','js':'text/javascript; charset=utf-8','mjs':'text/javascript; charset=utf-8',
  'css':'text/css; charset=utf-8','json':'application/json'};
const digest=b=>createHash('sha256').update(b).digest('hex');
async function fileDigest(path) { const h=createHash('sha256'); for await (const b of createReadStream(path)) h.update(b); return h.digest('hex'); }

export async function candidate(args) {
  const opts=new Map(); for (let i=0;i<args.length;i+=2) {
    check(['--signal','--expect-sha256','--assets'].includes(args[i]) && !opts.has(args[i]) && args[i+1] && !args[i+1].startsWith('--'),
      'usage: node tools/hosted-invite-qa/run.mjs --signal PATH --expect-sha256 HEX [--assets DIR]'); opts.set(args[i],args[i+1]);
  }
  const binary=opts.get('--signal'), expected=opts.get('--expect-sha256')?.toLowerCase();
  check(binary && /^[a-f0-9]{64}$/.test(expected||''), 'an explicit signal candidate and its expected SHA-256 are required');
  const sha256=await fileDigest(resolve(binary)); check(expected===sha256,'signal candidate digest mismatch');
  return {binary:resolve(binary),sha256,assets:resolve(opts.get('--assets') || join(root,'web','hosted-invite'))};
}

// Snapshotted bytes, fixed manifest: no request-derived filesystem paths or unsafe proxying. No access log.
export async function startSite(assetDirectory) {
  const blobs=new Map(), hashes={}; for (const name of names) { const b=await readFile(join(assetDirectory,name));
    check(b.length > 0 && b.length < 512*1024, 'missing or oversized static asset'); blobs.set(name,b); hashes[name]=digest(b); }
  let signal,directory=null; const audit={errors:0,requests:0,configs:0,servedNames:new Set()};
  const server=createServer((req,res)=>{
    const suffix = req.url === '/assist/' ? 'index.html' : (req.url?.startsWith('/assist/') ? req.url.slice(8) : null);
    if (req.socket.remoteAddress!=='127.0.0.1' || req.headers.host!=='127.0.0.1:'+server.address().port || req.method!=='GET' || !blobs.has(suffix) || !signal) {
      audit.errors++; res.writeHead(404); res.end(); return;
    }
    audit.requests++; audit.servedNames.add(suffix); const isConfig=suffix==='config.json'; if(isConfig) audit.configs++;
    res.writeHead(200,{'Content-Type':types[suffix.split('.').at(-1)],'Cache-Control':'no-store',
      'Referrer-Policy':'no-referrer','X-Content-Type-Options':'nosniff',
      'Content-Security-Policy':"default-src 'none'; script-src 'self'; style-src 'self'; img-src data:; media-src 'self' blob:; connect-src 'self' "+signal+(directory?" "+new URL(directory).origin:"")+"; form-action 'none'; base-uri 'none'; object-src 'none'"});
    res.end(isConfig ? JSON.stringify(directory?{signalingUrl:signal,deviceApiUrl:directory}:{signalingUrl:signal}) : blobs.get(suffix));
  });
  const listening=once(server,'listening'); server.listen(0,'127.0.0.1'); await listening;
  const origin='http://127.0.0.1:'+server.address().port;
  return {origin,base:origin+'/assist/',audit,hashes,configure(signalURL) {
    const u=new URL(signalURL); check(!signal && u.protocol==='ws:' && u.hostname==='127.0.0.1' && u.pathname==='/v1/viewer' && !u.search && !u.hash && !u.username && !u.password && u.port && u.port!==String(server.address().port),'signal must be a separate literal loopback endpoint'); signal=u.href;
  },enableDirectory(requestURL){
    const u=new URL(requestURL);check(signal&&!directory&&u.protocol==='http:'&&u.hostname==='127.0.0.1'&&u.port&&u.origin!==origin&&u.port!==new URL(signal).port&&u.pathname==='/v1/web-id/request'&&requestURL===u.origin+u.pathname,'expected an independent literal loopback device directory');directory=requestURL;
  },async close(){ server.closeAllConnections(); await new Promise(done=>server.close(done)); }};
}

export async function buildPeer() {
  const dir=await mkdtemp(join(tmpdir(),'ogv-invite-peer-')); const file=join(dir,process.platform==='win32'?'peer.exe':'peer');
  const clean=()=>rm(dir,{recursive:true,force:true,maxRetries:8,retryDelay:100}); let child;
  try {
    // Never fetch a dependency in an isolated QA run. Normal Go build cache is used.
    child=spawn('go',['build','-trimpath','-o',file,'./tools/hosted-invite-qa/peer'],{cwd:root,env:{...process.env,GOPROXY:'off',GOSUMDB:'off',GOTOOLCHAIN:'local'},
      stdio:'ignore',windowsHide:true,timeout:120000});
    const [status]=await once(child,'close'); check(status===0,'offline Go build of real worker adapter failed');
    return {file,sha256:await fileDigest(file),close:clean};
  } catch(e){ await stopChild(child); await clean(); throw e; }
}

export async function startSignal(binary,siteOrigin,compact=false) {
  let endpoint,invalid=false; const child=spawn(binary,['-listen','127.0.0.1:0','-viewer-origin',siteOrigin,...(compact?['-compact-invites']:[])],
    {stdio:['ignore','pipe','pipe'],windowsHide:true});
  const stdout=createInterface({input:child.stdout,crlfDelay:Infinity}),stderr=createInterface({input:child.stderr,crlfDelay:Infinity});
  // Exactly one safe binding announcement is permitted. Never echo process output.
  child.on('error',()=>{invalid=true;}); stdout.on('line',l=>{ const m=/^SIGNAL_LISTEN=(127[.]0[.]0[.]1:([1-9][0-9]{0,4}))$/.exec(l);
    if(endpoint||!m||Number(m[2])>65535) invalid=true; else endpoint='ws://'+m[1]; }); stderr.on('line',()=>{ invalid=true; });
  function health(){ check(!invalid && child.exitCode===null && child.signalCode===null,'signal failed or emitted unexpected diagnostics'); }
  const close=async()=>{ try{ await stopChild(child); } finally { stdout.close(); stderr.close(); } };
  try { await waitFor(()=>{health();return endpoint;},'loopback signal ready',8500); return {viewer:endpoint+'/v1/viewer',host:endpoint+'/v1/host',compact,health,close}; }
  catch(e){ await close(); throw e; }
}

export function startWorker(binary,site,signal,fixture) {
  const child=spawn(binary,[],{stdio:['pipe','pipe','pipe'],windowsHide:true});
  const stdout=createInterface({input:child.stdout,crlfDelay:Infinity}),stderr=createInterface({input:child.stderr,crlfDelay:Infinity});
  const state={events:[],link:null,creates:0,invalid:false,stopping:false,exited:false};
  child.on('error',()=>{ state.invalid=true; }); child.stdin.on('error',()=>{ if(!state.stopping)state.invalid=true; });
  child.on('close',code=>{ state.exited=true; if(!state.stopping && code!==0)state.invalid=true; });
  stderr.on('line',()=>{state.invalid=true;}); stdout.on('line',l=>{
    try { check(l.length<4096,'bad peer IPC'); const e=JSON.parse(l); check(e && ['creating','invited','waiting','connected','closed','acquire'].includes(e.state),'bad peer state');
      check(state.events.length<20 && Object.keys(e).every(k=>k==='state'||k==='url'),'bad peer events');
      if(e.state==='invited'){check(!state.link && typeof e.url==='string' && e.url.startsWith(site.base+'#'),'bad peer invite');
        const u=new URL(e.url), parts=inviteParts(u.hash); check(u.origin===site.origin && u.pathname==='/assist/' && !u.search && !u.username && !u.password &&
          e.url===site.base+u.hash && parts && (signal.compact===undefined || Boolean(parts.seed)===signal.compact), 'invalid invite structure'); state.link=u;
      } else check(!Object.hasOwn(e,'url'),'URL outside invited event'); state.events.push(e.state);
    } catch{ state.invalid=true; }
  });
  function health(){ check(!state.invalid && (!state.exited || state.events.includes('closed')),'fixture worker failed or emitted unexpected output'); }
  return {state,health,create(){ check(!state.creates++,'receiver must create only once'); child.stdin.write(JSON.stringify({action:'create',viewerBase:site.base,hostSignal:signal.host,fixture:fixture.address,credential:fixture.credential.toString()})+'\n'); },
    async close(){state.stopping=true;child.stdin.end();try{await stopChild(child);}finally{ stdout.close(); stderr.close(); state.link=null; }}};
}
