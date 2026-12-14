"""Validate an actual gomobile AAR (not an APK or runtime/device test)."""
import hashlib
import json
import re
import struct
import subprocess
import sys
import xml.etree.ElementTree as ET
import zipfile
from pathlib import Path

STRING = "Ljava/lang/String;"
TYPE = "Lmobileapi/"
EXPECTED = {
    "Mobileapi": {"newLANClient": f"(){TYPE}Client;", "newClient": f"({STRING}){TYPE}Client;", "revokeSaved": f"({STRING}{STRING})V"},
    "Client": {
        "connectLAN": f"({STRING * 3}Z)J", "requestQuality": "(JJJJJ)Z",
        "audioStatus": f"(J){STRING}", "setAudio": "(JJZ)Z", "setAudioMuted": "(JJZ)Z",
        "nextAudioPCM": "(J)[B", "nextClipboard": f"(J){STRING}", "clipboardStatus": f"(J){STRING}",
        "sendClipboard": f"(JJ{STRING})Z", "sendText": f"(JJ{STRING})Z", "setClipboardSync": "(JJZ)Z",
        "login": f"({STRING * 4}){STRING}", "restore": f"({STRING})V",
        "devices": f"(){STRING}", "logout": "()V", "close": "()V",
        "connect": f"({STRING * 3})J", "disconnect": "(J)V", "status": f"(J){STRING}",
        "nextFrame": f"(J){TYPE}Frame;", "rejectFrame": "(JJJ)Z", "submitted": "(JJJ)Z", "rendered": "(JJJ)Z",
        "setInput": "(JJZ)Z", "input": f"(JJ{STRING}JJ)Z", "switchDisplay": "(JJJ)Z",
    },
    "Frame": {"epoch": "()J", "timeUs": "()J", "width": "()J", "height": "()J",
              "key": "()Z", "data": "()[B", "sps": "()[B", "pps": "()[B"},
}
THROWS = {"newLANClient", "connectLAN", "newClient", "revokeSaved", "login", "restore", "devices", "logout", "connect"}
SO = "jni/arm64-v8a/libgojni.so"

def require(condition, message):
    if not condition:
        raise ValueError(message)

def call(*args, cwd=None):
    return subprocess.run(args, cwd=cwd, check=True, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, text=True, encoding="utf-8", errors="replace").stdout

def native(elf, so, readelf):
    require(elf[:6] == b"\x7fELF\x02\x01" and struct.unpack_from("<HH", elf, 16) == (3, 183),
            "expected little-endian ET_DYN ELF64/AArch64")
    phoff = struct.unpack_from("<Q", elf, 32)[0]
    entsize, count = struct.unpack_from("<HH", elf, 54)
    require(entsize == 56 and 0 < count and phoff + entsize * count <= len(elf), "bad ELF program headers")
    load = []
    for idx in range(count):
        ptype, flags, offset, vaddr, paddr, filesz, memsz, align = struct.unpack_from("<II6Q", elf, phoff + idx * entsize)
        if ptype == 1:
            require(align >= 16384 and align & (align - 1) == 0 and offset % 16384 == vaddr % 16384,
                    f"invalid 16KiB PT_LOAD alignment: {align}, {offset}, {vaddr}")
            require(filesz <= memsz and offset + filesz <= len(elf), "invalid PT_LOAD bounds")
            load.append(align)
    require(load, "ELF has no load segment")
    dynamic = call(readelf, "--dynamic", so)
    require("[libc.so]" in dynamic, "JNI does not link Android libc")
    sym = call(readelf, "--wide", "--dyn-syms", so)
    defined, undefined = set(), set()
    for line in sym.splitlines():
        fields = line.split()
        if len(fields) >= 8 and fields[0].rstrip(":").isdigit() and fields[3] == "FUNC":
            name = fields[7].split("@")[0]
            (undefined if fields[6] == "UND" else defined).add(name)
    symbols = {f"Java_mobileapi_{owner}_{method}" for owner, methods in EXPECTED.items() for method in methods}
    require(symbols <= defined, "missing public JNI exports: " + str(sorted(symbols - defined)))
    imports = {"getifaddrs", "freeifaddrs", "if_nametoindex"}
    require(imports <= undefined, "Android network adapter not linked: " + str(sorted(imports - undefined)))
    notes = call(readelf, "--notes", so)
    match = re.search(r"NT_ANDROID_TYPE_IDENT\s+description data: ([0-9a-fA-F ]+)", notes)
    require(match, "missing NDK Android identification note")
    note = bytes.fromhex(match[1])
    require(len(note) == 132, "unexpected NDK note length")
    api, release, build = struct.unpack("<I64s64s", note)
    ndk = (api, release.rstrip(b"\0").decode(), build.rstrip(b"\0").decode())
    require(ndk == (29, "r28c", "13676358"), f"unexpected NDK/API: {ndk}")
    gometa = call("go", "version", "-m", so).replace(chr(92), "/")
    require(all(k in gometa for k in ("GOOS=android", "GOARCH=arm64", "CGO_ENABLED=1",
            "github.com/pion/webrtc/v4", "github.com/pion/ice/v4", "github.com/pion/transport/v5",
            "github.com/wlynxg/anet", "mobile/androidnet")), "missing product Go build metadata")
    return {"abi": "arm64-v8a", "format": "ELF64 little-endian AArch64 ET_DYN", "build_api": api,
            "ndk": list(ndk[1:]), "load_alignments": load, "bionic": sorted(imports),
            "jni_exports": sorted(symbols), "jni_sha256": hashlib.sha256(elf).hexdigest()}

