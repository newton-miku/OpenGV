package nat

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// NetworkStats tracks real-time network performance metrics
type NetworkStats struct {
	mu               sync.RWMutex
	rttHistory       []time.Duration // Ring buffer for RTT samples
	packetLossCount  int64
	bytesTransferred int64
	startTime        time.Time
	maxHistorySize   int
}

// NewNetworkStats creates a new network statistics tracker
func NewNetworkStats(maxHistorySize int) *NetworkStats {
	if maxHistorySize <= 0 {
		maxHistorySize = 300 // 5 minutes at 1 sample/sec
	}
	return &NetworkStats{
		rttHistory:     make([]time.Duration, 0, maxHistorySize),
		maxHistorySize: maxHistorySize,
		startTime:      time.Now(),
	}
}

// RecordRTT records a round-trip time measurement
func (ns *NetworkStats) RecordRTT(latency time.Duration) {
	ns.mu.Lock()
	defer ns.mu.Unlock()

	if len(ns.rttHistory) >= ns.maxHistorySize {
		ns.rttHistory = ns.rttHistory[1:]
	}
	ns.rttHistory = append(ns.rttHistory, latency)
}

// RecordPacketLoss records packet loss events
func (ns *NetworkStats) RecordPacketLoss(count int64) {
	ns.mu.Lock()
	defer ns.mu.Unlock()

	ns.packetLossCount += count
}

// RecordThroughput records bytes transferred
func (ns *NetworkStats) RecordThroughput(bytes int64) {
	ns.mu.Lock()
	defer ns.mu.Unlock()

	ns.bytesTransferred += bytes
}

// AggregatedStats represents aggregated network statistics
type AggregatedStats struct {
	LatencyMin      time.Duration
	LatencyMax      time.Duration
	LatencyAvg      time.Duration
	LatencyP50      time.Duration
	LatencyP99      time.Duration
	Jitter          time.Duration
	PacketLossCount int64
	Throughput      float64 // Mbps
	Uptime          time.Duration
	SampleCount     int
}

// GetMetrics returns aggregated network statistics
func (ns *NetworkStats) GetMetrics() AggregatedStats {
	ns.mu.RLock()
	defer ns.mu.RUnlock()

	stats := AggregatedStats{
		PacketLossCount: ns.packetLossCount,
		Uptime:          time.Since(ns.startTime),
		SampleCount:     len(ns.rttHistory),
	}

	if len(ns.rttHistory) == 0 {
		return stats
	}

	// Sort for percentile calculation
	sorted := make([]time.Duration, len(ns.rttHistory))
	copy(sorted, ns.rttHistory)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i] < sorted[j]
	})

	// Calculate min, max, avg
	stats.LatencyMin = sorted[0]
	stats.LatencyMax = sorted[len(sorted)-1]

	var sum time.Duration
	for _, rtt := range ns.rttHistory {
		sum += rtt
	}
	stats.LatencyAvg = sum / time.Duration(len(ns.rttHistory))

	// Percentiles
	p50Idx := len(sorted) / 2
	p99Idx := len(sorted) * 99 / 100
	if p99Idx >= len(sorted) {
		p99Idx = len(sorted) - 1
	}

	stats.LatencyP50 = sorted[p50Idx]
	stats.LatencyP99 = sorted[p99Idx]

	// Jitter (standard deviation approximation using sorted list)
	jitterAccum := int64(0)
	for i := 1; i < len(sorted); i++ {
		diff := sorted[i] - sorted[i-1]
		if diff < 0 {
			diff = -diff
		}
		jitterAccum += int64(diff)
	}
	if len(sorted) > 1 {
		stats.Jitter = time.Duration(jitterAccum / int64(len(sorted)-1))
	}

	// Throughput (bytes to Mbps)
	if stats.Uptime > 0 {
		throughputBytes := float64(ns.bytesTransferred) / stats.Uptime.Seconds()
		stats.Throughput = throughputBytes * 8 / 1_000_000 // Convert to Mbps
	}

	return stats
}

// Reset clears all statistics
func (ns *NetworkStats) Reset() {
	ns.mu.Lock()
	defer ns.mu.Unlock()

	ns.rttHistory = ns.rttHistory[:0]
	ns.packetLossCount = 0
	ns.bytesTransferred = 0
	ns.startTime = time.Now()
}

// String returns a human-readable summary
func (stats AggregatedStats) String() string {
	return fmt.Sprintf("NetworkStats Report:\n  Latency: min=%s, avg=%s, max=%s, p99=%s\n  Jitter: %s\n  Packet Loss: %d packets\n  Throughput: %.1f Mbps\n  Uptime: %s\n  Samples: %d",
		stats.LatencyMin, stats.LatencyAvg, stats.LatencyMax, stats.LatencyP99, stats.Jitter,
		stats.PacketLossCount, stats.Throughput, stats.Uptime, stats.SampleCount)
}
