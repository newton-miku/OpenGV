import test from "node:test";
import assert from "node:assert/strict";
import { setImmediate as tick } from "node:timers/promises";
import { harness, join, offer, accept, until, room, ticket, secret, fragment, mac, answer, completeOffer, ptr, CRLF } from "./fixture.mjs";

// Lifecycle tests use in-process doubles only. No actual capability, endpoint, desktop, or device is exercised.
function endsReleased(h) {
  assert.deepEqual(h.dc.sent.slice(-2), [{ type: "input", kind: "reset" }, { type: "input-mode", enabled: false }]);
  assert.equal(h.toggle.attrs["aria-pressed"], "false"); assert.equal(h.screen.dataset.input, "false");
}
function uiScrubbed(h) {
  const exposed = h.status.textContent + JSON.stringify(h.status.dataset) + JSON.stringify(h.screen.dataset);
  assert.equal([room, ticket, secret, "synthetic answer", "synthetic complete offer"].some(v => exposed.includes(v)), false);
}

 test("deployment hints and invalid invitations never dial; HTTPS static base uses only configured WSS", async () => {
  for (const [opts, reason] of [[{fragment:fragment + "&s=foo"}, "invalid"], [{address:"http://localhost/assist/"}, "secure"],
    [{nested:true}, "secure"], [{secure:false}, "secure"]]) {
    const h = await harness(opts); assert.equal(h.reason,reason); assert.equal(h.state,"error");
    assert.ok(h.join.disabled && h.toggle.disabled && h.leave.disabled); h.press("join"); await tick();
    assert.equal(h.sockets.length + h.fetches.length,0); uiScrubbed(h);
  }
  for (const opts of [{config:{signalingUrl:""}}, {address:"https://cdn.invalid/assist/",config:{signalingUrl:"ws://127.0.0.1/v1/viewer"}}]) {
    const h = await harness(opts); assert.equal(h.state,"idle"); assert.equal(h.fetches.length,0);
    h.press("join"); await until(() => h.state === "error"); assert.equal(h.reason,"deployment");
    assert.ok(h.join.disabled && h.toggle.disabled && h.leave.disabled); assert.equal(h.sockets.length,0); uiScrubbed(h);
  }
  const h=await harness({address:"https://assets.invalid/cdn/assist/?signal=bad", config:{signalingUrl:"wss://broker.invalid/v1/viewer"}});
  assert.equal(h.state,"idle"); assert.equal(h.join.disabled,false); assert.equal(h.fetches.length,0);
  h.press("join"); await until(()=>h.ws); assert.equal(h.fetches.length,1);
  assert.ok(h.fetches[0].url.pathname.endsWith("/web/hosted-invite/config.json")); // module-relative, not page query
  assert.equal(h.fetches[0].opts.credentials,"omit"); assert.equal(h.fetches[0].opts.redirect,"error"); assert.equal(h.fetches[0].opts.referrerPolicy,"no-referrer");
  assert.equal(h.ws.url,"wss://broker.invalid/v1/viewer"); h.press("disconnect");
});

 test("bare URL opens local ID entry without config; damaged links and old embeds fail closed", async () => {
  const bare=await harness({fragment:"",config:{signalingUrl:""}});
  assert.equal(bare.state,"idle"); assert.equal(bare.nodes.workspace.dataset.detail,"deviceEntry");
  assert.match(bare.status.textContent,/设备 ID/); assert.equal(bare.nodes["device-form"].hidden,false);
  for (const id of ["join","enable-input","disconnect"]) bare.press(id); await tick();
  assert.deepEqual([bare.fetches.length,bare.sockets.length,bare.peers.length],[0,0,0]); assert.equal(bare.screen.dataset.input,"false"); assert.ok(bare.join.disabled&&bare.leave.disabled&&bare.toggle.disabled);
  const damaged=await harness({fragment:"#r=bad",config:{signalingUrl:""}}); assert.equal(damaged.reason,"invalid"); assert.match(damaged.status.textContent,/不完整/); assert.equal(damaged.fetches.length,0); assert.ok(damaged.join.disabled);
  const legacy=await harness({fragment:"",deviceForm:false}); assert.equal(legacy.state,"error"); assert.equal(legacy.reason,"noInvite");
  assert.match(legacy.status.textContent,/完整一次性邀请链接/); assert.equal(legacy.fetches.length + legacy.sockets.length,0);
 });

 test("one trusted click, first join proof only; no peer before explicit broker approval; offer after complete gathering", async () => {
  const h=await harness(); assert.equal(h.join.disabled,false); assert.equal(h.toggle.disabled,true); assert.equal(h.sockets.length+h.peers.length,0);
  h.press("join",{isTrusted:false}); h.doc.hidden=true; h.press("join"); h.doc.hidden=false; h.doc.focused=false; h.press("join"); await tick(); assert.equal(h.fetches.length+h.sockets.length,0);
  h.doc.focused=true; h.press("join"); h.press("join"); await until(()=>h.ws); assert.equal(h.state,"connecting"); assert.equal(h.sockets.length,1); assert.equal(h.ws.sent.length,0);
  h.ws.open(); const one=h.ws.sent[0]; assert.deepEqual(Object.keys(one).sort(),["proof","room","ticket","type"]);
  assert.equal(one.type,"join"); assert.equal(one.proof===mac("join",""),true); assert.equal(one.room===room && one.ticket===ticket,true);
  assert.equal(JSON.stringify(one).includes(secret),false); assert.equal(h.peers.length,0);
  h.ws.recv({type:"waiting"}); assert.equal(h.state,"waiting"); h.ws.recv({type:"pong"}); assert.equal(h.peers.length,0);
  h.ws.recv({type:"approved",iceServers:[]}); await until(()=>h.pc?.iceGatheringState==="gathering");
  assert.deepEqual(h.pc.config.iceServers,[]); assert.deepEqual(h.pc.receivers.map(r=>[r.kind,r.init.direction,r.codecs.map(c=>c.mimeType)]), [["video","recvonly",["video/H264"]]]);
  assert.deepEqual(h.pc.channels.map(d=>[d.label,d.config]), [["ogv-input-v1",{ordered:true}]]);
  await tick(); assert.equal(h.ws.sent.length,1); h.pc.complete(); await until(()=>h.ws.sent.length===2);
  const o=h.ws.sent[1]; assert.deepEqual(Object.keys(o).sort(),["mac","sdp","type"]); assert.equal(o.type,"offer");
  assert.equal(o.sdp===completeOffer && o.mac===mac("offer",completeOffer),true); assert.equal(JSON.stringify(o).includes(secret),false);
  h.press("disconnect"); h.press("join"); assert.equal(h.sockets.length,1); assert.equal(h.state,"closed"); uiScrubbed(h);
});

 test("foreign SDP is never used before HMAC verification; wrong roles/bytes/rooms/MAC encodings are terminal", async () => {
  for (const tag of [mac("offer",answer),mac("answer",answer,"A".repeat(22)),mac("answer",answer.replaceAll(CRLF,String.fromCharCode(10))),"A".repeat(42)+"B",""]) {
    const h=await harness(); await offer(h); h.ws.recv({type:"answer",sdp:answer,mac:tag});
    await until(()=>h.state==="error"); assert.equal(h.reason,"auth"); assert.equal(h.pc.applied.length,0);
    assert.equal(h.pc.connectionState,"closed"); assert.equal(h.screen.srcObject,null); assert.equal(h.dc.sent.length,0); uiScrubbed(h);
  }
});

 test("only a real frame callback + open ordered channel + connected PC can offer input; trusted arm is separate", async () => {
  const h=await harness(); await offer(h); h.ws.recv({type:"answer",sdp:answer,mac:mac("answer",answer)}); await until(()=>h.pc.applied.length); await tick();
  assert.equal(h.pc.applied[0].sdp===answer,true); assert.ok(h.screen.srcObject?.tracks.includes(h.pc.track));
  h.screen.videoWidth=1600; h.screen.videoHeight=900; h.screen.readyState=4; h.screen.fire("loadeddata"); h.screen.fire("playing");
  h.press("enable-input"); assert.equal(h.screen.dataset.ready,"false"); assert.equal(h.toggle.disabled,true);
  h.render(1600,900,0); assert.equal(h.screen.dataset.ready,"false"); h.render(); assert.equal(h.screen.dataset.ready,"true");
  assert.equal(h.state,"connected"); assert.equal(h.toggle.disabled,true); h.dc.open(); assert.equal(h.toggle.disabled,true); h.pc.connectICE();
  assert.equal(h.toggle.disabled,false); assert.equal(h.toggle.attrs["aria-pressed"],"false"); assert.equal(h.dc.sent.length,0);
  h.press("enable-input",{isTrusted:false}); assert.equal(h.dc.sent.length,0); h.press("enable-input");
  assert.deepEqual(h.dc.sent,[{type:"input-mode",enabled:true}]); assert.equal(h.doc.activeElement,h.screen);
  h.pc.track.muted=true; h.pc.track.onmute(); assert.equal(h.screen.dataset.ready,"false"); assert.equal(h.toggle.disabled,true); endsReleased(h);
  h.pc.track.muted=false; h.pc.track.onunmute(); assert.equal(h.screen.dataset.ready,"false"); h.render(); assert.equal(h.toggle.disabled,false);
  assert.equal(h.toggle.attrs["aria-pressed"],"false"); h.press("disconnect"); assert.equal(h.screen.dataset.ready,"false"); uiScrubbed(h);
});

 test("only physical trusted image events use the DC: bars, chording, hover coalescing, touch and release ordering", async () => {
  const h=await harness(); await accept(h); h.render(); h.screen.fire("keydown",{code:"KeyA"}); assert.equal(h.dc.sent.length,0); h.press("enable-input");
  h.screen.fire("pointerdown",ptr(100,44,1)); h.screen.fire("pointermove",ptr(110,90,1));
  h.screen.fire("pointerdown",{...ptr(110,90,1),isPrimary:false}); h.screen.fire("keydown",{code:"KeyZ",isTrusted:false});
  h.screen.fire("keydown",{code:"KeyZ",isComposing:true}); h.screen.fire("keyup",{code:"KeyZ"});
  h.win.fire("keydown",{code:"KeyZ"}); h.doc.fire("keydown",{code:"KeyZ"}); h.screen.fire("keydown",{code:"BrowserBack"}); assert.equal(h.dc.sent.length,1);
  h.screen.fire("pointerdown",ptr(100,90,1)); h.screen.fire("pointermove",ptr(180,135,3)); h.screen.fire("pointermove",ptr(200,180,2)); h.screen.fire("pointerup",ptr(260,181,0));
  assert.deepEqual(h.dc.sent.slice(1,5),[
    {type:"input",kind:"button",button:"left",down:true,x:32768,y:32768}, {type:"input",kind:"button",button:"right",down:true,x:65535,y:65535},
    {type:"input",kind:"button",button:"left",down:false,x:65535,y:65535}, {type:"input",kind:"button",button:"right",down:false,x:65535,y:65535}]);
  h.screen.fire("pointermove",ptr(100,90,0)); h.screen.fire("pointermove",ptr(20,45,0)); h.animate(); assert.deepEqual(h.dc.sent.at(-1),{type:"input",kind:"move",x:0,y:0});
  h.screen.fire("wheel",{clientX:100,clientY:90,deltaY:120,deltaMode:0}); assert.deepEqual(h.dc.sent.at(-1),{type:"input",kind:"wheel",x:32768,y:32768,delta:-120});
  h.screen.fire("keydown",{code:"KeyY"}); h.screen.fire("keydown",{code:"KeyY",repeat:true}); h.screen.fire("keyup",{code:"KeyY"});
  assert.deepEqual(h.dc.sent.slice(-2), [{type:"input",kind:"key",code:"KeyY",down:true},{type:"input",kind:"key",code:"KeyY",down:false}]);
  h.screen.fire("pointerdown",ptr(100,90,1,2,"touch")); assert.equal(h.dc.sent.at(-1).button,"left"); h.screen.fire("pointercancel",{pointerId:2}); endsReleased(h);
  const n=h.dc.sent.length; h.screen.fire("pointerup",ptr(100,90,0,2,"touch")); h.screen.fire("keydown",{code:"KeyN"}); assert.equal(h.dc.sent.length,n);
  assert.deepEqual(h.ws.sent.map(p=>p.type),["join","offer"]); h.press("disconnect");
});

 test("lost image/window focus, hidden, capture loss, Shift+Esc and explicit disarm each reset and require rearm", async () => {
  const h=await harness(); await accept(h); h.render();
  for (const release of [()=>h.leave.focus(),()=>h.win.fire("blur"),()=>{h.doc.hidden=true;h.doc.fire("visibilitychange");},
    ()=>{h.screen.fire("pointerdown",ptr(100,90,1));h.screen.fire("lostpointercapture",{pointerId:1});},
    ()=>h.screen.fire("keydown",{code:"Escape",shiftKey:true}),()=>h.press("enable-input")]) {
    h.doc.hidden=false; h.doc.fire("visibilitychange"); h.press("enable-input"); h.screen.fire("keydown",{code:"ShiftLeft"}); release(); endsReleased(h);
    assert.equal(h.dc.sent.some(m=>m.code==="Escape"),false); const n=h.dc.sent.length; h.screen.fire("keydown",{code:"KeyN"}); assert.equal(h.dc.sent.length,n);
  }
  h.press("enable-input"); h.screen.fire("keydown",{code:"ShiftLeft"}); h.win.fire("pagehide"); endsReleased(h);
  assert.equal(h.state,"closed"); assert.deepEqual(h.ws.sent.at(-1),{type:"end",reason:"closed"}); assert.equal(h.dc.readyState,"closed");
  assert.equal(h.pc.track.readyState,"ended"); assert.equal(h.screen.srcObject,null); assert.equal(h.timers.size,0); assert.equal(h.join.disabled,true);
});

 test("an open end confirmation independently vetoes arming and keyboard forwarding", async () => {
  const h = await harness({ endPrompt: true }); await accept(h); h.render();
  assert.equal(h.toggle.disabled, false);
  h.nodes["end-prompt"].hidden = false;
  // Before the button redraws, its independent live gate must already veto input.
  h.press("enable-input"); assert.deepEqual(h.dc.sent, []);
  h.doc.fire("visibilitychange"); assert.equal(h.toggle.disabled, true); h.press("enable-input");
  h.screen.focus(); h.screen.fire("keydown", { code: "KeyZ" });
  assert.deepEqual(h.dc.sent, []);
  h.nodes["end-prompt"].hidden = true; h.doc.fire("visibilitychange");
  assert.equal(h.toggle.disabled, false); assert.equal(h.toggle.attrs["aria-pressed"], "false");
  h.press("enable-input"); assert.deepEqual(h.dc.sent, [{ type: "input-mode", enabled: true }]);
  h.win.fire("pagehide"); endsReleased(h);
 });

 test("terminal state locks even the local touch preference, including nested cleanup after a failed reset", async () => {
  for (const route of ["invalid", "denied", "lost-reset"]) {
    const h = await harness(route === "invalid" ? { touchPreference: true, fragment: "#r=bad" } : { touchPreference: true });
    const preference = h.nodes["touch-mode"];
    if (route !== "invalid") {
      assert.equal(preference.disabled, false); h.press("touch-mode");
      assert.equal(preference.attrs["aria-pressed"], "true");
      if (route === "denied") { await join(h); h.ws.recv({ type: "end", reason: "denied" }); }
      else {
        await accept(h); h.render(); h.press("enable-input");
        assert.equal(h.toggle.attrs["aria-pressed"], "true");
        h.dc.send = () => { throw Error("fixture network closed"); }; h.press("enable-input");
      }
    }
    assert.ok(["closed", "error"].includes(h.state)); assert.equal(preference.disabled, true);
    const chosen = preference.attrs["aria-pressed"], sent = h.dc?.sent.length ?? 0;
    h.press("touch-mode"); h.doc.fire("visibilitychange"); h.win.fire("blur");
    assert.equal(preference.disabled, true); assert.equal(preference.attrs["aria-pressed"], chosen);
    assert.equal(h.dc?.sent.length ?? 0, sent);
  }
 });

 test("broker terminal reasons visible without reflecting arbitrary payloads; no reconnect; strict phases", async () => {
  for (const r of ["closed","denied","expired","busy","invalid"]) { const h=await harness(); await join(h); h.ws.recv({type:"end",reason:r});
    assert.equal(h.reason,r); assert.equal(h.state,r==="invalid"?"error":"closed"); assert.equal(h.ws.readyState,3); assert.equal(h.peers.length,0);
    assert.deepEqual(h.ws.sent.map(p=>p.type),["join"]); h.press("join"); assert.equal(h.sockets.length,1); uiScrubbed(h); }
  for (const p of [{type:"answer",sdp:answer,mac:mac("answer",answer)},{type:"end",reason:secret},{type:"waiting"},
    {type:"approved",iceServers:[{urls:["stun:remote.invalid:3478"]}]},{type:"approved",iceServers:[],target:"http://other.invalid"},"not json"]) {
    const h=await harness(); await join(h); h.ws.recv(p); await until(()=>h.state==="error"); assert.equal(h.reason,"protocol"); assert.equal(h.peers.length,0); uiScrubbed(h); }
  const h=await harness(); await offer(h); h.ws.recv({type:"approved",iceServers:[]}); await until(()=>h.state==="error"); assert.equal(h.peers.length,1);
});

 test("timeouts cover idle, opening, consent, gathering and active; late work cannot resurrect a round", async () => {
  const a=await harness(); assert.equal(a.expire(300000),true); assert.equal(a.reason,"expired"); assert.equal(a.sockets.length,0);
  const b=await harness(); b.press("join"); assert.equal(b.expire(15000),true); await tick(); assert.equal(b.reason,"timeout"); assert.equal(b.sockets.length,0);
  const c=await harness(); await join(c); assert.equal(c.expire(90000),true); assert.equal(c.reason,"timeout"); assert.equal(c.timers.size,0);
  const d=await harness(); await join(d); d.ws.recv({type:"approved",iceServers:[]}); await until(()=>d.pc.iceGatheringState==="gathering");
  assert.equal(d.expire(45000),true); d.pc.complete(); await tick(); assert.equal(d.ws.sent.some(p=>p.type==="offer"),false); assert.equal(d.reason,"timeout");
  const e=await harness(); await accept(e); e.render(); e.press("enable-input"); assert.equal(e.expire(1800000),true); endsReleased(e); assert.equal(e.reason,"timeout");
  const f=await harness(); await accept(f); f.render(); f.press("enable-input"); f.ws.fire("close",{reason:secret}); endsReleased(f); assert.equal(f.reason,"network"); uiScrubbed(f);
});

 test("no remote data messages or additional channel/video tracks; no missing codec fallback in supported browsers", async () => {
  for (const bad of [h=>h.dc.fire("message",{data:secret}), h=>h.pc.fire("datachannel",{channel:{close(){}}}),
    h=>h.pc.fire("track",{track:{kind:"audio"},transceiver:{}})]) {const h=await harness();await accept(h);h.render();h.press("enable-input");bad(h);
    assert.equal(h.reason,"protocol"); endsReleased(h); uiScrubbed(h); }
  const h=await harness({codecs:[{mimeType:"video/VP8"}]});await join(h);h.ws.recv({type:"approved",iceServers:[]});await until(()=>h.reason==="browser");
  assert.equal(h.pc.channels.length,0); assert.equal(h.pc.applied.length,0);
});
