package deviceprofilecollector

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"opengv/internal/account"
)

func TestDeviceProfileDescriptionUsesUTF8ByteLimit(t *testing.T) {
	s := description("  demo\x00\u202e\xff board \n model  ")
	if s != "demo board model" {
		t.Fatal("unsafe or invalid text retained")
	}
	s = description(strings.Repeat("界", 50))
	if len(s) != 126 || !utf8.ValidString(s) {
		t.Fatal("split a UTF-8 code point")
	}
	if s = description(strings.Repeat("x", 129)); len(s) != 128 {
		t.Fatal("ASCII byte ceiling")
	}
}

func TestDeviceProfileMACSelectsOneValidInterface(t *testing.T) {
	mac := func(last byte) net.HardwareAddr { return net.HardwareAddr{2, 0, 0, 0, 0, last} }
	up := net.FlagBroadcast | net.FlagUp
	rows := []net.Interface{
		{Index: 1, Flags: up | net.FlagLoopback, HardwareAddr: mac(1)},
		{Index: 2, Flags: up | net.FlagPointToPoint, HardwareAddr: mac(2)},
		{Index: 3, Flags: up, HardwareAddr: net.HardwareAddr{1, 0, 0, 0, 0, 3}},
		{Index: 4, Flags: up, HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 0, 0, 4}},
		{Index: 5, Flags: up, HardwareAddr: make(net.HardwareAddr, 6)},
		{Index: 6, Flags: net.FlagBroadcast, HardwareAddr: mac(6)},
		{Index: 9, Flags: up, HardwareAddr: mac(9)},
		{Index: 8, Flags: up, HardwareAddr: mac(8)},
	}
	if firstMAC(rows) != mac(8).String() || firstMAC(rows[:5]) != "" {
		t.Fatal("wrong interface selection")
	}
	if firstMAC(rows[:6]) != mac(6).String() {
		t.Fatal("no usable offline interface fallback")
	}
}

func TestDeviceProfilePartialDeadlineAndBoundedProbe(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	stuck := make(chan struct{})
	var slowCalls atomic.Int32
	probes := []*probe{
		{read: func(context.Context) sample {
			if slowCalls.Add(1) == 1 {
				close(stuck)
			}
			<-release // simulate a native driver that ignores context
			return func(p *account.DeviceProfile) { p.GPU = "late fixture" }
		}},
		{read: func(context.Context) sample { return func(p *account.DeviceProfile) { p.CPU = "fixture CPU" } }},
		{read: func(context.Context) sample { return nil }}, // unavailable subsystem
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	p := collect(ctx, "windows", probes)
	if ctx.Err() != context.DeadlineExceeded || p != (account.DeviceProfile{OS: "windows", CPU: "fixture CPU"}) {
		t.Fatal("timeout lost completed fields or accepted a late result")
	}
	select {
	case <-stuck:
	default:
		t.Fatal("stalled fixture never ran")
	}
	p = collect(t.Context(), "windows", probes)
	if slowCalls.Load() != 1 || p.CPU != "fixture CPU" || p.GPU != "" {
		t.Fatal("stuck source spawned duplicate work")
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if p = collect(cancelled, "windows", probes); p != (account.DeviceProfile{}) {
		t.Fatal("canceled sample had fields")
	}
}

func TestDeviceProfileUUIDIsIndependentStableAndRaceSafe(t *testing.T) {
	dir := t.TempDir()
	// Deliberately store another well-formed v4 value under a legacy name.
	unrelated := "12345678-1234-4abc-9abc-123456789abc"
	if err := os.WriteFile(filepath.Join(dir, "device-id"), []byte(unrelated), 0600); err != nil {
		t.Fatal(err)
	}
	const n = 16
	ids := make([]string, n)
	var group sync.WaitGroup
	for i := range ids {
		group.Go(func() { ids[i] = profileUUID(t.Context(), dir) })
	}
	group.Wait()
	for _, id := range ids {
		if id == "" || validUUID(id) != id || id != ids[0] || id == unrelated {
			t.Fatal("profile UUID was missing, reused or unstable")
		}
	}
	if next := profileUUID(t.Context(), dir); next != ids[0] {
		t.Fatal("UUID not persisted across reads")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("unexpected temporary artifact")
	}
	if err := os.WriteFile(filepath.Join(dir, uuidFile), []byte("not-a-v4-uuid"), 0600); err != nil {
		t.Fatal(err)
	}
	if profileUUID(t.Context(), dir) != "" {
		t.Fatal("invalid data replaced with an ephemeral identifier")
	}
	if id := profileUUID(t.Context(), filepath.Join(dir, "device-id", "not-a-dir")); id != "" {
		t.Fatal("unpersisted UUID shared")
	}
	empty := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if profileUUID(ctx, empty) != "" {
		t.Fatal("cancelled collection created an ID")
	}
	entries, err = os.ReadDir(empty)
	if err != nil || len(entries) != 0 {
		t.Fatal("created state without collection")
	}
	for _, bad := range []string{"12345678-1234-1abc-9abc-123456789abc", "12345678-1234-4abc-1abc-123456789abc", "12345678-1234-4abc-9abc-12345678-abc"} {
		if validUUID(bad) != "" {
			t.Fatal("non-v4 or malformed UUID accepted")
		}
	}
}
