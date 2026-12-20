"""Run isolated account QR JVM checks with the already-cached JDK/Kotlin artifacts."""
import argparse
import os
from pathlib import Path
import subprocess
import tempfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--jdk", type=Path, required=True, help="existing JDK home")
parser.add_argument("--gradle-user-home", type=Path, required=True,
                    help="existing Gradle user home containing offline Kotlin artifacts")
parser.add_argument("--desktop-vectors", action="store_true",
                    help="also test synthetic desktop PNGs (local Go toolchain and cached modules)")
args = parser.parse_args()

java = args.jdk / "bin" / ("java.exe" if os.name == "nt" else "java")
if not java.is_file():
    parser.error(f"JDK java executable not found: {java}")
cache = args.gradle_user_home / "caches/modules-2/files-2.1"


def cached_jar(group: str, module: str, version: str) -> Path:
    matches = list((cache / group / module / version).glob(f"*/{module}-{version}.jar"))
    if len(matches) != 1:
        parser.error(f"Expected one cached {module}:{version} jar, found {len(matches)}")
    return matches[0]


stdlib = cached_jar("org.jetbrains.kotlin", "kotlin-stdlib", "2.3.21")
coroutines = cached_jar("org.jetbrains.kotlinx", "kotlinx-coroutines-core-jvm", "1.9.0")
annotations = cached_jar("org.jetbrains", "annotations", "13.0")
compiler_cp = os.pathsep.join(str(cached_jar("org.jetbrains.kotlin", module, "2.3.21"))
                              for module in ("kotlin-compiler-embeddable", "kotlin-daemon-embeddable",
                                             "kotlin-reflect", "kotlin-script-runtime"))
runtime_cp = os.pathsep.join(map(str, (stdlib, coroutines, annotations)))
compiler_cp += os.pathsep + runtime_cp
base = Path(__file__).resolve().parents[1]
data = base / "app/src/main/java/com/opengv/controller/data"
checks = base / "checks/package"
sources = [data / f"Account{name}.kt" for name in
           ("DirectoryRecords", "DirectoryPolicy", "DirectoryHttp", "QrLogin", "QrPreview")]
sources.append(checks / "AccountQrLoginCheck.kt")
jvm = [str(java), "-XX:ActiveProcessorCount=1", "-XX:+UseSerialGC", "-XX:-UsePerfData",
       "-Xmx384m", "-Dfile.encoding=UTF-8"]

vectors = b""
if args.desktop_vectors:
    vectors = subprocess.run(
        ["go", "run", "-mod=readonly", str(base / "checks/qr-vectors.go")],
        cwd=base.parents[1], env=dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local", GOWORK="off"),
        stdout=subprocess.PIPE, check=True, timeout=90,
    ).stdout
    if len(vectors.splitlines()) != 256:
        parser.error("expected 256 synthetic desktop QR images")

with tempfile.TemporaryDirectory(prefix="account-qr-jvm-", dir=base / "checks") as output:
    subprocess.run(jvm + ["-cp", compiler_cp, "org.jetbrains.kotlin.cli.jvm.K2JVMCompiler",
                          "-no-stdlib", "-no-reflect", "-classpath", runtime_cp, "-d", output,
                          *(str(source) for source in sources)], check=True, timeout=90)
    classpath = os.pathsep.join((output, runtime_cp))
    main = ["-cp", classpath, "com.opengv.controller.account.AccountQrLoginCheckKt"]
    if args.desktop_vectors:
        main.append("--desktop-vectors")
    subprocess.run(jvm + main, input=vectors, check=True, timeout=30)
    subprocess.run(jvm + ["-cp", classpath, str(checks / "AccountDirectoryCheck.java")],
                   check=True, timeout=30)
