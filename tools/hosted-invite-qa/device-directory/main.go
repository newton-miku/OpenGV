// Test-only receiver for device-ID browser regression. It never issues invites,
// requests desktop access or accepts an address other than literal loopback.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"opengv/internal/account"
)

var errFixture = errors.New("private directory fixture failed")

func localOrigin(origin string) bool {
	addr, ok := strings.CutPrefix(origin, "http://")
	hp, err := netip.ParseAddrPort(addr)
	return ok && err == nil && hp.Addr() == netip.MustParseAddr("127.0.0.1") && hp.Port() != 0 && hp.String() == addr
}

type counts struct {
	Claimed   int `json:"claimed"`
	Delivered int `json:"delivered"`
	Declined  int `json:"declined"`
}

// The parent supplies only the existing live worker link (or explicit JSON null).
// Account's DeliverWebID/SealWebIDFragment validates and normalizes both fragment
// formats and seals the deployed v1 payload. The directory never sees plaintext.
func fragmentFrom(line []byte, site string) (string, error) {
	var link *string
	if json.Unmarshal(line, &link) != nil {
		return "", errFixture
	}
	if link == nil {
		return "", nil
	}
	f, ok := strings.CutPrefix(*link, site+"/assist/")
	if !ok || !(len(f) == 46 && strings.HasPrefix(f, "#2.") || len(f) == 117 && strings.HasPrefix(f, "#r=")) {
		return "", errFixture
	}
	return f, nil
}

func answer(ctx context.Context, c *account.Client, lease account.GuestDesktopReceiver, fragment string, stats *counts) error {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		rows, err := c.PendingWebIDs(ctx, lease.Token)
		if err != nil || len(rows) > 1 {
			return errFixture // more than one unclaimed request is ambiguous in this isolated fixture
		}
		if len(rows) == 1 {
			if fragment == "" {
				if err := c.DeclineWebID(ctx, lease.Token, rows[0].RequestID); err != nil {
					return errFixture
				}
				stats.Declined++
			} else {
				if err := c.DeliverWebID(ctx, lease.Token, lease.DeviceID, rows[0], fragment); err != nil {
					return errFixture
				}
				stats.Delivered++
			}
			stats.Claimed++
			return nil
		}
		select {
		case <-ctx.Done():
			return errFixture
		case <-poll.C:
		}
	}
}

// A single reader owns the private pipe. Idle time still renews the guest lease,
// and parent EOF promptly releases it. No token or request/crypto material is IPC output.
func run(directory, site string, in io.Reader, out io.Writer) error {
	if !localOrigin(directory) || !localOrigin(site) || directory == site {
		return errFixture
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c, err := account.NewClient(directory, true)
	if err != nil {
		return errFixture
	}
	key, err := account.NewViewKey()
	if err != nil {
		return errFixture
	}
	lease, err := c.OpenGuestDesktopReceiver(ctx, key)
	if err != nil {
		return errFixture
	}
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.CloseGuestDesktopReceiver(end, lease.Token)
	}()
	emit := json.NewEncoder(out)
	if err := emit.Encode(map[string]string{"deviceID": lease.DeviceID}); err != nil {
		return errFixture
	}
	commands := make(chan string)
	readErr := make(chan error, 1)
	go func() {
		s := bufio.NewScanner(in)
		s.Buffer(make([]byte, 512), 512)
		for s.Scan() {
			f, err := fragmentFrom(s.Bytes(), site)
			clear(s.Bytes())
			if err != nil {
				readErr <- errFixture
				stop()
				return
			}
			select {
			case commands <- f:
			case <-ctx.Done():
				return
			}
		}
		readErr <- s.Err()
		stop()
	}()
	beat := time.NewTicker(account.DesktopReceiverHeartbeat)
	defer beat.Stop()
	var stats counts
	for {
		select {
		case <-ctx.Done():
			return <-readErr
		case <-beat.C:
			if err := c.RenewGuestDesktopReceiver(ctx, lease.Token); err != nil {
				return errFixture
			}
		case f := <-commands:
			if err := answer(ctx, c, lease, f, &stats); err != nil {
				return err
			}
			if err := emit.Encode(stats); err != nil {
				return errFixture
			}
		}
	}
}

func main() {
	if len(os.Args) == 3 && run(os.Args[1], os.Args[2], os.Stdin, os.Stdout) == nil {
		return
	}
	fmt.Fprintln(os.Stderr, errFixture) // never expose a link, HTTP payload, token or raw error
	os.Exit(1)
}
