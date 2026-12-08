#!/usr/bin/env bash
set -euo pipefail
source "$(dirname -- "${BASH_SOURCE[0]}")/env.sh"
case "${1:-}" in
  prepare)
    # File-backed official module proxy only, no HTTP or direct fallback.
    export GOPROXY="$fileproxy"
    resolved=$(go list -mod=readonly -m -f '{{if .Version}}{{if not .Replace}}{{.Path}}@{{.Version}}{{end}}{{end}}' all)
    mapfile -t pinned < <(awk 'NF{gsub(/\r/, ""); print}' <<< "$resolved")
    [[ ${#pinned[@]} -gt 0 ]]
    go mod download "${pinned[@]}"
    # Only for the known-negative unpatched link; the actual Android build replaces this package.
    go mod download github.com/wlynxg/anet@v0.0.5
    go mod verify
    ;;
  graph)
    # Lists only target-selected product sources/embed inputs, relative to the real module.
    cd "$root"
    target_go list -mod=readonly -modfile="$(cygpath -am "$tools_dir/android.mod")" -deps -json ./mobile/mobileapi | python -B "$tools_dir/source_graph.py"
    ;;
  compare)
    # Both links use the same product nat test and locked tool/dependency versions. Never execute the target.
    cd "$root"
    base="$(cygpath -am "$out/checks/unpatched.mod")"
    if neg=$(target_go test -c -mod=readonly -modfile="$base" -o "$out/checks/original-nat.test" ./internal/nat 2>&1); then
      echo "unexpected unpatched link success" >&2; exit 1
    fi
    [[ "$neg" == *"link: github.com/wlynxg/anet: invalid reference to net.zoneCache"* ]] || { printf "%s\n" "$neg" >&2; exit 1; }
    printf "%s\n" "$neg"
    target_go test -c -mod=readonly -modfile="$(cygpath -am "$tools_dir/android.mod")" -o "$out/checks/patched-nat.test" ./internal/nat
    "$ndkbin/llvm-readelf.exe" --wide --dyn-syms "$out/checks/patched-nat.test" | awk '$7=="UND" && $8~/^(getifaddrs|freeifaddrs|if_nametoindex)@/ {n++; print $8} END{exit n!=3}'
    ;;
  build)
    [[ $# -eq 2 && $2 =~ ^[a-zA-Z0-9_-]+$ ]] || { echo "build requires a fresh artifact label" >&2; exit 2; }
    dest="$out/$2.aar"
    [[ ! -e "$dest" && ! -e "$out/$2-sources.jar" ]] || { echo "output label already exists" >&2; exit 2; }
    modpin=$(go list -mod=readonly -m -f '{{.Version}}{{if .Replace}}/replaced{{end}}' golang.org/x/mobile)
    adapter=$(go list -mod=readonly -m -f '{{with .Replace}}{{.Dir}}{{end}}' github.com/wlynxg/anet)
    expected=$(cygpath -aw "$stage/mobile/androidnet")
    [[ "$modpin" == "$pin" && "$adapter" == "$expected" ]] || { echo "unexpected binding tool or adapter module" >&2; exit 1; }
    deps=$(target_go list -deps -mod=readonly ./mobile/mobileapi)
    for pkg in opengv/mobile/mobileapi opengv/internal/account opengv/internal/mobiledial opengv/internal/mobilelive opengv/internal/desktopcore opengv/internal/nat github.com/pion/webrtc/v4 github.com/pion/ice/v4 github.com/pion/transport/v5/stdnet github.com/wlynxg/anet; do
        grep -Fxq "$pkg" <<< "$deps" || { echo "missing actual product dependency: $pkg" >&2; exit 1; }
    done
    # Populate this isolated compiler cache only from the preverified public module cache. No network.
    (cd "$out/checks/two-inputs/module" && python -B "$tools_dir/verified-inputs.py" local "$out/checks/two-inputs/official/modcache/cache/download" "$supply/pkg/mod/cache/download/sumdb/sum.golang.org")
    python -B "$tools_dir/offline_sumdb.py" "$supply/pkg/mod/cache/download/sumdb/sum.golang.org" "$supply/bin/gomobile.exe" bind -work -target=android/arm64 -androidapi 29 -bootclasspath "$sdkjar" -o "$(cygpath -am "$dest")" ./mobile/mobileapi
    python -B "$tools_dir/verify_aar.py" "$dest" "$JAVA_HOME/bin/javap.exe" "$ndkbin/llvm-readelf.exe" "$out/checks"
    ;;
  *) echo "usage: bind.sh prepare | graph | compare | build <fresh-label>" >&2; exit 2;;
esac
