"""Pinned local M1 toolchain. The official Gradle dependency supply is an input, never a user home."""
from __future__ import annotations

import hashlib
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
PROJECT = ROOT / "mobile/android"
AAR = PROJECT / "app/libs/mobileapi.aar"
APK = PROJECT / "app/build/outputs/apk/debug/app-debug.apk"
OUT = ROOT / "dist/m1/package"
STATE = OUT / "state"
KEYSTORE = STATE / "home/.android/debug.keystore"
GRADLE = "8.13"
BUILD_TOOLS = "35.0.0"
NDK = "28.2.13676358"
MISSING = "MISSING_MOBILEAPI_AAR"


def need(condition, detail):
    if not condition:
        raise ValueError(detail)


def sha(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as source:
        for piece in iter(lambda: source.read(1 << 20), b""):
            h.update(piece)
    return h.hexdigest()


def check_binding(path: Path, expected: str) -> str:
    need(path.is_file(), f"{MISSING}: {path} (build the real controller gomobile AAR first)")
    need(re.fullmatch("[a-fA-F0-9]{64}", expected or ""), "supply the SHA-256 from the binding build")
    actual = sha(path)
    need(actual == expected.lower(), f"mobileapi.aar SHA-256 differs from producer: {actual}")
    return actual


def contained(path: Path, base: Path) -> Path:
    resolved = path.resolve()
    need(resolved == base or base in resolved.parents, f"writable path escapes {base}: {path}")
    return resolved


class Host:
    def __init__(self, jdk: Path, sdk: Path):
        self.jdk, self.sdk = jdk.resolve(), sdk.resolve()
        self.bt = self.sdk / "build-tools" / BUILD_TOOLS
        self.ext = ".exe" if os.name == "nt" else ""
        self.java = self.program(self.jdk / "bin", "java")
        self.javap = self.program(self.jdk / "bin", "javap")
        self.keytool = self.program(self.jdk / "bin", "keytool")
        self.zipalign = self.program(self.bt, "zipalign")
        self.dexdump = self.program(self.bt, "dexdump")
        self.aapt = self.program(self.bt, "aapt2")
        tag = {"win32": "windows-x86_64", "darwin": "darwin-x86_64", "linux": "linux-x86_64"}.get(sys.platform)
        need(tag, "unsupported Android NDK host")
        self.readelf = self.program(self.sdk / "ndk" / NDK / "toolchains/llvm/prebuilt" / tag / "bin", "llvm-readelf")
        self.signer = self.bt / "lib/apksigner.jar"
        self.analyzer = self.sdk / "cmdline-tools/latest/lib/apkanalyzer-classpath.jar"
        for path in (self.signer, self.analyzer, self.sdk / "platforms/android-35/android.jar"):
            need(path.is_file(), f"missing official SDK tool or platform: {path}")
        self.home = STATE / "home"
        self.tmp = STATE / "tmp"
        self.gradle = STATE / "gradle"
        appdata, local = STATE / "appdata", STATE / "localappdata"
        for path in (OUT, self.home, KEYSTORE.parent, self.tmp, self.gradle, appdata, local):
            contained(path, ROOT).mkdir(parents=True, exist_ok=True)
        for path in (KEYSTORE, APK, PROJECT / ".gradle", PROJECT / ".kotlin", PROJECT / "build", PROJECT / "app/build"):
            contained(path, ROOT)
        keep = {"PATH", "PATHEXT", "COMSPEC", "SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "OS",
                "PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "NUMBER_OF_PROCESSORS", "LANG"}
        self.env = {k: v for k, v in os.environ.items() if k.upper() in keep}
        # Applies to child JVMs too (Gradle single-use daemon, AAPT/SDK CLI, Kotlin).
        jopts = [f"-Duser.home={self.home}", f"-Djava.io.tmpdir={self.tmp}",
                 "-Dfile.encoding=UTF-8", "-Duser.language=en", "-Duser.country=US", "-XX:-UsePerfData"]
        self.env.update(HOME=str(self.home), USERPROFILE=str(self.home), APPDATA=str(appdata), LOCALAPPDATA=str(local),
                        TMP=str(self.tmp), TEMP=str(self.tmp), TMPDIR=str(self.tmp), JAVA_HOME=str(self.jdk),
                        ANDROID_HOME=str(self.sdk), ANDROID_SDK_ROOT=str(self.sdk), ANDROID_USER_HOME=str(KEYSTORE.parent),
                        GRADLE_USER_HOME=str(self.gradle), JAVA_TOOL_OPTIONS=" ".join(chr(34) + o + chr(34) for o in jopts))

    def program(self, directory: Path, name: str) -> Path:
        path = directory / (name + self.ext)
        need(path.is_file(), f"missing official executable: {path}")
        return path

    def call(self, *args, binary=False):
        p = subprocess.run([str(x) for x in args], env=self.env, cwd=PROJECT, stdout=subprocess.PIPE,
                           stderr=subprocess.PIPE, timeout=180, check=False)
        if p.returncode:
            diag = (p.stderr + b"\n" + p.stdout).decode("utf-8", "replace").strip()[-1600:]
            raise ValueError(f"{Path(args[0]).name} exit {p.returncode}: {diag}")
        return p.stdout if binary else p.stdout.decode("utf-8", "strict")

    def scoped_debug_key(self):
        if not KEYSTORE.exists():
            self.call(self.keytool, "-genkeypair", "-alias", "AndroidDebugKey", "-dname", "CN=Android Debug,O=Android,C=US",
                      "-keyalg", "RSA", "-keysize", "2048", "-validity", "10000", "-storetype", "JKS",
                      "-keystore", KEYSTORE, "-storepass", "android", "-keypass", "android", "-noprompt")
        need(KEYSTORE.is_file(), "missing isolated debug keystore")

    def debug_cert_sha256(self):
        need(KEYSTORE.is_file(), "missing isolated debug keystore")
        return hashlib.sha256(self.call(self.keytool, "-exportcert", "-alias", "AndroidDebugKey",
                                        "-storepass", "android", "-keystore", KEYSTORE, binary=True)).hexdigest()

    def gradle_args(self, supply: Path):
        supply = supply.resolve()
        caches = supply / "state/gradle/caches"
        need((caches / "modules-2").is_dir(), f"missing read-only dependency cache under {caches}")
        dist = supply / f"gradle-{GRADLE}" / "lib"
        agent = dist / "agents" / f"gradle-instrumentation-agent-{GRADLE}.jar"
        main = dist / f"gradle-gradle-cli-main-{GRADLE}.jar"
        need(agent.is_file() and main.is_file(), f"missing official Gradle {GRADLE} distribution: {dist.parent}")
        # Native Gradle read-only dependency cache points at the *parent* of modules-2.
        # Artifacts/transforms not in that cache write only to self.gradle; offline means no fetch.
        self.env["GRADLE_RO_DEP_CACHE"] = str(caches)
        return [self.java, "-Xms64m", "-Xmx64m", f"-javaagent:{agent}", "-classpath", main,
                "org.gradle.launcher.GradleMain", "--offline", "--no-daemon", "--no-build-cache", "--console=plain",
                "--gradle-user-home", self.gradle, "--project-dir", PROJECT, ":app:assembleDebug"]
