#!/usr/bin/env bash
# Host compiler + JVM policy runner. Execute from anywhere in the controller worktree.
set -euo pipefail
BASE="${CONTROLLER_ROOT:-E:/Project/OpenGV-android-controller}"
OUT="${CHECK_OUT:-$BASE/dist/m1/screen-check}"
JAVA="${JAVA_EXE:-/d/Program Files/Android/Android Studio/jbr/bin/java.exe}"
LIB="${KOTLIN_COMPILER_LIB:-C:/Users/13165/.gradle/wrapper/dists/gradle-9.6.1-all/2nmluz6g6y0m742gawkks0ydw/gradle-9.6.1/lib}"
API="${ANDROID_PLATFORM_JAR:-D:/andorid-sdk/platforms/android-35/android.jar}"
STD="$LIB/kotlin-stdlib-2.3.21.jar"
CP="$API;$STD;$LIB/annotations-24.0.1.jar"
SRC="$BASE/mobile/android/app/src/main/java/org/opengv/controller/session"
TEST="$BASE/mobile/android/host-tests/session/SessionPolicyCheck.kt"
mkdir -p "$OUT"
export JAVA_TOOL_OPTIONS="-Djava.io.tmpdir=$OUT -Duser.home=$OUT -XX:-UsePerfData"
K2=("$JAVA" -cp "$LIB/*" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-stdlib -no-reflect -jvm-target 17)
if [[ -n "${MOBILEAPI_CLASSES:-}" ]]; then
  "${K2[@]}" -module-name opengv_session -classpath "$CP;$MOBILEAPI_CLASSES" -d "$OUT/session-full.jar" "$SRC"/*.kt
  printf "%s\n" "PASS host compilation: full product session package against supplied actual mobileapi classes and Android API"
else
  "${K2[@]}" -module-name opengv_ui_helpers -classpath "$CP" -d "$OUT/session-android-helpers.jar" "$SRC"/{ControlPolicy,SessionStatus,SessionTypes,DesktopViewport,LiveDecoder,DesktopInput,RemoteKeys,SessionChrome}.kt
  printf "%s\n" "PASS host compilation: Android-only session components (NOT entire product or JNI)"
fi
"${K2[@]}" -module-name opengv_policy -classpath "$CP" -d "$OUT/session-policy.jar" "$SRC"/{SessionTypes,ControlPolicy}.kt "$TEST"
"$JAVA" -cp "$OUT/session-policy.jar;$STD" org.opengv.controller.session.SessionPolicyCheckKt "$@"
