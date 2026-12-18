// Fresh headless Chromium with inherited CDP pipes. No debugging port or attachment to user browsers.
import childProcess from 'node:child_process';
import { access, mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { isAbsolute, join } from 'node:path';
import { CheckFailure, check, stopChild } from './local-cdp.mjs';

async function executable() {
  const roots = [process.env.ProgramFiles, process.env['ProgramFiles(x86)']].filter(Boolean);
  const custom = process.env.OGV_QA_CHROME;
  check(!custom || isAbsolute(custom), 'set OGV_QA_CHROME to an absolute executable path');
  for (const name of custom ? [custom] : [...roots.map(p => join(p,'Google','Chrome','Application','chrome.exe')),
    ...roots.map(p => join(p,'Microsoft','Edge','Application','msedge.exe')), '/usr/bin/google-chrome',
    '/usr/bin/chromium','/Applications/Google Chrome.app/Contents/MacOS/Google Chrome']) {
    try { await access(name); return name; } catch { /* known locations only */ }
  }
  throw new CheckFailure('no Chrome or Edge executable found');
}

class HandshakeTimeout extends CheckFailure {}

export async function launchPrivate(policy = 'default') {
  check(['default','default_public_interface_only','default_public_and_private_interfaces'].includes(policy), 'invalid local ICE probe policy');
  const exe = await executable();
  try {
    return await launchOnce(exe, policy);
  } catch (error) {
    // A cold browser can hang before its first CDP response. Retry only that
    // handshake, once, after the original process and profile are gone.
    if (!(error instanceof HandshakeTimeout)) throw error;
    console.warn('Private Chromium startup timed out. Retrying once with a fresh profile.');
    return launchOnce(exe, policy);
  }
}

async function launchOnce(exe, policy) {
  const profile = await mkdtemp(join(tmpdir(), 'ogv-invite-qa-'));
  const args = ['--headless=new','--remote-debugging-pipe','--user-data-dir='+profile,'--no-first-run','--no-default-browser-check',
    '--disable-default-apps','--disable-extensions','--disable-sync','--disable-breakpad','--disable-component-update',
    '--disable-background-networking','--disable-background-timer-throttling','--disable-renderer-backgrounding',
    '--disable-backgrounding-occluded-windows','--mute-audio','--no-proxy-server','--window-size=1100,850',
    '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1','--allow-loopback-in-peer-connection',
    '--disable-features=WebRtcHideLocalIpsWithMdns,MediaRouter,OptimizationHints','--force-webrtc-ip-handling-policy='+policy,'about:blank'];
  let child, ready = false, ended = false, seq = 0; const pending = new Map(), listeners = new Map();
  function abort() {
    ended = true; for (const task of pending.values()) { clearTimeout(task.timer); task.reject(new CheckFailure('private browser pipe closed')); }
    pending.clear();
  }
  function send(method, params = {}, sessionId) {
    if (ended) return Promise.reject(new CheckFailure('private browser exited'));
    const id = ++seq; return new Promise((resolve,reject) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        const Timeout = ready ? CheckFailure : HandshakeTimeout;
        reject(new Timeout('private CDP timeout: '+method));
      }, method === 'Browser.close' ? 1500 : 12000);
      pending.set(id,{timer,method,resolve,reject});
      child.stdio[3].write(JSON.stringify({id,method,params,sessionId})+'\0');
    });
  }
  async function close() {
    // A browser that never answered getVersion cannot be relied on to answer close.
    try { if (ready && !ended) await send('Browser.close'); } catch { /* process may exit first */ }
    try { await stopChild(child); } finally { abort(); listeners.clear(); await rm(profile,{recursive:true,force:true,maxRetries:8,retryDelay:150}); }
  }
  try {
    child = childProcess.spawn(exe,args,{stdio:['ignore','ignore','ignore','pipe','pipe'],windowsHide:true});
    let buffer=''; child.on('error',abort); child.on('exit',abort); child.stdio[3].on('error',abort); child.stdio[4].on('error',abort);
    child.stdio[4].setEncoding('utf8').on('data',chunk => {
      buffer += chunk; if (buffer.length > 4*1024*1024) { abort(); return; }
      let i; while ((i=buffer.indexOf('\0')) >= 0) {
        let msg; try { msg=JSON.parse(buffer.slice(0,i)); } catch { abort(); return; } buffer=buffer.slice(i+1);
        if (msg.id !== undefined) { const task=pending.get(msg.id); if (!task) continue;
          clearTimeout(task.timer); pending.delete(msg.id); if (msg.error) task.reject(new CheckFailure('private CDP failed: '+task.method));
          else task.resolve(msg.result);
        } else listeners.get(msg.sessionId)?.(msg.method,msg.params);
      }
    });
    const version = await send('Browser.getVersion');
    ready = true;
    return {pipe:{send,listeners},major:parseInt(version.product.split('/').at(-1),10),close};
  } catch (error) {
    try { await close(); } catch (cleanup) {
      throw new AggregateError([error, cleanup], 'private Chromium startup and cleanup both failed');
    }
    throw error;
  }
}

export async function target(browser) {
  const {pipe}=browser; const {browserContextId} = await pipe.send('Target.createBrowserContext',{disposeOnDetach:true});
  let sessionId; const close = async () => { try { await pipe.send('Target.disposeBrowserContext',{browserContextId}); } finally { pipe.listeners.delete(sessionId); } };
  try {
    // These are disposable origins. No browser/OS capture or microphone/camera permission is needed.
    for (const name of ['camera','microphone']) await pipe.send('Browser.setPermission',{permission:{name},setting:'denied',browserContextId});
    const {targetId}=await pipe.send('Target.createTarget',{url:'about:blank',browserContextId});
    ({sessionId}=await pipe.send('Target.attachToTarget',{targetId,flatten:true}));
    const call = (method,params={}) => pipe.send(method,params,sessionId);
    const evaluate = async (fn,...args) => {
      const r = await call('Runtime.evaluate',{expression:'('+fn.toString()+')('+args.map(a=>JSON.stringify(a)).join(',')+')',
        returnByValue:true,awaitPromise:true}); check(!r.exceptionDetails,'private page evaluator failed'); return r.result.value;
    };
    await Promise.all([call('Page.enable'),call('Runtime.enable'),call('Network.enable'),
      call('Emulation.setDeviceMetricsOverride',{width:1100,height:850,deviceScaleFactor:1,mobile:false})]);
    return {call,evaluate,close,listen:fn=>pipe.listeners.set(sessionId,fn),focus:()=>call('Page.bringToFront')};
  } catch (e) { await close(); throw e; }
}
