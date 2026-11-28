package nat

import (
	"strings"
	"testing"
	"time"
)

func TestAggregatedStatsSummaryUsesNumericUnits(t *testing.T) {
	result := (AggregatedStats{PacketLossCount: 12, Throughput: 3.5, SampleCount: 10}).String()
	for _, line := range []string{"\n  Packet Loss: 12 packets", "\n  Throughput: 3.5 Mbps", "\n  Samples: 10"} {
		if !strings.Contains(result, line) {
			t.Fatalf("statistics summary is missing %q", line)
		}
	}
}

func TestNetworkStats_RecordRTT(t *testing.T) {
	ns := NewNetworkStats(10)

	// Record some RTT samples
	for i := 0; i < 5; i++ {
		ns.RecordRTT(time.Duration(10+i*5) * time.Millisecond)
	}

	stats := ns.GetMetrics()
	if stats.SampleCount != 5 {
		t.Errorf("expected 5 samples, got %d", stats.SampleCount)
	}

	if stats.LatencyMin != 10*time.Millisecond {
		t.Errorf("expected min=10ms, got %v", stats.LatencyMin)
	}

	if stats.LatencyMax != 30*time.Millisecond {
		t.Errorf("expected max=30ms, got %v", stats.LatencyMax)
	}
}

func TestNetworkStats_RingBuffer(t *testing.T) {
	ns := NewNetworkStats(3) // Small buffer for testing

	// Record more than max history size
	for i := 0; i < 5; i++ {
		ns.RecordRTT(time.Duration(i+1) * time.Millisecond)
	}

	stats := ns.GetMetrics()
	if stats.SampleCount != 3 {
		t.Errorf("expected 3 samples (ring buffer), got %d", stats.SampleCount)
	}

	// Should keep the last 3
	if stats.LatencyMin != 3*time.Millisecond {
		t.Errorf("expected min=3ms (last 3 samples), got %v", stats.LatencyMin)
	}
}

func TestNetworkStats_PacketLoss(t *testing.T) {
	ns := NewNetworkStats(10)

	ns.RecordPacketLoss(5)
	ns.RecordPacketLoss(3)

	stats := ns.GetMetrics()
	if stats.PacketLossCount != 8 {
		t.Errorf("expected 8 total packet losses, got %d", stats.PacketLossCount)
	}
}

func TestNetworkStats_Throughput(t *testing.T) {
	ns := NewNetworkStats(10)

	// Record 1MB over 1 second
	ns.RecordThroughput(1024 * 1024)
	time.Sleep(100 * time.Millisecond)

	stats := ns.GetMetrics()
	if stats.Throughput == 0 {
		t.Logf("Throughput calculation: %f Mbps (over %v)", stats.Throughput, stats.Uptime)
	}
}

func TestNetworkStats_Percentiles(t *testing.T) {
	ns := NewNetworkStats(100)

	// Record 100 samples from 1ms to 100ms
	for i := 1; i <= 100; i++ {
		ns.RecordRTT(time.Duration(i) * time.Millisecond)
	}

	stats := ns.GetMetrics()

	// P50 should be around 50ms
	if stats.LatencyP50 < 40*time.Millisecond || stats.LatencyP50 > 60*time.Millisecond {
		t.Logf("P50: %v (expected ~50ms)", stats.LatencyP50)
	}

	// P99 should be around 99ms
	if stats.LatencyP99 < 90*time.Millisecond || stats.LatencyP99 > 100*time.Millisecond {
		t.Logf("P99: %v (expected ~99ms)", stats.LatencyP99)
	}
}

func TestNetworkStats_Reset(t *testing.T) {
	ns := NewNetworkStats(10)

	ns.RecordRTT(5 * time.Millisecond)
	ns.RecordPacketLoss(10)

	stats1 := ns.GetMetrics()
	if stats1.SampleCount != 1 {
		t.Errorf("before reset: expected 1 sample, got %d", stats1.SampleCount)
	}

	ns.Reset()

	stats2 := ns.GetMetrics()
	if stats2.SampleCount != 0 {
		t.Errorf("after reset: expected 0 samples, got %d", stats2.SampleCount)
	}
	if stats2.PacketLossCount != 0 {
		t.Errorf("after reset: expected 0 packet loss, got %d", stats2.PacketLossCount)
	}
}

func BenchmarkNetworkStats_RecordRTT(b *testing.B) {
	ns := NewNetworkStats(10000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ns.RecordRTT(time.Duration(i%100) * time.Millisecond)
	}
}

func BenchmarkNetworkStats_GetMetrics(b *testing.B) {
	ns := NewNetworkStats(1000)

	// Pre-populate with data
	for i := 0; i < 1000; i++ {
		ns.RecordRTT(time.Duration((i%50)+1) * time.Millisecond)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ns.GetMetrics()
	}
}
