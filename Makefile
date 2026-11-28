# OpenGV build shortcuts — mirrors what GitHub Actions does
# Requires: Go 1.22+, TDM-GCC (Windows CGO), or CGO_ENABLED=0 for server targets

BIN := bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS_SERVER := -trimpath -ldflags "-s -w -X main.version=$(VERSION)"
LDFLAGS := -trimpath -ldflags "-s -w -H windowsgui -X main.version=$(VERSION) -X main.accountServerURL=https://ogv.hb.ddxnb.cn -X main.desktopProtocolRelease=1"

.PHONY: all client server test vet clean

all: client server

## Windows desktop client (requires CGO + Windows toolchain)
client:
	@mkdir -p $(BIN)
	CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CGO_LDFLAGS="-static-libgcc -static-libstdc++" go build $(LDFLAGS) -o $(BIN)/OpenGV.exe ./cmd/opengv/

## Linux server binaries (no CGO)
server:
	@mkdir -p $(BIN)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BIN)/ogv-accountd      ./cmd/ogv-accountd/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BIN)/ogv-invitesignal  ./cmd/ogv-invitesignal/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BIN)/ogv-webcontroller ./cmd/ogv-webcontroller/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BIN)/ogvctl            ./cmd/ogvctl/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BIN)/ogv-p2pcheck      ./cmd/ogv-p2pcheck/

test:
	CGO_ENABLED=0 go test ./internal/account/ ./internal/invitesignal/ ./internal/hostedinvite/ ./internal/nat/ ./internal/proto/ ./internal/singlefile/ ./internal/codec/

vet:
	CGO_ENABLED=0 go vet ./internal/account/... ./internal/invitesignal/... ./cmd/ogv-accountd/... ./cmd/ogv-invitesignal/... ./cmd/ogv-webcontroller/...

clean:
	rm -rf $(BIN)
