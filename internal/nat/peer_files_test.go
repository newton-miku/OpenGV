package nat

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
	"opengv/internal/singlefile"
)

func fileTestOptions(t *testing.T, relay bool) ProbeOptions {
	t.Helper()
	opts := ProbeOptions{LoopbackOnly: true}
	if !relay {
		return opts
	}
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	const realm, user, pass = "file.test", "file-fixture", "ephemeral-test-only"
	s, err := turn.NewServer(turn.ServerConfig{Realm: realm, AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
		if r.Username != user || r.Realm != realm {
			return "", nil, false
		}
		return user, turn.GenerateAuthKey(user, realm, pass), true
	}, PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: pc, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	opts.RelayOnly = true
	opts.ICEServers = []webrtc.ICEServer{{URLs: []string{"turn:" + pc.LocalAddr().String() + "?transport=udp"}, Username: user, Credential: pass}}
	return opts
}

func fileTestPair(t *testing.T, ctx context.Context, relay bool) (*FilePeer, *FilePeer) {
	t.Helper()
	opts := fileTestOptions(t, relay)
	k, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewFilePeer(k, true, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	b, err := NewFilePeer(k, false, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	offer, err := a.Offer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = openPairedSignal(k, viewSignalDomain, offer, "offer", "", time.Now()); err == nil {
		t.Fatal("file offer accepted as viewing")
	}
	ans, err := b.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.ApplyAnswer(ans); err != nil {
		t.Fatal(err)
	}
	return a, b
}
func fileTestAwait[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func TestFilePeerTransfersChosenFile(t *testing.T) {
	for _, test := range []struct {
		name  string
		relay bool
		size  int
	}{
		{"direct", false, 250013},
		{"relay", true, 250013},
		{"empty", false, 0},
		{"exact-window", false, fileWindow * fileBlock},
		{"three-windows-relay", true, 2*fileWindow*fileBlock + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			a, b := fileTestPair(t, ctx, test.relay)
			data := make([]byte, test.size)
			for i := range data {
				data[i] = byte(i*47 + i/113)
			}
			from := filepath.Join(t.TempDir(), "原始.bin")
			if err := os.WriteFile(from, data, 0600); err != nil {
				t.Fatal(err)
			}
			src, err := singlefile.OpenSource(ctx, from)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			dir := t.TempDir()
			dest := filepath.Join(dir, "本机选定.bin")
			choosing, allow := make(chan singlefile.Offer, 1), make(chan struct{})
			sent, received := make(chan error, 1), make(chan error, 1)
			go func() {
				received <- b.Receive(ctx, func(c context.Context, o singlefile.Offer) (*singlefile.Receiver, error) {
					choosing <- o
					select {
					case <-c.Done():
						return nil, c.Err()
					case <-allow:
					}
					return singlefile.NewReceiver(c, dest, o)
				})
			}()
			go func() { sent <- a.Send(ctx, src) }()
			if o := fileTestAwait(t, ctx, choosing); o != src.Offer() {
				t.Fatal("offer mismatch")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("destination touched before choice", err)
			}
			select {
			case err := <-sent:
				t.Fatalf("sender returned before save choice: %v", err)
			default:
			}
			for _, p := range []*FilePeer{a, b} {
				r, err := p.Route()
				want := "host"
				if test.relay {
					want = "relay"
				}
				if err != nil || r.LocalCandidate != want || r.RemoteCandidate != want {
					t.Fatalf("route: %+v %v", r, err)
				}
				t.Logf("%d bytes via %s/%s (%s)", len(data), r.LocalCandidate, r.RemoteCandidate, r.AddressFamily)
			}
			close(allow)
			if err := fileTestAwait(t, ctx, sent); err != nil {
				t.Fatal(err)
			}
			if err := fileTestAwait(t, ctx, received); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dest)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("destination did not match", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(dest) {
				t.Fatal("extra receive artifact", entries, err)
			}
			if a.Send(ctx, src) == nil {
				t.Fatal("file connection reused")
			}
		})
	}
}
func TestFilePeerCancellationDuringChoice(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	a, b := fileTestPair(t, ctx, false)
	path := filepath.Join(t.TempDir(), "sample")
	if e := os.WriteFile(path, []byte("test"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := singlefile.OpenSource(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	picking := make(chan struct{})
	rx, tx := make(chan error, 1), make(chan error, 1)
	link, stop := context.WithCancel(ctx)
	defer stop()
	go func() { tx <- a.Send(link, s) }()
	go func() {
		rx <- b.Receive(ctx, func(c context.Context, _ singlefile.Offer) (*singlefile.Receiver, error) {
			close(picking)
			<-c.Done()
			return nil, c.Err()
		})
	}()
	fileTestAwait(t, ctx, picking)
	stop()
	if e := fileTestAwait(t, ctx, tx); !errors.Is(e, context.Canceled) {
		t.Fatalf("sender: %v", e)
	}
	if e := fileTestAwait(t, ctx, rx); e == nil || errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("receiver kept old choice alive: %v", e)
	}
}
