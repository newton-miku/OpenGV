//go:build windows && mygo_retained

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/lanlink"
	"opengv/internal/proto"
)

func TestDialWatchRejectsBeforeIdentityOrNetwork(t *testing.T) {
	noIdentity := func() ident.PeerInfo {
		t.Fatal("unexpected identity lookup")
		return ident.PeerInfo{}
	}
	for _, opts := range []*lanlink.Options{
		nil, {Addr: "127.0.0.1", Password: "fixture"},
		{Addr: "pc.local", WatchOnly: true, Password: "fixture"},
		{Addr: "192.0.2.1", WatchOnly: true, Password: "fixture"},
		{Addr: "::1", WatchOnly: true, Password: strings.Repeat("x", lanlink.MaxPasswordLen+1)},
	} {
		_, err := dialWatch(t.Context(), opts, noIdentity)
		if !errors.Is(err, lanlink.ErrIncompatible) || opts != nil && opts.Password != "" {
			t.Fatal("invalid request was not discarded")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	opts := lanlink.Options{Addr: "::1", WatchOnly: true, Password: "fixture"}
	if _, err := dialWatch(ctx, &opts, noIdentity); !errors.Is(err, context.Canceled) || opts.Password != "" {
		t.Fatal("cancelled request was not discarded")
	}
}

// Exercise the real lanlink framing against a test-owned loopback listener
// only. Stop before media negotiation, device lookup or decoder startup.
func TestWatchHandshake(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"no watch acknowledgement", lanlink.ErrIncompatible},
		{"cancel during consent", context.Canceled},
		{"watch capabilities", lanlink.ErrNoDisplay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			deadline := time.Now().Add(5 * time.Second)
			if err := ln.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			opts := lanlink.Options{Addr: ln.Addr().String(), Password: "fixture", WatchOnly: true, OnWait: cancel}
			done := make(chan error, 1)
			go func() {
				link, err := dialWatch(ctx, &opts, func() ident.PeerInfo {
					return ident.PeerInfo{DeviceName: "test", DesktopCodecsV1: 3, DisplaySwitchV1: true, TextInputV1: true}
				})
				if link != nil {
					link.Close()
				}
				done <- err
			}()
			c, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			send := func(typ uint32, body []byte) {
				t.Helper()
				if err := proto.WriteMsg(c, typ, body); err != nil {
					t.Fatal(err)
				}
			}
			hello, err := proto.ReadN(c, 8)
			if err != nil || !bytes.Equal(hello, append(proto.U32(proto.CtrlWatchHello), proto.U32(proto.ProtoVersion)...)) {
				t.Fatal("not a versioned watch hello")
			}
			switch tc.want {
			case lanlink.ErrIncompatible:
				// A legacy host starts authentication without WatchReady.
				send(proto.CtrlAuthResult, nil)
			case context.Canceled:
				send(proto.CtrlWatchReady, nil)
				send(proto.CtrlAuthResult, proto.U32(proto.AuthWait))
			case lanlink.ErrNoDisplay:
				send(proto.CtrlWatchReady, nil)
				send(proto.CtrlAuthResult, proto.U32(proto.AuthOK))
				if typ, err := proto.ReadType(c); err != nil || typ != proto.CtrlClientInfo {
					t.Fatal("missing watch identity")
				}
				data, err := proto.ReadBlob(c, lanlink.MaxIdentityLen)
				var got ident.PeerInfo
				want := ident.PeerInfo{DeviceName: "test", MediaBindingV1: true}
				if err != nil || json.Unmarshal(data, &got) != nil || got != want {
					t.Fatal("viewer advertised extra capabilities")
				}
				send(proto.CtrlDisplayList, proto.U32(0))
			}
			if n, err := c.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("expected prompt close with no further data, got %d bytes, %v", n, err)
			}
			if err := <-done; !errors.Is(err, tc.want) || opts.Password != "" {
				t.Fatalf("handshake did not cleanly return %v: %v", tc.want, err)
			}
		})
	}
}
