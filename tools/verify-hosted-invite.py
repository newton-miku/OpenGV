#!/usr/bin/env python3
"""Validate delivered files independently; never execute a downloaded program."""
import hashlib, json, re, struct, sys, zipfile
from pathlib import Path
from html.parser import HTMLParser

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "dist/hosted-invite"
WEB, SIG, HOST = "opengv-hosted-viewer.zip", "opengv-invitesignal-servers.zip", "opengv-hosted-windows-host.zip"
HOST_EXE = "OpenGV-WebInvite-Host-windows-amd64.exe"
EXES = {HOST_EXE:"pe", "ogv-invitesignal-windows-amd64.exe":"pe", "ogv-invitesignal-linux-amd64":"elf-x64", "ogv-invitesignal-linux-arm64":"elf-arm64"}
SITE = set(json.loads((ROOT / 'tools/hosted-invite-qa/viewer-assets.json').read_text(encoding='utf-8')))
SE = {"static.nginx.conf.example", "signal.nginx.conf.example", "opengv-invitesignal.service.example", "opengv-webinvite.example.json"}
DOCS = {"hosted-web-quickstart.md", "hosted-invite-wire.md"}

def require(cond, msg):
    if not cond: raise ValueError(msg)

def dig(b): return hashlib.sha256(b).hexdigest()

def pe(d, gui):
    require(d[:2]==b"MZ" and len(d)>256, "missing DOS signature")
    off=struct.unpack_from("<I",d,60)[0]
    require(d[off:off+4]==b"PE"+bytes(2), "missing PE signature")
    machine, n = struct.unpack_from("<HH",d,off+4)
    opt=off+24; require(machine==0x8664 and struct.unpack_from("<H",d,opt)[0]==0x20b,"not PE32+ x64")
    subsystem=struct.unpack_from("<H",d,opt+68)[0]
    require(subsystem==(2 if gui else 3),"incorrect GUI/console subsystem")
    start=opt+struct.unpack_from("<H",d,off+20)[0]
    sect=[struct.unpack_from("<IIII",d,start+i*40+8) for i in range(n)]
    def ptr(rva):
        for vlen,base,rlen,src in sect:
            if base<=rva<base+min(max(vlen,rlen),rlen): return src+rva-base
        raise ValueError("missing PE section for RVA")
    irva, isize=struct.unpack_from("<II",d,opt+120)
    require(irva and isize, "missing PE import directory")
    libs=[]; entry=ptr(irva)
    for i in range(512):
        desc=struct.unpack_from("<IIIII",d,entry+i*20)
        if not any(desc): break
        p=ptr(desc[3]); end=d.find(bytes(1),p,p+256); require(end>p,"invalid import name")
        libs.append(d[p:end].decode("ascii").lower())
    else: raise ValueError("oversized PE import table")
    require(libs and not any(any(word in n for word in ("libgcc_s", "libstdc++", "libwinpthread")) for n in libs),"unexpected external compiler runtime")
    return "PE32+ x64 " + ("GUI" if gui else "console") + ", " + str(len(libs)) + " import DLLs"

def hdr(d,typ,gui):
    if typ=="pe": return pe(d,gui)
    require(d[:7]==bytes([127])+b"ELF"+bytes([2,1,1]),"not little-endian ELF64")
    require(struct.unpack_from("<H",d,18)[0]==(0x3e if typ=="elf-x64" else 0xb7),"ELF CPU mismatch")
    return typ

def readzip(name):
    with zipfile.ZipFile(OUT/name) as z:
        ns=z.namelist(); require(z.testzip() is None and len(ns)==len(set(ns)),"CRC or duplicate: "+name)
        for obj in z.infolist():
            n=obj.filename; require(n and not n.startswith("/") and not any(p in ("", ".", "..") for p in n.split("/")) and chr(92) not in n,"unsafe path")
            require((obj.external_attr>>16)==(0o100755 if n in EXES else 0o100644),"file type/mode: "+n)
        return {n:z.read(n) for n in ns}

