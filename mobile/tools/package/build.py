"""Build the real controller debug APK with an official offline Gradle 8.13 supply, then verify it."""
import argparse
import json
import subprocess
import sys
import xml.etree.ElementTree as ET
import zipfile
from datetime import datetime, timezone
from pathlib import Path

from toolchain import AAR, GRADLE, OUT, PROJECT, Host, check_binding, contained, need, sha
from verify import host_flags, verify

GRADLE_ZIP_SHA256 = "20f1b1176237254a6fc204d8434196fa11a4cfb387567519c61556e8710aed78"


def source_inputs():
    files = [PROJECT / p for p in ("settings.gradle.kts", "build.gradle.kts", "gradle.properties", "app/build.gradle.kts")]
    sources = sorted(p for p in (PROJECT / "app/src/main").rglob("*") if p.is_file())
    for name in ("MainActivity.kt", "SessionScreen.kt"):
        need(any(p.name == name for p in sources), f"missing real controller Kotlin source: {name}")
    need(not (PROJECT / "local.properties").exists(), "unexpected local.properties: use the explicitly supplied SDK")
    return {p.relative_to(PROJECT).as_posix(): sha(p) for p in files + sources}


def run(a):
    # Do not touch caches, the keystore or the compiler for missing/stale input.
    check_binding(AAR, a.aar_sha256)
    sources = source_inputs()
    official = a.gradle_supply / "downloads" / f"gradle-{GRADLE}-bin.zip"
    need(official.is_file() and sha(official) == GRADLE_ZIP_SHA256, "official Gradle 8.13 distribution hash mismatch")
    host = Host(a.jdk, a.sdk)
    args = host.gradle_args(a.gradle_supply)
    release = (host.jdk / "release").read_text(encoding="utf-8")
    need('JAVA_VERSION="21.' in release and 'IMPLEMENTOR="JetBrains s.r.o."' in release, "use the approved JBR 21")
    host.scoped_debug_key()
    # Unique evidence directories: a failed rebuild cannot leave a success receipt for its attempt.
    run_id = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
    evidence = contained(OUT / "runs" / run_id, OUT.resolve())
    evidence.mkdir(parents=True, exist_ok=False)
    log = evidence / "assemble-offline.log"
    print(f"Offline :app:assembleDebug; log: {log}", flush=True)
    with log.open("wb") as f:
        proc = subprocess.run([str(x) for x in args], env=host.env, cwd=PROJECT, stdout=f, stderr=subprocess.STDOUT, check=False)
    if proc.returncode:
        with log.open("rb") as f:
            f.seek(max(0, log.stat().st_size - 3000))
            print(f.read().decode("utf-8", "replace"), file=sys.stderr)
        raise ValueError(f"Gradle exit {proc.returncode}; inspect {log}")
    need(sources == source_inputs(), "controller source changed while assembling; rebuild the frozen inputs")
    detail = verify(host, a.aar_sha256)
    need(sources == source_inputs(), "controller source changed during APK checks; rebuild the frozen inputs")
    detail.update(task=":app:assembleDebug", offline=True, gradle=GRADLE, gradle_zip_sha256=GRADLE_ZIP_SHA256,
                  agp="8.13.2", kotlin="2.3.21", jbr_version=next(s for s in release.splitlines() if s.startswith("JAVA_VERSION=")),
                  gradle_log_sha256=sha(log), android_source_inputs=sources)
    receipt = evidence / "verified-package.json"
    receipt.write_text(json.dumps(detail, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"M1_HOST_PACKAGE_STRUCTURE_AND_DEBUG_SIGNER_ONLY verified: {receipt}\nAPK SHA-256: {detail['apk_sha256']}")


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    host_flags(ap)
    ap.add_argument("--gradle-supply", type=Path, required=True, help="verified read-only M0a dist/m0a/gradle-supply directory")
    try:
        run(ap.parse_args())
    except (ValueError, OSError, zipfile.BadZipFile, subprocess.SubprocessError, ET.ParseError) as e:
        ap.exit(1, f"BUILD/PACKAGE GATE FAILED: {e}\n")
