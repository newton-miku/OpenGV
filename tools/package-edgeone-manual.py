"""Build a manual EdgeOne Pages upload from a verified OpenGV viewer archive."""
import argparse
import hashlib
import io
import json
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo
from hosted_viewer_assets import ASSETS, for_edgeone

ROOT = Path(__file__).resolve().parents[1]
WEB = 'web.opengv.ddxnb.cn'
VARIANTS = {'backend': (WEB, 'opengv.ddxnb.cn'), 'free-cdn': (WEB + '-free-cdn', 'ogv.hb.ddxnb.cn')}
LIMIT = 25_000_000  # Conservative decimal MB, including the single uploaded ZIP.

def sha(data):
    return hashlib.sha256(data).hexdigest()

def must(ok, message):
    if not ok:
        raise SystemExit(message)

def get_site(source, expected, signal):
    raw = source.read_bytes()
    must(sha(raw) == expected, 'source ZIP digest mismatch')
    with ZipFile(io.BytesIO(raw)) as z:
        must(set(z.namelist()) == set(ASSETS) and len(z.namelist()) == len(ASSETS), 'unexpected ZIP member list')
        data = {}
        for info in z.infolist():
            must(not info.is_dir() and 0 < info.file_size < LIMIT, 'invalid input member')
            data[info.filename] = z.read(info)
    headers = (ROOT / "deploy/hosted-invite/edgeone.json").read_text(encoding="utf-8")
    return for_edgeone(data, headers, signal)

def zip_bytes(data):
    buf = io.BytesIO()
    with ZipFile(buf, 'w') as archive:
        for name, content in sorted(data.items()):
            must(len(content) < LIMIT, 'static member exceeds 25 MB')
            zi = ZipInfo(name, date_time=(2020, 1, 1, 0, 0, 0))
            zi.create_system = 3
            zi.compress_type = ZIP_DEFLATED
            zi.external_attr = 0o100644 << 16
            archive.writestr(zi, content, compress_type=ZIP_DEFLATED, compresslevel=9)
    blob = buf.getvalue()
    must(len(blob) < LIMIT, 'final archive exceeds 25 MB')
    with ZipFile(io.BytesIO(blob)) as z:
        must(z.testzip() is None and len(z.namelist()) == len(data) and set(z.namelist()) == set(data), 'final ZIP verification failed')
        must(all(z.read(n) == v for n,v in data.items()), 'final ZIP member mismatch')
    return blob

def publish_local(output, tag, data, blob):
    directory = output / tag
    zip_path = output / ('OpenGV-' + tag + '.zip')
    must(not directory.is_symlink() and not zip_path.is_symlink(), 'refusing linked output')
    if directory.exists():
        must(directory.is_dir() and {p.name for p in directory.iterdir()} == set(data), 'existing upload directory differs')
        must(all((directory/n).is_file() and not (directory/n).is_symlink() and (directory/n).read_bytes()==v for n,v in data.items()), 'existing member differs')
    if zip_path.exists():
        must(zip_path.is_file() and zip_path.read_bytes() == blob, 'existing archive differs; not overwriting')
    if not directory.exists():
        directory.mkdir(parents=True, exist_ok=False)
        for n,v in sorted(data.items()):
            with (directory/n).open('xb') as f:
                f.write(v)
    if not zip_path.exists():
        with zip_path.open('xb') as f:
            f.write(blob)
    must(zip_path.read_bytes()==blob and all((directory/n).read_bytes()==v for n,v in data.items()), 'on-disk verification failed')
    return zip_path

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--source', type=Path, default=ROOT/'dist'/'hosted-invite'/'opengv-hosted-viewer.zip')
    p.add_argument('--expected-sha256', required=True)
    p.add_argument('--output', type=Path, default=ROOT/'dist'/'edgeone')
    p.add_argument('--variant', choices=VARIANTS, required=True)
    args = p.parse_args()
    name, signal = VARIANTS[args.variant]
    data = get_site(args.source, args.expected_sha256, signal)
    blob = zip_bytes(data)
    largest = max(data, key=lambda n: len(data[n]))
    disk = publish_local(args.output.resolve(), name, data, blob)
    print(json.dumps({'name': disk.name, 'bytes': len(blob), 'sha256': sha(blob), 'files': len(data), 'largest': largest, 'largestBytes': len(data[largest]), 'signal': signal, 'uploaded': False}, separators=(',', ':')))

if __name__ == '__main__':
    main()