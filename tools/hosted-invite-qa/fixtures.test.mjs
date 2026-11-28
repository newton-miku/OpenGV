import test from 'node:test';
import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:net';
import { once } from 'node:events';
import { launchPrivate } from './chromium.mjs';
import { startSite, candidate, viewerAssetCount } from './processes.mjs';
import { receiverConsole, viewer, snapshot, storageClean } from './browser.mjs';
import { parsePanelValues, uiState } from './session-ui.mjs';

test('missing/unpinned candidate cannot start a run',async()=>{
  await assert.rejects(()=>candidate([]),/explicit signal candidate/);
  await assert.rejects(()=>candidate(['--signal','unused','--expect-sha256','invalid']),/explicit signal candidate/);
});

test('panel accepts only complete safe summaries; missing or raw diagnostics are not values',()=>{
  assert.deepEqual(parsePanelValues({route:'直连',resolution:'128×96',fps:'10 fps',bitrate:'356.5 kbps'}),{route:'direct',resolution:[128,96],fps:10,receivedKbps:356.5});
  assert.deepEqual(parsePanelValues({route:'host:127.0.0.1',resolution:'128×96 hidden',fps:'10 fps SSRC',bitrate:'—'}),{route:null,resolution:null,fps:null,receivedKbps:null});
  assert.equal(parsePanelValues({fps:'0 fps'}).fps,0);
});

test('private preflight: host gesture and static production bootstrap, no media or broker dial',{timeout:30000},async()=>{
  // Keep the second port reserved. No WS protocol is emulated; no session or page join is requested.
  const port=createServer(s=>{s.destroy();});let site,browser,owner,page;const listen=once(port,'listening');port.listen(0,'127.0.0.1');await listen;let dials=0;port.on('connection',()=>dials++);
  try { site=await startSite(fileURLToPath(new URL('../../web/hosted-invite/',import.meta.url)));const signal={viewer:'ws://127.0.0.1:'+port.address().port+'/v1/viewer'};site.configure(signal.viewer);
    browser=await launchPrivate('default_public_interface_only');owner=await receiverConsole(browser);let actions=0;await owner.act('create',()=>{actions++;});assert.deepEqual(owner.seen,['create']);assert.equal(actions,1);
    // Independent synthetics; this preflight never exercises real host-produced link issuance.
    const rr=n=>randomBytes(n).toString('base64url');const u=new URL(site.base);u.hash='r='+rr(16)+'&t='+rr(32)+'&k='+rr(32);page=await viewer(browser,site,signal,u,rr(18));const v=await snapshot(page);
    assert.equal(v.state,'idle');assert.equal(v.attached,false);assert.equal(v.ready,false);assert.equal(v.enabled,false);assert.equal(v.disabled,true);assert.equal(v.frames,0);assert.equal(dials,0);assert.equal(await storageClean(page),true);
    assert.equal(site.audit.errors,0);assert.equal(page.audit.bad,0);assert.equal(page.audit.configs,0);assert.equal(page.audit.webSockets,0);assert.ok(page.audit.scrubChecks>=3);
    assert.equal(Object.keys(site.hashes).length,viewerAssetCount);assert.equal(site.audit.servedNames.size,viewerAssetCount-1);assert.equal(site.audit.servedNames.has('config.json'),false);
    const ui=await uiState(page);assert.equal(ui.toolsDisabled,true);assert.equal(ui.toolsVisible,false);assert.equal(ui.statsVisible,false);assert.equal(ui.virtualDisabled,true);
    assert.equal(ui.endVisible,false);assert.equal(await page.safeSurface('body'),true);
  }finally{try{await page?.close();}finally{try{await owner?.close();}finally{try{await browser?.close();}finally{try{await site?.close();}finally{await new Promise(done=>port.close(done));}}}}}
});
