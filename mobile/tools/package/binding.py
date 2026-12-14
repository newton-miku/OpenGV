"""Static validation of the real controller binding (not a JNI load/runtime test)."""
import hashlib
import re
import struct
import zipfile
import xml.etree.ElementTree as ET

from toolchain import need

S = "Ljava/lang/String;"
API = {
    "Mobileapi": {"newClient": f"({S})Lmobileapi/Client;", "revokeSaved": f"({S * 2})V"},
    "Client": {"login": f"({S * 4}){S}", "restore": f"({S})V", "devices": f"(){S}", "logout": "()V",
               "close": "()V", "connect": f"({S * 3})J", "disconnect": "(J)V", "status": f"(J){S}",
               "nextFrame": "(J)Lmobileapi/Frame;", "rejectFrame": "(JJJ)Z", "submitted": "(JJJ)Z", "rendered": "(JJJ)Z",
               "setInput": "(JJZ)Z", "input": f"(JJ{S}JJ)Z", "switchDisplay": "(JJJ)Z"},
    "Frame": {"epoch": "()J", "timeUs": "()J", "width": "()J", "height": "()J", "key": "()Z",
              "data": "()[B", "sps": "()[B", "pps": "()[B"},
}
NATIVE = "arm64-v8a/libgojni.so"
ANDROID = "{http://schemas.android.com/apk/res/android}"


def members(z):
    names = z.namelist()
    need(len(names) == len(set(names)), "duplicate ZIP member")
    return set(names)


def read(z, member):
    need(member in z.namelist(), f"missing ZIP member: {member}")
    need(0 < z.getinfo(member).file_size <= 128 << 20, f"empty or oversized ZIP member: {member}")
    return z.read(member)


def check_java(jar, host):
    with zipfile.ZipFile(jar) as z:
        names = members(z)
        need("go/Seq.class" in names, "missing gomobile runtime")
        for cls in API:
            need(f"mobileapi/{cls}.class" in names, f"missing generated class: mobileapi.{cls}")
    for cls, required in API.items():
        text = host.call(host.javap, "-public", "-s", "-classpath", jar, f"mobileapi.{cls}")
        pattern = (r"(?m)^\s*public (static )?native [\w.$\[\]]+ (\w+)\([^\r\n]*\)"
                   r"(?: throws [^\r\n;]+)?;\s*descriptor:\s*(\S+)")
        found = {(name, desc) for static, name, desc in re.findall(pattern, text)
                 if bool(static) == (cls == "Mobileapi")}
        missing = set(required.items()) - found
        need(not missing, f"missing native Java ABI on mobileapi.{cls}: {sorted(missing)}")


def check_elf(data):
    need(len(data) >= 64 and data[:7] == b"\x7fELF\x02\x01\x01", "not a little-endian ELF64")
    need(struct.unpack_from("<HHI", data, 16) == (3, 183, 1), "not an AArch64 ELF shared object")
    offset = struct.unpack_from("<Q", data, 32)[0]
    hsize, width, count = struct.unpack_from("<HHH", data, 52)
    need(hsize == 64 and width == 56 and count and offset + width * count <= len(data), "invalid ELF headers")
    alignments = []
    for i in range(count):
        typ, _, off, va, _, size, mem, align = struct.unpack_from("<II6Q", data, offset + i * width)
        need(typ != 3, "PT_INTERP is not a JNI library")
        if typ == 1:
            need(off + size <= len(data) and mem >= size, "invalid PT_LOAD bounds")
            need(align >= 16384 and not (align & (align - 1)) and (va - off) % align == 0,
                 "JNI ELF PT_LOAD is not 16 KiB page-compatible")
            alignments.append(align)
    need(alignments, "JNI ELF missing PT_LOAD segments")
    return alignments


def check_binding_pair(aar, apk, tmp, host):
    for z, prefix in ((aar, "jni/"), (apk, "lib/")):
        names = members(z)
        need({p for p in names if p.lower().endswith(".so")} == {prefix + NATIVE}, "unexpected JNI library/ABI")
    root = ET.fromstring(read(aar, "AndroidManifest.xml"))
    sdks = root.findall("uses-sdk")
    need(root.tag == "manifest" and len(sdks) == 1 and sdks[0].get(ANDROID + "minSdkVersion") == "29",
         "real AAR must target API >=29 (minSdk 29)")
    jar = tmp / "binding.jar"
    jar.write_bytes(read(aar, "classes.jar"))
    check_java(jar, host)
    data = read(aar, "jni/" + NATIVE)
    packed = apk.getinfo("lib/" + NATIVE)
    need(packed.compress_type == zipfile.ZIP_STORED, "JNI must be stored uncompressed for direct load")
    need(read(apk, packed.filename) == data, "JNI binary changed between producer AAR and APK")
    alignments = check_elf(data)
    lib = tmp / "libgojni.so"
    lib.write_bytes(data)
    dyn = host.call(host.readelf, "--wide", "--dynamic", "--dyn-syms", lib)
    need(re.search(r"\(NEEDED\).*\[libc\.so\]", dyn), "JNI missing Android libc.so dependency")
    exports = {f[7] for line in dyn.splitlines() if len(f := line.split()) >= 8
               and f[3:6] == ["FUNC", "GLOBAL", "DEFAULT"] and f[6] != "UND"}
    required = {f"Java_mobileapi_{cls}_{name}" for cls in API for name in API[cls]}
    need(required <= exports, f"missing exported native bindings: {sorted(required - exports)}")
    return {"jni_sha256": hashlib.sha256(data).hexdigest(), "jni_bytes": len(data), "abi": "arm64-v8a",
            "load_alignment_bytes": alignments, "native_methods_verified": sum(map(len, API.values()))}
