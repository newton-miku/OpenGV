#!/usr/bin/env python3
"""Offline OpenGV Web Invite preview: CDN only, WSS operators, and consenting Windows hosts."""
import argparse, hashlib, os, shutil, subprocess, tempfile, zipfile
from pathlib import Path
from hosted_viewer_assets import ASSETS

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "dist" / "hosted-invite"
SIGNALS = ("windows-amd64", "linux-amd64", "linux-arm64")
HOST = "OpenGV-WebInvite-Host-windows-amd64.exe"
WEBZIP = "opengv-hosted-viewer.zip"
SIGZIP = "opengv-invitesignal-servers.zip"
HOSTZIP = "opengv-hosted-windows-host.zip"
EXAMPLES = ROOT / "deploy" / "hosted-invite"
GUIDE = ROOT / "docs" / "hosted-web-quickstart.md"

def signalname(target):
    return "ogv-invitesignal-" + target + (".exe" if target.startswith("windows-") else "")

def envfor(target, native=False):
    system, arch = target.split("-")
    return {**os.environ, "GOOS":system, "GOARCH":arch, "CGO_ENABLED":"1" if native else "0",
            "GOPROXY":"off", "GOSUMDB":"off", "GOTOOLCHAIN":"local", "GOWORK":"off", "GOFLAGS":""}

def rungo(args, env):
    return subprocess.check_output(["go", *args], cwd=ROOT, env=env, text=True, encoding="utf-8").strip()

def sha(b):
    return hashlib.sha256(b).hexdigest()

def build_one(target, native, tmp):
    env = envfor(target, native)
    if native and rungo(["env", "GOHOSTOS", "GOHOSTARCH"], env).split() != ["windows", "amd64"]:
        raise SystemExit("Build the OpenGV Windows host on a Windows amd64 machine with MinGW-w64.")
    name, pkg = (HOST, "./cmd/opengv") if native else (signalname(target), "./cmd/ogv-invitesignal")
    ld = "-s -w" + (" -H=windowsgui -extldflags '-static -static-libgcc -static-libstdc++'" if native else "")
    dest = tmp / name
    subprocess.run(["go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-ldflags", ld,
                    "-o", str(dest), pkg], cwd=ROOT, env=env, check=True)
    data = dest.read_bytes()
    if len(data) < 65536: raise ValueError("invalid executable: " + name)
    os.replace(dest, OUT/name)
    print("built", name, len(data), sha(data), flush=True)

def put(files, name, src):
    if name in files or name.startswith("/") or ".." in Path(name).parts: raise ValueError("archive path " + name)
    files[name] = src if isinstance(src, bytes) else src.read_bytes()

def notices(pkg, env, native=False):
    files = {}
    goroot = Path(rungo(["env", "GOROOT"], env))
    put(files, "licenses/Go/LICENSE", goroot/"LICENSE")
    for extra in ("PATENTS",):
        if (goroot/extra).is_file(): put(files, "licenses/Go/" + extra, goroot/extra)
    fmt = "{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}"
    mods = sorted(set(rungo(["list", "-deps", "-mod=readonly", "-f", fmt, pkg], env).splitlines()))
    inventory = []
    for row in mods:
        if not row: continue
        name, ver, directory = row.split("|", 2)
        if not ver: continue
        d = Path(directory); prefix = "licenses/go-modules/" + name + "@" + ver + "/"
        found = False
        for f in sorted(d.iterdir()):
            if f.is_file() and (f.name.startswith(("LICENSE", "COPYING", "NOTICE")) or f.name in ("PATENTS", "COPYRIGHT")):
                put(files, prefix + f.name, f); found = True
        if not found: raise ValueError("missing third-party notice: " + name + "@" + ver)
        for rel in {"github.com/egoist/mygo":("internal/shader/LICENSE",),
                    "github.com/go-text/typesetting":("harfbuzz/LICENSE",)}.get(name, ()):
            put(files, prefix + rel, d/rel)
        inventory.append(name + " " + ver)
    put(files, "licenses/go-modules.txt", (chr(10).join(inventory)+chr(10)).encode())
    if native:
        for f in sorted((ROOT/"internal/account/adminassets/licenses").glob("*.txt")):
            put(files, "licenses/embedded/" + f.name, f)
        gcc = shutil.which(env.get("CC") or rungo(["env", "CC"], env))
        if not gcc: raise ValueError("MinGW CC not found")
        pool = Path(os.environ.get("OGV_MINGW_NOTICES", str(Path(gcc).resolve().parents[1]/"licenses")))
        for rel in ("gcc/COPYING", "gcc/COPYING.LIB", "gcc/COPYING.RUNTIME", "gcc/COPYING3", "gcc/COPYING3.LIB",
                    "mingw-w64/COPYING", "mingw-w64/COPYING.MinGW-w64.txt", "mingw-w64/COPYING.MinGW-w64-runtime.txt",
                    "mingw-w64/DISCLAIMER", "mingw-w64/DISCLAIMER.PD", "winpthreads/COPYING"):
            put(files, "licenses/toolchain/" + rel, pool/rel)
    return files

