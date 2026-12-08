"""Verify a local M1 debug APK/AAR; no device, no install, no test account and no network."""
import argparse
import json
import re
import subprocess
import tempfile
import zipfile
import xml.etree.ElementTree as ET
from pathlib import Path

from binding import ANDROID, API, check_binding_pair, members, read
from toolchain import AAR, APK, Host, check_binding, need, sha

PACKAGE = "org.opengv.controller"
ACTIVITY = PACKAGE + ".home.MainActivity"
SESSION = PACKAGE + ".session.SessionScreen"
PERMISSION = "android.permission.INTERNET"


def check_manifest(text):
    root = ET.fromstring(text)
    need(root.tag == "manifest" and root.get("package") == PACKAGE, "wrong application ID")
    sdks = root.findall("uses-sdk")
    need(len(sdks) == 1 and sdks[0].get(ANDROID + "minSdkVersion") == "29" and
         sdks[0].get(ANDROID + "targetSdkVersion") == "35", "min/target SDK must be 29/35")
    perms = [c.get(ANDROID + "name") for c in root if c.tag.startswith("uses-permission")]
    need(perms == [PERMISSION], f"unexpected permission declarations: {perms}")
    apps = root.findall("application")
    need(len(apps) == 1, "missing or ambiguous application")
    app = apps[0]
    expected = {"debuggable": "true", "allowBackup": "false", "fullBackupContent": "false",
                "usesCleartextTraffic": "false", "extractNativeLibs": "false"}
    for key, value in expected.items():
        need(app.get(ANDROID + key) == value, f"incorrect application attribute: {key}")
    need(app.get(ANDROID + "dataExtractionRules") and not app.get(ANDROID + "networkSecurityConfig"),
         "missing transfer exclusions or unexpected cleartext policy override")
    components = [c for c in app if c.tag in ("activity", "activity-alias", "service", "receiver", "provider")]
    need(len(components) == 1 and components[0].tag == "activity", "unexpected manifest components")
    activity = components[0]
    name = activity.get(ANDROID + "name", "")
    need((PACKAGE + name if name.startswith(".") else name) == ACTIVITY and
         activity.get(ANDROID + "exported") == "true", "wrong or unexported launch activity")
    filters = activity.findall("intent-filter")
    need(len(filters) == 1 and sorted((c.tag, c.get(ANDROID + "name", "")) for c in filters[0]) ==
         [("action", "android.intent.action.MAIN"), ("category", "android.intent.category.LAUNCHER")],
         "activity must expose only MAIN/LAUNCHER, not other/deep-link intents")
    return {"application_id": PACKAGE, "min_sdk": 29, "target_sdk": 35, "activity": ACTIVITY,
            "permissions": perms, "application_flags": expected}


def check_dex(apk, tmp, host):
    names = {n for n in members(apk) if re.fullmatch(r"classes[0-9]*\.dex", n)}
    order = ["classes.dex"] + [f"classes{i}.dex" for i in range(2, len(names) + 1)]
    need(names == set(order), "missing primary DEX or non-consecutive DEX numbering")
    required = {f"Lmobileapi/{cls};" for cls in API} | {"Lgo/Seq;"}
    required.update("L" + c.replace(".", "/") + ";" for c in (ACTIVITY, SESSION))
    defs = set()
    dest = tmp / "classes.dex"
    for name in order:
        dest.write_bytes(read(apk, name))
        dump = host.call(host.dexdump, "-l", "plain", dest)
        defs.update(re.findall(r"(?m)^\s*Class descriptor\s*:\s*'(L[^'\r\n]+;)'\s*$", dump))
    need(required <= defs, f"missing product or gomobile DEX class definitions: {sorted(required - defs)}")
    need(not any(c.startswith(("Lbridge/", "Lorg/opengv/harness/")) for c in defs), "M0a probe classes in APK")
    return sorted(required)


def verify(host, expected):
    aar_sha = check_binding(AAR, expected)
    need(APK.is_file(), f"missing debug APK: {APK}")
    apk_sha = sha(APK)
    # Match cmdline-tools/bin/apkanalyzer.bat; preserve the scoped JBR and avoid cmd.exe quoting.
    manifest = host.call(host.java, f"-Dcom.android.sdklib.toolsdir={host.analyzer.parent.parent}",
                         "-classpath", host.analyzer, "com.android.tools.apk.analyzer.ApkAnalyzerCli",
                         "manifest", "print", APK)
    details = check_manifest(manifest)
    badging = host.call(host.aapt, "dump", "badging", APK)
    need(re.search(r"(?m)^application-label:'OpenGV'\s*$", badging), "wrong application label")
    need(re.search(r"(?m)^launchable-activity: name='" + re.escape(ACTIVITY) + r"'", badging), "not launchable")
    host.call(host.zipalign, "-c", "-P", "16", "4", APK)
    with tempfile.TemporaryDirectory(prefix="verify-", dir=host.tmp) as folder, zipfile.ZipFile(AAR) as az, zipfile.ZipFile(APK) as pz:
        tmp = Path(folder)
        details.update(check_binding_pair(az, pz, tmp, host))
        details["dex_class_definitions"] = check_dex(pz, tmp, host)
    signed = host.call(host.java, "-jar", host.signer, "verify", "--verbose", "--print-certs", APK)
    certs = re.findall(r"(?im)^Signer #\d+ certificate SHA-256 digest:\s*([a-f0-9]{64})\s*$", signed)
    key_digest = host.debug_cert_sha256()
    need(len(certs) == 1 and certs[0].lower() == key_digest, "APK signer differs from scoped M1 debug keystore")
    schemes = re.findall(r"(?m)^Verified using (v[0-9.]+) scheme [^\r\n]*:\s*true\s*$", signed)
    need({"v2", "v3"}.intersection(schemes), "missing verified v2+ APK signature")
    need(aar_sha == sha(AAR) and apk_sha == sha(APK), "package changed during verification")
    return {"gate": "M1_HOST_PACKAGE_STRUCTURE_AND_DEBUG_SIGNER_ONLY", **details, "aar_sha256": aar_sha,
            "apk_sha256": apk_sha, "apk_bytes": APK.stat().st_size, "signer_sha256": key_digest,
            "verified_signature_schemes": schemes, "device_tested": False, "production_login_tested": False,
            "windows_host_tested": False, "runtime_media_input_tested": False, "release_signed": False}


def host_flags(ap):
    ap.add_argument("--sdk", type=Path, required=True, help="existing official SDK 35 plus NDK 28.2 and cmdline-tools/latest")
    ap.add_argument("--jdk", type=Path, required=True, help="approved Android Studio JBR 21 or equivalent JDK")
    ap.add_argument("--aar-sha256", required=True, help="expected digest from the actual gomobile producer")


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    host_flags(ap)
    a = ap.parse_args()
    try:
        check_binding(AAR, a.aar_sha256)
        print(json.dumps(verify(Host(a.jdk, a.sdk), a.aar_sha256), indent=2))
    except (ValueError, OSError, zipfile.BadZipFile, subprocess.SubprocessError, ET.ParseError) as e:
        ap.exit(1, f"PACKAGE GATE FAILED: {e}\n")
