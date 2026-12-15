#!/usr/bin/env python3
"""Build or verify a local, offline OpenGV Web Controller bundle."""

import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile


ROOT = Path(__file__).resolve().parents[1]
DEFAULT_OUT = ROOT / "dist" / "webcontroller-042"
ARCHIVE = "OpenGV-WebController-0.4.2.zip"
ZIP_SUMS = "SHA256SUMS-webcontroller.txt"
BIN_SUMS = "SHA256SUMS-binaries.txt"
DOCS = ("docs/web-controller.md", "docs/webcontroller-notices.txt")
TARGETS = {
    f"ogv-webcontroller-{system}-{arch}" + (".exe" if system == "windows" else ""): (system, arch)
    for system in ("windows", "linux", "darwin")
    for arch in ("amd64", "arm64")
}


def checksum(name, data):
    return f"{hashlib.sha256(data).hexdigest()}  {name}\n".encode("ascii")


def check_target(name, data):
    """Check the executable header, never run a binary from the archive."""
    system, arch = TARGETS[name]
    x64 = arch == "amd64"
    if system == "windows":  # PE32+
        pe = int.from_bytes(data[0x3C:0x40], "little")
        machine = int.from_bytes(data[pe + 4:pe + 6], "little")
        valid = (data[:2] == b"MZ" and data[pe:pe + 4] == b"PE\0\0"
                 and machine == (0x8664 if x64 else 0xAA64)
                 and data[pe + 24:pe + 26] == b"\x0b\x02")
    elif system == "linux":  # ELF64, little-endian
        machine = int.from_bytes(data[18:20], "little")
        valid = data[:6] == b"\x7fELF\x02\x01" and machine == (62 if x64 else 183)
    else:  # 64-bit Mach-O, little-endian
        cpu = int.from_bytes(data[4:8], "little")
        valid = data[:4] == b"\xcf\xfa\xed\xfe" and cpu == (0x01000007 if x64 else 0x0100000C)
    if not valid:
        raise ValueError(f"{name}: expected {system}/{arch} executable")


def add_file(archive, name, data):
    # Fixed ZIP timestamps and Unix permissions even when built on Windows.
    info = zipfile.ZipInfo(name)
    info.create_system = 3
    info.external_attr = (0o100755 if name in TARGETS else 0o100644) << 16
    archive.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED)


def bundle(out):
    out.mkdir(parents=True, exist_ok=False)
    env = dict(os.environ, CGO_ENABLED="0", GOENV="off", GOFLAGS="", GOWORK="off",
               GOTOOLCHAIN="local", GOPROXY="off", GONOPROXY="none", GOAUTH="off")
    with tempfile.TemporaryDirectory(dir=out) as tmp:
        for name, (system, arch) in TARGETS.items():
            print(f"Building {system}/{arch}", flush=True)
            subprocess.run(
                ["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                 "-ldflags=-s -w", "-o", str(Path(tmp) / name), "./cmd/ogv-webcontroller"],
                cwd=ROOT, env=dict(env, GOOS=system, GOARCH=arch), check=True,
            )

        with zipfile.ZipFile(out / ARCHIVE, "x") as archive:
            sums = []
            for name in TARGETS:
                data = (Path(tmp) / name).read_bytes()
                sums.append(checksum(name, data))
                add_file(archive, name, data)
            for name in DOCS:
                add_file(archive, name, (ROOT / name).read_bytes())
            add_file(archive, BIN_SUMS, b"".join(sums))

    with (out / ZIP_SUMS).open("xb") as f:
        f.write(checksum(ARCHIVE, (out / ARCHIVE).read_bytes()))


def verify(out):
    path = out / ARCHIVE
    if (out / ZIP_SUMS).read_bytes() != checksum(ARCHIVE, path.read_bytes()):
        raise ValueError(f"{ARCHIVE}: SHA-256 mismatch")
    with zipfile.ZipFile(path) as archive:
        if sorted(archive.namelist()) != sorted([*TARGETS, *DOCS, BIN_SUMS]):
            raise ValueError("missing, duplicate or unexpected ZIP entries")
        for name in DOCS:
            if not archive.read(name):
                raise ValueError(f"empty document: {name}")
        sums = []
        for name in TARGETS:
            data = archive.read(name)
            check_target(name, data)
            sums.append(checksum(name, data))
        if archive.read(BIN_SUMS) != b"".join(sums):
            raise ValueError(f"{BIN_SUMS}: SHA-256 mismatch")
    print(f"Verified ZIP, contents and {len(TARGETS)} binary hashes/architectures: {path}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--bundle", action="store_true", help="build and verify in a new directory")
    action.add_argument("--verify", action="store_true", help="verify an existing bundle without extracting it")
    parser.add_argument("--out", type=Path, default=DEFAULT_OUT, help="bundle directory (default: dist/webcontroller-042)")
    args = parser.parse_args()
    out = args.out.absolute()
    try:
        if args.bundle:
            bundle(out)
        verify(out)
    except (OSError, ValueError, subprocess.CalledProcessError, zipfile.BadZipFile) as exc:
        parser.exit(1, f"error: {exc}\n")


if __name__ == "__main__":
    main()