def bindings(jar, javap):
    report = {}
    for owner, methods in EXPECTED.items():
        name = f"mobileapi.{owner}"
        out = call(javap, "-public", "-s", "-classpath", jar, name)
        expected = {(method, desc, owner == "Mobileapi", method in THROWS) for method, desc in methods.items()}
        found = {(method, desc, bool(static), bool(throws)) for static, method, throws, desc in re.findall(
            r"(?m)^\s*public (static )?native [\w.$\[\]]+ (\w+)\([^\r\n]*?\)( throws java\.lang\.Exception)?;\s*descriptor:\s*(\S+)", out)}
        require(found == expected, f"unexpected public native ABI on {name}; missing={expected-found}, extra={found-expected}")
        report[name] = {k: {"descriptor": v, "static": owner == "Mobileapi", "throws": k in THROWS} for k, v in sorted(methods.items())}
    return report

def inspect_aar(aar, javap, readelf, checks):
    with zipfile.ZipFile(aar) as archive:
        entries = archive.namelist()
        require(len(set(entries)) == len(entries) and archive.testzip() is None, "invalid/duplicate AAR members")
        require([n for n in entries if n.endswith(".so")] == [SO], "expected one arm64-v8a JNI library")
        doc = ET.fromstring(archive.read("AndroidManifest.xml"))
        sdk = doc.find("uses-sdk")
        require(doc.get("package") == "go.mobileapi.gojni" and sdk is not None and
                sdk.get("{http://schemas.android.com/apk/res/android}minSdkVersion") == "29", "unexpected AAR manifest")
        elf, classes = archive.read(SO), archive.read("classes.jar")
    # Extract only the two named members with the JDK archiver. Never import or execute the target JNI.
    view = checks / aar.stem
    view.mkdir(exist_ok=False)
    call(javap.with_name("jar.exe"), "xf", aar.resolve(), "classes.jar", SO, cwd=view)
    jar, so = view / "classes.jar", view / SO
    require(classes == jar.read_bytes() and elf == so.read_bytes(), "viewer/extracted archive member mismatch")
    with zipfile.ZipFile(jar) as archive:
        classes_set = {n for n in archive.namelist() if n.startswith("mobileapi/") and n.endswith(".class")}
        require(classes_set == {f"mobileapi/{owner}.class" for owner in EXPECTED}, f"unexpected product classes: {classes_set}")
    return {"claim": "host archive validation only", "manifest_package": doc.get("package"), "min_sdk": 29,
            "class_abi": bindings(jar, javap), "class_jar_sha256": hashlib.sha256(classes).hexdigest(),
            "native": native(elf, so, readelf)}

if __name__ == "__main__":
    result = inspect_aar(*map(Path, sys.argv[1:]))
    print(json.dumps(result, indent=2, sort_keys=True))
