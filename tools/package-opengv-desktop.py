#!/usr/bin/env python3
"""Package the already-built OpenGV Windows desktop client and its own dependency notices (offline)."""
from pathlib import Path
import argparse, hashlib, importlib.util, json, os, struct, tempfile, zipfile

ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "dist"
EXE = "OpenGV.exe"
ARCHIVE = "OpenGV-windows-amd64.zip"

def digest(data): return hashlib.sha256(data).hexdigest()

def desktop_profile(viewer, domain):
    import re
    from urllib.parse import urlsplit
    from hosted_viewer_assets import valid_host
    url = urlsplit(viewer)
    if (not valid_host(domain) or not valid_host(url.netloc)
            or viewer != "https://" + url.netloc + url.path
            or not re.fullmatch(r"[a-zA-Z0-9._~/-]*", url.path)):
        raise SystemExit("Set OGV_VIEWER_BASE and the selected OGV_WEB_[CDN_]SIGNAL_HOST")
    return json.dumps({"viewerBase": viewer, "hostSignal": "wss://" + domain + "/v1/host"}).encode()

def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--exe", type=Path, default=ROOT/"bin"/EXE, help="already-built Windows x64 OpenGV client")
    cli.add_argument("--out-dir", type=Path, default=DIST, help="write a new archive without replacing an existing release")
    cli.add_argument("--profile", choices=("free-cdn", "same-domain"), default="free-cdn", help="public endpoint profile included beside OpenGV.exe")
    opt = cli.parse_args()
    dest_dir = opt.out_dir.resolve(); dest_dir.mkdir(parents=True, exist_ok=True)
    spec = importlib.util.spec_from_file_location("host_tools", ROOT/"tools/build-hosted-invite.py")
    host = importlib.util.module_from_spec(spec); spec.loader.exec_module(host)
    program = opt.exe.resolve(); exe = program.read_bytes()
    if not exe.startswith(b"MZ") or len(exe) < 512: raise SystemExit("not an OpenGV Windows executable")
    p = struct.unpack_from("<I", exe, 60)[0]
    if exe[p:p+4] != b"PE\0\0" or struct.unpack_from("<H", exe, p+4)[0] != 0x8664 or struct.unpack_from("<H", exe, p+92)[0] != 2:
        raise SystemExit("expected Windows AMD64 GUI executable")
    env = host.envfor("windows-amd64", True)
    meta = host.rungo(["version", "-m", str(program)], env)
    if ("opengv/cmd/opengv" not in meta or "github.com/egoist/mygo" not in meta
            or "main.desktopProtocolRelease=1" not in meta or "main.accountServerURL=https://" not in meta):
        raise SystemExit("expected the public OpenGV desktop release; build with tools/build_public_preview.sh")
    files = host.notices("./cmd/opengv", env, native=True)
    host.put(files, EXE, exe)
    # Public deployment addresses only. The UI opens no service until its share action.
    viewer = os.environ.get("OGV_VIEWER_BASE", "")
    domains = {"free-cdn": os.environ.get("OGV_WEB_CDN_SIGNAL_HOST", ""),
               "same-domain": os.environ.get("OGV_WEB_SIGNAL_HOST", "")}
    for name, domain in domains.items():
        if not domain and name != opt.profile:
            continue
        raw = desktop_profile(viewer, domain)
        host.put(files, "profiles/" + name + ".json", raw)
        if name == opt.profile: host.put(files, "opengv-webinvite.json", raw)
    host.put(files, "网页协助.md", ROOT/"docs/desktop-oneclick-share.md")
    guide = (ROOT/"docs/simple-experience.md").read_text(encoding="utf-8").replace("../reports/simple-experience/", "screenshots/").replace("../reports/desktop-oneclick-share/", "screenshots/")
    host.put(files, "使用说明.md", guide.encode("utf-8"))
    for picture in ("start-assist.png", "basic-settings.png", "advanced-settings.png"):
        host.put(files, "screenshots/"+picture, ROOT/"reports/simple-experience"/picture)
    host.put(files, "SHA256SUMS.txt", "".join(digest(data)+"  "+name+chr(10) for name,data in sorted(files.items())).encode("utf-8"))
    with tempfile.TemporaryDirectory(prefix="opengv-desktop-",dir=dest_dir) as tmp:
        stage = Path(tmp); host.archive(stage, ARCHIVE, files, (EXE,), destination=stage)
        new = stage/ARCHIVE; dest = dest_dir/ARCHIVE
        with zipfile.ZipFile(new) as z:
            if z.testzip() or set(z.namelist()) != set(files) or len(z.namelist()) != len(files) or any(z.read(n) != data for n, data in files.items()) or not any("github.com/egoist/mygo" in n and n.endswith("/LICENSE") for n in z.namelist()):
                raise SystemExit("desktop package content or licence mismatch")
        if dest.exists():
            if digest(dest.read_bytes()) != digest(new.read_bytes()): raise SystemExit("existing desktop release differs; archive it before publishing a new one")
        else: os.link(new, dest)
    print("OK", ARCHIVE, len(files), dest.stat().st_size, digest(dest.read_bytes()))

if __name__ == "__main__": main()