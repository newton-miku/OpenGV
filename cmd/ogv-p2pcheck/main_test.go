package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIExchangesSignalsAndVerifiesLoopback(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "pair.key")
	offer := filepath.Join(dir, "offer.ogvp")
	answer := filepath.Join(dir, "answer.ogvp")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := run(ctx, []string{"keygen", "-out", key}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"keygen", "-out", key}, io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing key: %v", err)
	}
	var a, b bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"answer", "-key", key, "-in", offer, "-out", answer, "-loopback-only"}, &b, io.Discard)
	}()
	aerr := run(ctx, []string{"offer", "-key", key, "-in", answer, "-out", offer, "-loopback-only"}, &a, io.Discard)
	if aerr != nil {
		cancel()
	}
	berr := <-done
	if aerr != nil || berr != nil {
		t.Fatalf("offer: %v (%s); answer: %v (%s)", aerr, a.String(), berr, b.String())
	}
	if !strings.Contains(a.String(), "Verified DTLS: direct") || !strings.Contains(b.String(), "Verified DTLS: direct") || !strings.Contains(a.String(), "Application echo RTT:") {
		t.Fatal("missing diagnostics")
	}
	secret, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(a.String()+b.String(), strings.TrimSpace(string(secret))) {
		t.Fatal("pairing key leaked into output")
	}
}

func TestServerURI(t *testing.T) {
	for _, address := range []string{"", "stun.example:3478", "[2001:db8::1]:3478"} {
		if _, err := serverURI("stun", address); err != nil {
			t.Errorf("rejecting valid address %q: %v", address, err)
		}
	}
	for _, address := range []string{"stun.example", "user@stun.example:3478", "stun.example:0", "stun.example:65536", "[::1]:bogus", "stun.example:3478?transport=tcp"} {
		if _, err := serverURI("stun", address); err == nil {
			t.Errorf("accepted invalid address %q", address)
		}
	}
}
