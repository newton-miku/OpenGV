#!/usr/bin/env bash
# Run in the Android controller repository root under Windows/MSYS. Uses only existing offline supply.
set -euo pipefail
export MSYS2_ARG_CONV_EXCL='*'
ROOT=$(cygpath -m "${HOME_GATE_ROOT:-$PWD}")
OUT="$ROOT/dist/m1/home-check"
SRC="$ROOT/mobile/android/app/src/main/java/org/opengv/controller/home"
TEST="$ROOT/mobile/android/host-tests/home/HomePolicyCheck.kt"
JAVA=${HOME_GATE_JAVA:-"/d/Program Files/Android/Android Studio/jbr/bin/java.exe"}
LIB=${HOME_GATE_KOTLIN_LIB:-"C:/Users/13165/.gradle/wrapper/dists/gradle-9.6.1-all/2nmluz6g6y0m742gawkks0ydw/gradle-9.6.1/lib"}
API=${HOME_GATE_ANDROID_JAR:-D:/andorid-sdk/platforms/android-35/android.jar}
mkdir -p "$OUT"
export JAVA_TOOL_OPTIONS="-Djava.io.tmpdir=$OUT -Duser.home=$OUT -XX:-UsePerfData"
KOTLIN_CP="$LIB/kotlin-stdlib-2.3.21.jar;$LIB/annotations-24.0.1.jar"
compiler() { "$JAVA" -cp "$LIB/*" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-stdlib -no-reflect -jvm-target 17 "$@"; }
compiler -module-name homegate -classpath "$KOTLIN_CP" -d "$OUT/home-policy-check.jar" "$SRC/AccountPolicy.kt" "$SRC/AccountCipher.kt" "$SRC/ConnectionPolicy.kt" "$SRC/NativeTeardown.kt" "$TEST"
"$JAVA" -cp "$OUT/home-policy-check.jar;$KOTLIN_CP" org.opengv.controller.home.HomePolicyCheckKt
# Compile actual Android-only pieces against SDK 35, without inventing mobileapi/session bindings or executing SDK stubs.
compiler -module-name homeandroid -classpath "$API;$KOTLIN_CP" -d "$OUT/home-android-components.jar" "$SRC/AccountPolicy.kt" "$SRC/AccountCipher.kt" "$SRC/AccountVault.kt" "$SRC/HomeDirectory.kt" "$SRC/ConnectionPolicy.kt" "$SRC/HomeViews.kt" "$SRC/HomePages.kt" "$SRC/NativeTeardown.kt"
printf '%s\n' 'PASS: actual Android SDK 35 component compilation (not a package/runtime test). Activity/native binding compilation belongs to the central APK build.'
