// Test-only bridge to the real foreground hosted worker and native assistance client.
// One receiver create gesture supplies one configuration on the parent's private input pipe.
// This program cannot capture a desktop, start a receiver or choose a non-loopback target.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"sync"
	"time"

	"opengv/internal/hostedinvite"
	"opengv/internal/webnative"
)

type request struct {
	Action     string `json:"action"`
	ViewerBase string `json:"viewerBase"`
	HostSignal string `json:"hostSignal"`
	Fixture    string `json:"fixture"`
	Credential string `json:"credential"`
}

func qaURL(raw, scheme, path string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == scheme && u.Hostname() == "127.0.0.1" && u.Port() != "" &&
		u.EscapedPath() == path && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func run(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 4096)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("missing create request")
	}
	var req request
	if json.Unmarshal(line, &req) != nil || req.Action != "create" {
		return fmt.Errorf("create gesture required")
	}
	clear(line)
	target, err := netip.ParseAddrPort(req.Fixture)
	if err != nil || target.Addr() != netip.MustParseAddr("127.0.0.1") || target.Port() == 0 ||
		!qaURL(req.ViewerBase, "http", "/assist/") || !qaURL(req.HostSignal, "ws", "/v1/host") || len(req.Credential) != 24 {
		return fmt.Errorf("only the private loopback fixture is supported")
	}
	cfg := hostedinvite.Config{ViewerBase: req.ViewerBase, HostSignal: req.HostSignal}
	if cfg.Validate() != nil {
		return fmt.Errorf("invalid QA configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	go func() { // Cancellation follows parent EOF (or unexpected extra command), never reconnect.
		_, _ = r.ReadByte()
		cancel()
	}()
	var lock sync.Mutex
	emit := func(state, address string) {
		lock.Lock()
		defer lock.Unlock()
		// The invite is an IPC value for the private browser, not a log line. Omit all worker messages.
		if err := json.NewEncoder(out).Encode(struct {
			State string `json:"state"`
			URL   string `json:"url,omitempty"`
		}{state, address}); err != nil {
			cancel()
		}
	}
	acquire := func(ctx context.Context, onWait func()) (hostedinvite.Media, error) {
		emit("acquire", "")
		session, err := webnative.DialInvite(ctx, req.Fixture, req.Credential, onWait)
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	var terminal bool
	err = hostedinvite.Run(ctx, cfg, acquire, func(e hostedinvite.Event) {
		address := ""
		switch e.State {
		case "invited":
			address = e.URL
		case "creating", "waiting", "connected":
		case "closed":
			terminal = true
		default:
			cancel()
			return
		}
		emit(e.State, address)
	})
	if !terminal {
		return fmt.Errorf("worker left without a closed event")
	}
	// A denied/cancelled session is expected to finish with an error. The parent checks
	// the full state transcript and the visible terminal reason; the underlying error may be sensitive.
	_ = err
	return nil
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fixture peer failed")
		os.Exit(1)
	}
}