def archive(tmp, name, files, programs=(), destination=OUT):
    out = tmp / name
    with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as z:
        for path, data in sorted(files.items()):
            i = zipfile.ZipInfo(path, date_time=(2020,1,1,0,0,0)); i.create_system = 3
            i.external_attr = (0o100755 if path in programs else 0o100644) << 16
            i.compress_type = zipfile.ZIP_DEFLATED; z.writestr(i, data, compresslevel=6)
    with zipfile.ZipFile(out) as z:
        if z.testzip() or z.namelist()!=sorted(files) or any(z.read(n)!=b for n,b in files.items()):
            raise ValueError("archive verification failed: " + name)
    os.replace(out, destination/name)
    print("packed", name, (destination/name).stat().st_size, sha((destination/name).read_bytes()), flush=True)

def viewer_files():
    return {n:(ROOT/"web"/"hosted-invite"/n).read_bytes() for n in ASSETS}

def viewer_only(directory):
    dest = Path(directory).resolve()
    if dest == OUT.resolve() or (dest / "SHA256SUMS.txt").exists():
        raise SystemExit("Use a separate directory for a viewer-only build; --bundle updates a full release.")
    dest.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="ogv-cdn-", dir=dest) as d:
        tmp = Path(d)
        archive(tmp, WEBZIP, viewer_files(), destination=dest)
        sums = tmp / "SHA256SUMS-viewer.txt"
        sums.write_bytes((sha((dest/WEBZIP).read_bytes()) + "  " + WEBZIP + chr(10)).encode("ascii"))
        os.replace(sums, dest/sums.name)

def bundle(tmp):
    web = viewer_files()
    sig = notices("./cmd/ogv-invitesignal", envfor("linux-amd64")); names=[signalname(t) for t in SIGNALS]
    for n in names: put(sig,n,OUT/n)
    for sample in ("static.nginx.conf.example", "signal.nginx.conf.example", "opengv-invitesignal.service.example", "opengv-webinvite.example.json"):
        put(sig,"examples/"+sample,EXAMPLES/sample)
    for n in ("hosted-web-quickstart.md", "hosted-invite-wire.md"):
        put(sig,"docs/"+n,ROOT/"docs"/n)
    host = notices("./cmd/opengv",envfor("windows-amd64",True),True); put(host,HOST,OUT/HOST)
    put(host,"opengv-webinvite.example.json",EXAMPLES/"opengv-webinvite.example.json"); put(host,GUIDE.name,GUIDE)
    archive(tmp,WEBZIP,web); archive(tmp,SIGZIP,sig,names); archive(tmp,HOSTZIP,host,(HOST,))
    nlist = sorted([WEBZIP,SIGZIP,HOSTZIP,HOST,*names])
    receipts = tmp / "SHA256SUMS.txt"
    receipts.write_bytes("".join(sha((OUT/n).read_bytes())+"  "+n+chr(10) for n in nlist).encode("ascii"))
    os.replace(receipts,OUT/receipts.name)

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--signal",action="append",choices=SIGNALS,help="build selected independent broker (repeatable)")
    parser.add_argument("--host",action="store_true",help="build the OpenGV Windows desktop host for web invitations")
    parser.add_argument("--bundle",action="store_true",help="pack all existing builds and static artifacts")
    parser.add_argument("--viewer-out", metavar="DIR", help="pack only the CDN site into a separate directory; Python stdlib, no Go or Node")
    args=parser.parse_args()
    if args.viewer_out is not None:
        if not args.viewer_out.strip() or args.signal or args.host or args.bundle: parser.error("--viewer-out must be used alone with a directory")
        viewer_only(args.viewer_out); return
    all_=not (args.signal or args.host or args.bundle)
    OUT.mkdir(parents=True,exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="ogv-invite-build-",dir=OUT) as d:
        tmp=Path(d)
        for t in dict.fromkeys(SIGNALS if all_ else args.signal or ()): build_one(t,False,tmp)
        if all_ or args.host: build_one("windows-amd64",True,tmp)
        if all_ or args.bundle: bundle(tmp)

if __name__ == "__main__": main()
