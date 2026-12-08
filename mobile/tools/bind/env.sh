#!/usr/bin/env bash
# Source only from the project build scripts under MSYS Bash.
set -euo pipefail
tools_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
root=$(cd -- "$tools_dir/../../.." && pwd -P)
out="$root/dist/m1/bind"
stage="${OPENGV_BIND_STAGE:-$out/product}"
[[ -d "$stage" ]] || { echo "prepare the source stage first" >&2; exit 2; }
stage=$(cd -- "$stage" && pwd -P)
case "$stage/" in "$out/"*) ;; *) echo "stage must be an isolated directory under dist/m1/bind" >&2; exit 2;; esac
state=$(cygpath -am "$out/state")
supply=$(cygpath -am "${OPENGV_BIND_SUPPLY:-$root/../OpenGV-android-session-core/dist/m0a/bind-state/gopath}")
pin=v0.0.0-20261202152028-1141fba19917
digest=h1:iHPKNhyhIkhaJq2LJrBUuPNCvtQaOUsz4KS8jHn+2xw=
fileproxy="file:///$supply/pkg/mod/cache/download"
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOTELEMETRY=off GIT_OPTIONAL_LOCKS=0
export GOPATH="$state/gopath" GOMODCACHE="$state/modcache" GOCACHE="$state/gocache"
export GOTMPDIR="$state/tmp" TMP="$state/tmp" TEMP="$state/tmp" TMPDIR="$state/tmp"
export APPDATA="$state/config" LOCALAPPDATA="$state/config" XDG_CONFIG_HOME="$state/config"
export ANDROID_USER_HOME="$state/config/android" PYTHONDONTWRITEBYTECODE=1
export GOFLAGS=-buildvcs=false GOPROXY=off GOPRIVATE= GONOPROXY=none GONOSUMDB=none GOINSECURE= GOVCS=*:off
export GOSUMDB="sum.golang.org $fileproxy/sumdb/sum.golang.org"
export ANDROID_HOME=$(cygpath -am "${OPENGV_ANDROID_SDK:-D:/andorid-sdk}")
export ANDROID_SDK_ROOT="$ANDROID_HOME" ANDROID_NDK_HOME="$ANDROID_HOME/ndk/28.2.13676358"
export JAVA_HOME=$(cygpath -am "${OPENGV_JBR:-D:/Program Files/Android/Android Studio/jbr}")
export PATH="$(cygpath -u "$supply/bin"):$(cygpath -u "$JAVA_HOME")/bin:$PATH"
unset GOOS GOARCH GOARM64 GOAMD64 GOEXPERIMENT GODEBUG CGO_ENABLED CGO_CFLAGS CGO_CPPFLAGS CGO_CXXFLAGS CGO_LDFLAGS CC CXX GOBIN
sdkjar="$ANDROID_HOME/platforms/android-35/android.jar"
ndkbin="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/windows-x86_64/bin"
mkdir -p "$state/gopath/pkg/gomobile" "$state/modcache" "$state/gocache" "$state/tmp" "$state/config/android" "$out/checks"
[[ $(go version) == "go version go1.27.4 windows/amd64" ]] || { echo "expected go1.27.4 windows/amd64" >&2; exit 2; }
cd "$stage"
gomod=$(go env GOMOD)
expected=$(cygpath -aw "$stage/go.mod")
[[ "$gomod" == "$expected" ]] || { echo "wrong stage module: $gomod" >&2; exit 2; }
for n in gomobile gobind; do
    meta=$(go version -m "$supply/bin/$n.exe")
    awk -v p="golang.org/x/mobile/cmd/$n" -v ver="$pin" -v sum="$digest" 'NR==1 && $NF=="go1.27.4" {g=1} $1=="path" && $2==p {pinned=1} $1=="mod" && $2=="golang.org/x/mobile" && $3==ver && $4==sum {m=1} $1=="=>" {repl=1} END{exit !(g && pinned && m && !repl)}' <<< "$meta"
done
target_go() {
    GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC="$ndkbin/aarch64-linux-android29-clang.cmd" CXX="$ndkbin/aarch64-linux-android29-clang++.cmd" go "$@"
}