class SiteHTML(HTMLParser):
    def __init__(self): super().__init__(); self.scripts=[]; self.refs=[]; self.referrer=False
    def handle_starttag(self,tag,attrs):
        a=dict(attrs)
        if tag=="script": self.scripts.append(a.get("src"))
        if tag=="meta" and a.get("name")=="referrer": self.referrer=a.get("content")=="no-referrer"
        for key in ("href","src","action"):
            if key in a and a[key]: self.refs.append(a[key])

def main():
    expected={WEB,SIG,HOST,*EXES}; sums={}
    for line in (OUT/"SHA256SUMS.txt").read_text(encoding="ascii").splitlines():
        m=re.fullmatch(r"([a-f0-9]{64})  ([A-Za-z0-9_.-]+)",line)
        require(m and m[2] not in sums,"invalid checksum file"); sums[m[2]]=m[1]
    require(set(sums)==expected,"outer file list differs")
    for n,v in sums.items(): require(dig((OUT/n).read_bytes())==v,"outer mismatch: "+n)
    w,s,h=(readzip(n) for n in (WEB,SIG,HOST)); require(set(w)==SITE,"unexpected CDN assets")
    for n,d in w.items(): require(d==(ROOT/"web/hosted-invite"/n).read_bytes(),"CDN source mismatch: "+n)
    require(json.loads(w["config.json"])=={"signalingUrl":""},"default static release must not phone home")
    html=SiteHTML(); html.feed(w["index.html"].decode()); require(html.scripts==["./boot.js"] and html.referrer,"unexpected page bootstrap")
    require(all(not ref.startswith(("//", "http:", "https:")) for ref in html.refs),"unexpected external page dependency")
    hostextra={HOST_EXE,"opengv-webinvite.example.json","hosted-web-quickstart.md"}
    sigextra=(set(EXES)-{HOST_EXE})|{"examples/"+n for n in SE}|{"docs/"+n for n in DOCS}
    require({n for n in h if not n.startswith("licenses/")}==hostextra,"incorrect host package")
    require({n for n in s if not n.startswith("licenses/")}==sigextra,"incorrect broker package")
    for n in SE: require(s["examples/"+n]==(ROOT/"deploy/hosted-invite"/n).read_bytes(),"changed example: "+n)
    for n in DOCS: require(s["docs/"+n]==(ROOT/"docs"/n).read_bytes(),"changed guide: "+n)
    require(h["hosted-web-quickstart.md"]==s["docs/hosted-web-quickstart.md"] and h["opengv-webinvite.example.json"]==s["examples/opengv-webinvite.example.json"],"host sample or guide differs")
    for entries in (h,s):
        require("licenses/Go/LICENSE" in entries and "licenses/go-modules.txt" in entries,"missing notices")
        for line in entries["licenses/go-modules.txt"].decode().splitlines():
            m,v=line.split(); prefix="licenses/go-modules/"+m+"@"+v+"/"
            require(any(n.startswith(prefix) and "/" not in n[len(prefix):] for n in entries),"missing module notices: "+m)
    require("licenses/toolchain/gcc/COPYING.RUNTIME" in h and "licenses/toolchain/winpthreads/COPYING" in h,"missing host runtime notices")
    for n,typ in EXES.items():
        d=(h if n==HOST_EXE else s)[n]; require(dig(d)==sums[n],"embedded/disk mismatch: "+n)
        print("OK", n, hdr(d,typ,n==HOST_EXE), len(d), sums[n])
    for n,pack in ((WEB,w),(SIG,s),(HOST,h)): print("OK",n,len(pack),"files",sums[n])

if __name__=="__main__":
    try: main()
    except (ValueError, KeyError, OSError, zipfile.BadZipFile, struct.error) as e: sys.exit("verification: "+str(e))
