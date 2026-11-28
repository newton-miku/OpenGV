package main

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func TestIDPasswordLifecycle(t *testing.T) {
	dir := t.TempDir()
	p, err := newIDPasswords(dir, "123456789")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p.now = func() time.Time { return now }
	if p.HasPermanent() {
		t.Fatal("unexpected default permanent password")
	}
	first := p.Temporary()
	if len(first) != 10 || !p.Verify(first) || p.Verify(first) {
		t.Fatal("temporary password not single-use")
	}
	exp := p.Temporary()
	now = now.Add(idCodeTTL + time.Second)
	if p.Verify(exp) {
		t.Fatal("expired code accepted")
	}
	p.Rotate()
	code := p.Temporary()
	for range 5 {
		if p.Verify("incorrect") {
			t.Fatal("invalid password accepted")
		}
	}
	p.Rotate()
	if p.Verify(p.Temporary()) || p.Verify(code) {
		t.Fatal("lockout lost on rotation")
	}
	now = now.Add(idRetryPause + time.Second)
	const secret = "test permanent phrase-2026"
	if err = p.SetPermanent("short"); err == nil {
		t.Fatal("weak permanent password accepted")
	}
	if err = p.SetPermanent(secret); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p.path)
	if err != nil || bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte(p.Temporary())) {
		t.Fatal("unexpected record contents")
	}
	q, err := newIDPasswords(dir, "123456789")
	if err != nil || !q.HasPermanent() || !q.Verify(secret) || !q.Verify(secret) {
		t.Fatal("persisted verifier failed")
	}
	if err = q.SetPermanent(""); err != nil || q.Verify(secret) {
		t.Fatal("cleared verifier still works")
	}
	if err = os.WriteFile(q.path, []byte("malformed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = newIDPasswords(dir, "123456789"); err == nil {
		t.Fatal("corrupt verifier silently overwritten")
	}
}
