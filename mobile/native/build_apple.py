"""Build a preview XCFramework on a Mac with full Xcode, never in the source tree."""
from pathlib import Path
import os
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "dist" / "OpenGVViewer.xcframework"


def build(directory, platform, sdk, architectures):
    directory.mkdir()
    headers = directory / "Headers"
    headers.mkdir()
    compiler = subprocess.check_output(["xcrun", "--sdk", sdk, "--find", "clang"], text=True).strip()
    sysroot = subprocess.check_output(["xcrun", "--sdk", sdk, "--show-sdk-path"], text=True).strip()
    libraries = []
    for arch in architectures:
        target = {"macosx": "macos12.0", "iphoneos": "ios15.0",
                  "iphonesimulator": "ios15.0-simulator"}[sdk]
        flags = f'-target {arch}-apple-{target} -isysroot "{sysroot}"'
        env = dict(os.environ, GOOS=platform, GOARCH={"x86_64": "amd64"}.get(arch, arch),
                   CGO_ENABLED="1", CC=f'"{compiler}"', CGO_CFLAGS=flags, CGO_LDFLAGS=flags)
        library = directory / (arch + ".a")
        subprocess.run(["go", "build", "-tags", "ogvnative", "-buildmode=c-archive",
                        "-trimpath", "-o", library, "./mobile/native"], cwd=ROOT, env=env, check=True)
        libraries.append(library)
        header = library.with_suffix(".h").read_bytes()
        (headers / "OGVViewer.h").write_bytes(header)
    (headers / "module.modulemap").write_text('module OGVViewer { header "OGVViewer.h" export * }\n')
    combined = directory / "libOGVViewer.a"
    subprocess.run(["xcrun", "lipo", "-create", *libraries, "-output", combined], check=True)
    return ["-library", combined, "-headers", headers]


def main():
    if OUT.exists():
        raise SystemExit(f"Move the previous framework before building: {OUT}")
    OUT.parent.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp:
        args = []
        for sdk, platform, archs in [("macosx", "darwin", ["arm64", "x86_64"]),
                                      ("iphoneos", "ios", ["arm64"]),
                                      ("iphonesimulator", "ios", ["arm64", "x86_64"])]:
            args.extend(build(Path(tmp) / sdk, platform, sdk, archs))
        subprocess.run(["xcodebuild", "-create-xcframework", *args, "-output", OUT], check=True)


if __name__ == "__main__":
    main()
