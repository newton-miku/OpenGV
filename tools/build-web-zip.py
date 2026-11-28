"""Build the two EdgeOne Makers upload ZIPs for the hosted web viewer.

Usage: python tools/build-web-zip.py

Packs allowlisted viewer assets plus
deploy/hosted-invite/edgeone.json and a generated config.json into
dist/edgeone/. Entries use a fixed timestamp so rebuilding is reproducible.
"""
import hashlib
import os
import pathlib
import tempfile
import zipfile
from hosted_viewer_assets import ASSETS, for_edgeone

ROOT = pathlib.Path(__file__).resolve().parent.parent
SRC = ROOT / "web" / "hosted-invite"
OUT = ROOT / "dist" / "edgeone"
VARIANTS = {
    "OpenGV-web.opengv.ddxnb.cn-free-cdn.zip": "ogv.hb.ddxnb.cn",
    "OpenGV-web.opengv.ddxnb.cn.zip": "opengv.ddxnb.cn",
}
STAMP = (2026, 1, 1, 0, 0, 0)


def entry(z, name, data):
    info = zipfile.ZipInfo(name, STAMP)
    info.compress_type = zipfile.ZIP_DEFLATED
    info.external_attr = 0o644 << 16
    z.writestr(info, data)


def main():
    source = {name: (SRC / name).read_bytes() for name in ASSETS}
    headers = (ROOT / "deploy" / "hosted-invite" / "edgeone.json").read_text(encoding="utf-8")
    OUT.mkdir(parents=True, exist_ok=True)
    for name, signal in VARIANTS.items():
        files = for_edgeone(source, headers, signal)
        path = OUT / name
        with tempfile.TemporaryDirectory(prefix="opengv-viewer-", dir=OUT) as tmp:
            stage = pathlib.Path(tmp) / name
            with zipfile.ZipFile(stage, "w") as z:
                for fname, data in sorted(files.items()):
                    entry(z, fname, data)
            with zipfile.ZipFile(stage) as z:
                if z.testzip() or z.namelist() != sorted(files) or any(z.read(n) != data for n, data in files.items()):
                    raise ValueError("archive verification failed: " + name)
            os.replace(stage, path)
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        print(f"{name}\t{path.stat().st_size}\t{digest}")


if __name__ == "__main__":
    main()