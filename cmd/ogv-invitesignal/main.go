// Command ogv-invitesignal serves only the v1 hosted-invite signaling endpoints.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/net/netutil"

	"opengv/internal/invitesignal"
)

type urls []string

func (*urls) String() string { return "" }
func (u *urls) Set(v string) error {
	if len(*u) >= 8 {
		return errors.New("too many ICE URLs")
	}
	*u = append(*u, v)
	return nil
}

func readSecret(path string, limit int) ([]byte, error) {
	bad := errors.New("cannot read a valid server-side secret file")
	f, e := os.Open(path)
	if e != nil {
		return nil, bad
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > int64(limit+2) {
		return nil, bad
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(limit+3)))
	if e != nil {
		return nil, bad
	}
	if bytes.HasSuffix(b, []byte("\r\n")) {
		b = b[:len(b)-2]
	} else {
		b = bytes.TrimSuffix(b, []byte("\n"))
	}
	if len(b) == 0 || len(b) > limit {
		return nil, bad
	}
	return b, nil
}

func run(ctx context.Context, args []string, out, help io.Writer) error {
	c := invitesignal.Defaults()
	fs := flag.NewFlagSet("ogv-invitesignal", flag.ContinueOnError)
	// Flag errors may include the caller's input. Never print it (or HTTP/WS payloads).
	fs.SetOutput(io.Discard)
	listen := fs.String("listen", "127.0.0.1:0", "literal IP:port; plaintext only on loopback behind a TLS proxy, or for local tests")
	fs.StringVar(&c.ViewerOrigin, "viewer-origin", "", "required exact website Origin (https://site or http://127.0.0.1[:port] for tests)")
	fs.StringVar(&c.SignalHost, "signal-host", "", "exact incoming HTTP Host; defaults to actual listen authority. Set explicitly behind a proxy")
	fs.BoolVar(&c.CompactInvites, "compact-invites", false, "allow short fragment creation by capable hosts; enable only after the viewer site is upgraded")
	cert := fs.String("tls-cert", "", "PEM certificate chain (required with tls-key for non-loopback)")
	key := fs.String("tls-key", "", "PEM private key path")
	hostKey := fs.String("host-key-file", "", "native host Bearer key file: canonical base64url of 32 random bytes; required with TURN")
	turnKey := fs.String("turn-secret-file", "", "TURN-REST shared secret file (alternative: OGV_TURN_SECRET environment); never a command-line key")
	var stun, turn urls
	fs.Var(&stun, "stun-url", "fixed STUN URL (repeatable, no default)")
	fs.Var(&turn, "turn-url", "fixed TURN URL (repeatable, no default)")
	fs.DurationVar(&c.InviteTTL, "invite-ttl", c.InviteTTL, "fresh ticket lifetime (max 300s)")
	fs.DurationVar(&c.ApprovalTTL, "approval-ttl", c.ApprovalTTL, "time for local consent (max 90s)")
	fs.DurationVar(&c.NegotiationTTL, "negotiation-ttl", c.NegotiationTTL, "total time for offer AND answer (max 3m)")
	fs.DurationVar(&c.ActiveTTL, "active-ttl", c.ActiveTTL, "absolute session lifetime after answer (max 2h)")
	fs.DurationVar(&c.TURNTTL, "turn-ttl", c.TURNTTL, "credential lifetime from approval, >= negotiation + active + 30s and <= 3h; no v1 refresh, create new invite")
	fs.IntVar(&c.MaxRooms, "max-rooms", c.MaxRooms, "global simultaneous rooms")
	fs.IntVar(&c.RoomsPerSource, "rooms-per-source", c.RoomsPerSource, "simultaneous rooms per direct TCP peer IP")
	fs.IntVar(&c.MaxSockets, "max-sockets", c.MaxSockets, "global signaling socket budget")
	fs.IntVar(&c.SocketsPerSource, "sockets-per-source", c.SocketsPerSource, "signaling sockets per direct TCP peer IP")
	fs.IntVar(&c.UpgradesPerMinute, "upgrades-per-minute", c.UpgradesPerMinute, "token bucket per direct TCP peer IP (max initial burst = one minute)")
	if err := fs.Parse(args); err == flag.ErrHelp {
		fs.SetOutput(help)
		fs.PrintDefaults()
		return nil
	} else if err != nil || fs.NArg() != 0 {
		return errors.New("invalid arguments; see -help")
	}
	addr, e := netip.ParseAddrPort(*listen)
	if e != nil || addr.Addr().Zone() != "" {
		return errors.New("listen requires a literal IP and numeric port")
	}
	if (*cert == "") != (*key == "") {
		return errors.New("tls-cert and tls-key must be supplied together")
	}
	if *cert == "" && !addr.Addr().Unmap().IsLoopback() {
		return errors.New("non-loopback listeners require explicit TLS")
	}
	var tlsConfig *tls.Config
	if *cert != "" {
		pair, e := tls.LoadX509KeyPair(*cert, *key)
		if e != nil {
			return errors.New("cannot load TLS certificate and key")
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}, NextProtos: []string{"http/1.1"}}
	}
	c.STUNURLs = []string(stun)
	c.TURNURLs = []string(turn)
	if *hostKey != "" {
		b, e := readSecret(*hostKey, 43)
		if e != nil {
			return e
		}
		c.HostKey = string(b)
		clear(b)
	}
	env, hasEnv := os.LookupEnv("OGV_TURN_SECRET")
	if hasEnv && *turnKey != "" {
		return errors.New("set only one TURN secret source")
	}
	if hasEnv {
		if len(env) == 0 || len(env) > 4096 {
			return errors.New("invalid TURN secret environment")
		}
		c.TURNSecret = []byte(env)
	}
	if *turnKey != "" {
		c.TURNSecret, e = readSecret(*turnKey, 4096)
		if e != nil {
			return e
		}
	}
	defer clear(c.TURNSecret)
	// Validate configuration before binding; fill the OS-assigned port afterwards.
	derived := c.SignalHost == ""
	if derived {
		c.SignalHost = netip.AddrPortFrom(addr.Addr(), 1).String()
	}
	if e = c.Validate(); e != nil {
		return e
	}
	lc := net.ListenConfig{}
	raw, e := lc.Listen(ctx, "tcp", addr.String())
	if e != nil {
		return errors.New("cannot bind listener")
	}
	defer raw.Close()
	if derived {
		c.SignalHost = raw.Addr().String()
	}
	b, e := invitesignal.New(c)
	if e != nil {
		return e
	}
	defer b.Close()
	var l net.Listener = netutil.LimitListener(raw, c.MaxSockets+8) // Includes pre-upgrade sockets, TLS handshakes and slow HTTP clients.
	if tlsConfig != nil {
		l = tls.NewListener(l, tlsConfig)
	}
	s := &http.Server{Handler: b, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	if _, e = fmt.Fprintf(out, "SIGNAL_LISTEN=%s\n", raw.Addr()); e != nil {
		return errors.New("cannot announce listen address")
	}
	errCh := make(chan error, 1)
	go func() { errCh <- s.Serve(l) }()
	select {
	case <-ctx.Done():
		b.Close()
		_ = s.Close()
		<-errCh
		return nil
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return errors.New("signaling server stopped")
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
