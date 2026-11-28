#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"
# The desktop contacts the account origin directly so per-client limits see
# distinct source addresses even when a separate CDN fronts the web viewer.
: "${OGV_ACCOUNT_URL:=https://your-account-server.example.com}"  # override with your deployed account server URL
case "$OGV_ACCOUNT_URL" in https://*) ;; *) echo "expected an HTTPS account origin" >&2; exit 2;; esac
# The broker origin is the sole bootstrap value. ICE endpoints are runtime data.
case "$OGV_ACCOUNT_URL" in *[[:space:]]*) echo "account URL cannot contain whitespace" >&2; exit 2;; esac
out=${OGV_PUBLIC_CLIENT_OUT:-bin/OpenGV.exe}
# -extldflags -static 将 libgcc/libstdc++/winpthread 全部静态链接，目标机器无需 MinGW 运行时 DLL
target_os=${OGV_PUBLIC_GOOS:-windows}
ldflags="-X main.accountServerURL=$OGV_ACCOUNT_URL -X main.desktopProtocolRelease=1 -extldflags ' -static -static-libgcc -static-libstdc++'"
if [[ "${OGV_PUBLIC_STRIP:-0}" == 1 ]]; then
    ldflags="-s -w $ldflags"
fi
if [[ "$target_os" == windows ]]; then
    ldflags="-H=windowsgui $ldflags"
fi
GOOS="$target_os" GOARCH=${OGV_PUBLIC_GOARCH:-amd64} CGO_ENABLED=1 \
go build -ldflags "$ldflags" -o "$out" ./cmd/opengv
printf 'Built %s; TURN uses session credentials; no local password file is required.\n' "$out"
