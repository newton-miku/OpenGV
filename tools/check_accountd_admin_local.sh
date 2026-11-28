#!/usr/bin/env bash
# Account-directory regression without the two separate ICE/NAT integration fixtures.
# Does not write manifests, contact a running account server, or create a release.
set -euo pipefail
cd "$(dirname "$0")/.."
go test -mod=readonly -count=1 ./cmd/ogv-accountd
go vet -mod=readonly ./cmd/ogv-accountd
cd internal/account
listed=$(go list -mod=readonly -e -f '{{range .GoFiles}}{{println .}}{{end}}{{range .TestGoFiles}}{{println .}}{{end}}{{range .XTestGoFiles}}{{println .}}{{end}}' .)
files=()
while IFS= read -r file; do
    file=${file%$'\r'}
    case "$file" in
        '') ;;
        desktop_loopback_test.go|view_loopback_test.go) printf 'separate NAT integration: %s\n' "$file" ;;
        *) files+=("$file") ;;
    esac
done <<< "$listed"
test "${#files[@]}" -gt 0
printf 'platform-selected account source/test files: %s\n' "${#files[@]}"
go vet -mod=readonly "${files[@]}"
go test -mod=readonly -count=1 "${files[@]}"
if [[ "$(go env CGO_ENABLED | tr -d '\r')" == 1 ]]; then
    go test -mod=readonly -race -count=1 -run 'Test(Admin|System|Daily|Admission)' "${files[@]}"
fi
