// Diagnostic only: gather local host candidates without any peer, ICE server, or RTC connectivity checks.
// No candidate identities, addresses, SDP, ICE credentials or device details are returned.
import { createServer } from 'node:http';
import { once } from 'node:events';
import { launchPrivate, target } from './chromium.mjs';
import { check, waitFor } from './local-cdp.mjs';

export async function probe(policy) {
  const site=createServer((req,res)=>{ res.setHeader('Content-Security-Policy',"default-src 'none'"); res.end('<title>Loopback gather</title>'); });
  let browser,p; const listening=once(site,'listening'); site.listen(0,'127.0.0.1'); await listening;
  try {
    browser=await launchPrivate(policy); p=await target(browser);
    const url='http://127.0.0.1:'+site.address().port+'/'; await p.call('Page.navigate',{url});
    await waitFor(()=>p.evaluate(()=>document.title==='Loopback gather'),'loopback probe page');
    const summary=await p.evaluate(async()=>{
      const pc=new RTCPeerConnection({iceServers:[],iceCandidatePoolSize:0,bundlePolicy:'max-bundle'}); try {
        const video=pc.addTransceiver('video',{direction:'recvonly'});
        const h264=RTCRtpReceiver.getCapabilities('video').codecs.filter(c=>c.mimeType.toLowerCase()==='video/h264'); video.setCodecPreferences(h264);
        pc.createDataChannel('probe'); const complete=new Promise(resolve=>{ pc.onicegatheringstatechange=()=>{ if(pc.iceGatheringState==='complete') resolve(); }; });
        await pc.setLocalDescription(await pc.createOffer()); await complete;
        const rows=pc.localDescription.sdp.split(/\r?\n/); const h264PT=rows.map(l=>/^a=rtpmap:([0-9]+) H264\/90000/i.exec(l)?.[1]).filter(Boolean);
        const modes=rows.map(l=>/^a=fmtp:([0-9]+) (.*)/.exec(l)).filter(m=>m && h264PT.includes(m[1]) && /(?:^|;)packetization-mode=1(?:;|$)/.test(m[2]));
        const mode1Profiles=[...new Set(modes.map(m=>/(?:^|;)profile-level-id=([a-fA-F0-9]{6})(?:;|$)/.exec(m[2])?.[1]?.toLowerCase()).filter(Boolean))];
        const cs=rows.filter(l=>l.startsWith('a=candidate:')).map(l=>l.trim().split(/\s+/));
        const masks={session:[],video:[],application:[]};let part='session';const sections=[];
        for(const l of rows){if(l.startsWith('m=')){const cols=l.slice(2).split(' ');part=cols[0];if(part==='video'||part==='application') sections.push([part,cols[1]==='0'?'zero':'nonzero',cols[2]]);}
          const attr=/^a=([a-z][a-z0-9-]{0,35})(?:[:]|$)/.exec(l)?.[1];if(attr&&Object.hasOwn(masks,part)&&!masks[part].includes(attr))masks[part].push(attr);}
        const xr=rows.filter(l=>l.startsWith('a=rtcp-xr')).map(l=>l.slice('a=rtcp-xr'.length).replace(/^:/,''));
        const xrTokens=xr.map(v=>v===''?['empty']:v.split(/\s+/).map(t=>{const [k,val]=t.split('=');
          if(!['rcvr-rtt','loss-rle','dup-rle','pkt-rcpt-times','stat-summary','voip-metrics','post-repair-loss-rle'].includes(k))return 'other';
          if(k==='rcvr-rtt')return ['all','sender'].includes(val)?k+'='+val:k+'=other';return k; }));
        return {mode1Profiles,sections,attributeNames:masks,xrTokens,count:cs.length,loopback:cs.filter(c=>c[4]==='127.0.0.1'&&c[2].toLowerCase()==='udp').length,
          mdns:cs.filter(c=>c[4].endsWith('.local')).length,other:cs.filter(c=>c[4]!=='127.0.0.1'&&c[4]!=='::1'&&!c[4].endsWith('.local')).length};
      } finally { pc.close(); }
    });
    check(summary && typeof summary.count==='number','unreadable ICE candidate counts'); return {policy,chromiumMajor:browser.major,...summary};
  } finally { try { await p?.close(); } finally { try { await browser?.close(); } finally { await new Promise(done=>site.close(done)); } } }
}

import { pathToFileURL } from 'node:url';
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try { for (const policy of ['default','default_public_interface_only','default_public_and_private_interfaces']) process.stdout.write(JSON.stringify(await probe(policy))+'\n'); }
  catch { process.stderr.write('local ICE gather failed\n'); process.exitCode=1; }
}
