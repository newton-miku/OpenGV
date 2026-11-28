package nat

import (
	"context"
	"net"
	"testing"
	"time"
)

// TestDiscoverGateway tests UPnP gateway discovery.
// In a sandboxed environment, this may not find actual UPnP devices.
func TestDiscoverGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	mapper, err := DiscoverGateway(ctx, 500*time.Millisecond)
	if err != nil {
		// Expected in test environment without UPnP devices
		t.Logf("DiscoverGateway failed (expected in test env): %v", err)
		return
	}

	if mapper == nil {
		t.Fatal("DiscoverGateway returned nil mapper")
	}

	t.Logf("DiscoverGateway succeeded: %+v", mapper)
}

// TestGetLocalIP tests local IP resolution.
func TestGetLocalIP(t *testing.T) {
	ip, err := getLocalIP()
	if err != nil {
		t.Fatalf("getLocalIP failed: %v", err)
	}

	if ip == "" || ip == "0.0.0.0" {
		t.Fatalf("getLocalIP returned invalid IP: %s", ip)
	}

	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		t.Fatalf("Failed to parse returned IP: %s", ip)
	}

	t.Logf("Local IP: %s", ip)
}

// TestUPnPMapper_Cleanup tests cleanup without active mapping.
func TestUPnPMapper_Cleanup(t *testing.T) {
	mapper := &UPnPMapper{
		mapped: false,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	// Should succeed even if no mapping exists
	err := mapper.Cleanup(ctx)
	if err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}

	t.Log("Cleanup succeeded")
}

// BenchmarkGetLocalIP benchmarks local IP resolution.
func BenchmarkGetLocalIP(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _ = getLocalIP()
	}
}
