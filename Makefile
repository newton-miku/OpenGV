# OpenGV build shortcuts — mirrors what GitHub Actions does
# Requires: Go 1.22+, TDM-GCC (Windows CGO), or CGO_ENABLED=0 for server targets

BIN := bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS_SERVER := -trimpath -ldflags "-s -w -X main.version=$(VERSION)"
# Set OGV_ACCOUNT_URL and OGV_DESKTOP_PROTOCOL_RELEASE to embed production values.
# Example: OGV_ACCOUNT_URL=https://accounts.example.org OGV_DESKTOP_PROTOCOL_RELEASE=1 make client
OGV_LDFLAGS_EXTRA :=
ifneq ($(OGV_ACCOUNT_URL),)
	OGV_LDFLAGS_EXTRA += -X main.accountServerURL=$(OGV_ACCOUNT_URL)
endif
ifneq ($(OGV_DESKTOP_PROTOCOL_RELEASE),)
	OGV_LDFLAGS_EXTRA += -X main.desktopProtocolRelease=$(OGV_DESKTOP_PROTOCOL_RELEASE)
endif
ifneq ($(OGV_VIEWER_BASE),)
	OGV_LDFLAGS_EXTRA += -X "main.webInviteViewerBase=$(OGV_VIEWER_BASE)"
endif
ifneq ($(OGV_HOST_SIGNAL),)
	OGV_LDFLAGS_EXTRA += -X "main.webInviteHostSignal=$(OGV_HOST_SIGNAL)"
endif
LDFLAGS := -trimpath -ldflags "-s -w -H windowsgui -X main.version=$(VERSION) $(OGV_LDFLAGS_EXTRA)"

.PHONY: all client server test vet clean

all: client server

## Windows desktop client (requires CGO + Windows toolchain)
client:
	@mkdir -p $(BIN)
	CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CGO_LDFLAGS="-static-libgcc -static-libstdc++" go build $(LDFLAGS) -o $(BIN)/OpenGV.exe ./cmd/opengv/

## One Linux service; legacy entry points and diagnostics remain optional.
.PHONY: unified-server
SERVER_ARCH ?= amd64
unified-server:
	@mkdir -p $(BIN)
	CGO_ENABLED=0 GOOS=linux GOARCH=$(SERVER_ARCH) go build $(LDFLAGS_SERVER) -o $(BIN)/opengv-server ./cmd/ogv-accountd/

## Linux server binaries (no CGO)
server: unified-server
	@mkdir -p $(BIN)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS_SERVER) -o $(BIN)/ogv-accountd      ./cmd/ogv-accountd/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS_SERVER) -o $(BIN)/ogv-invitesignal  ./cmd/ogv-invitesignal/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS_SERVER) -o $(BIN)/ogv-webcontroller ./cmd/ogv-webcontroller/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS_SERVER) -o $(BIN)/ogvctl            ./cmd/ogvctl/
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS_SERVER) -o $(BIN)/ogv-p2pcheck      ./cmd/ogv-p2pcheck/

test:
	CGO_ENABLED=0 go test ./internal/turnrelay/ ./cmd/ogv-accountd/ ./internal/account/ ./internal/invitesignal/ ./internal/hostedinvite/ ./internal/nat/ ./internal/proto/ ./internal/singlefile/ ./internal/codec/

vet:
	CGO_ENABLED=0 go vet ./internal/turnrelay/ ./internal/account/... ./internal/invitesignal/... ./cmd/ogv-accountd/... ./cmd/ogv-invitesignal/... ./cmd/ogv-webcontroller/...

clean:
	rm -rf $(BIN)
