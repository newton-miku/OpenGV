#!/usr/bin/env bash
# Pure JVM policy check, offline. No SDK, JNI, peer or input injection.
set -euo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
BASE=$(cd "$HERE/../../../.." && pwd)
SRC="$BASE/mobile/android/app/src/main/java/org/opengv/controller/session"
OUT="${CHECK_OUT:-$BASE/dist/m1/keyboard-check}"
mkdir -p "$OUT"
if [[ -n "$(command -v kotlinc || true)" && -n "$(command -v java || true)" ]]; then
  kotlinc -jvm-target 17 "$SRC/ControlPolicy.kt" "$SRC/KeyPadPolicy.kt" "$HERE/KeyPadPolicyCheck.kt" -include-runtime -d "$OUT/check.jar"
  java -jar "$OUT/check.jar"
  exit
fi
# MSYS fallback: use the same preinstalled Android Studio JBR / Gradle K2 as the session host checks.
if [[ -z "$(command -v cygpath || true)" ]]; then echo "Requires local kotlinc and a JDK 17 or newer" >&2; exit 1; fi
JAVA="${JAVA_EXE:-/d/Program Files/Android/Android Studio/jbr/bin/java.exe}"
LIB="${KOTLIN_COMPILER_LIB:-C:/Users/13165/.gradle/wrapper/dists/gradle-9.6.1-all/2nmluz6g6y0m742gawkks0ydw/gradle-9.6.1/lib}"
OUT=$(cygpath -am "$OUT"); HERE=$(cygpath -am "$HERE"); SRC=$(cygpath -am "$SRC"); LIB=$(cygpath -am "$LIB")
export MSYS2_ARG_CONV_EXCL="*"
export JAVA_TOOL_OPTIONS="-Djava.io.tmpdir="$OUT" -Duser.home="$OUT" -XX:-UsePerfData"
CP="$LIB/kotlin-stdlib-2.3.21.jar;$LIB/annotations-24.0.1.jar"
"$JAVA" -cp "$LIB/*" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-reflect -no-stdlib -jvm-target 17 \
  -classpath "$CP" -d "$OUT/check.jar" "$SRC/ControlPolicy.kt" "$SRC/KeyPadPolicy.kt" "$HERE/KeyPadPolicyCheck.kt"
"$JAVA" -cp "$OUT/check.jar;$CP" org.opengv.controller.session.KeyPadPolicyCheckKt
