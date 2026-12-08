#!/usr/bin/env bash
set -euo pipefail
source "$(dirname -- "${BASH_SOURCE[0]}")/env.sh"
base=$(cygpath -am "$out/checks/two-inputs")
cd "$base/module"
export GOPATH="$base/official/gopath" GOMODCACHE="$base/official/modcache"
export GOPROXY=https://proxy.golang.org GOSUMDB="sum.golang.org https://sum.golang.org"
export GONOPROXY=none GONOSUMDB=none GOPRIVATE= GOINSECURE= GOVCS=*:off
python -B "$tools_dir/verified-inputs.py" official
