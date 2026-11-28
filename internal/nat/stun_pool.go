package nat

import (
	"context"
	"fmt"
	"net"
	"time"

	"golang.org/x/sync/errgroup"
)

// STUNPool manages parallel STUN server queries with voting and fast-fail timeout.
type STUNPool struct {
	servers []string
	timeout time.Duration
}

// NewSTUNPool creates a new STUN pool with the given servers and per-query timeout.
func NewSTUNPool(servers []string, timeout time.Duration) *STUNPool {
	if timeout <= 0 {
		timeout = 100 * time.Millisecond
	}
	return &STUNPool{
		servers: servers,
		timeout: timeout,
	}
}

// QueryParallel queries all STUN servers in parallel and returns the first successful result.
// Uses voting to select the most common public address if multiple servers return different results.
func (p *STUNPool) QueryParallel(ctx context.Context, conn *net.UDPConn) (ip string, port int, err error) {
	if len(p.servers) == 0 {
		return "", 0, fmt.Errorf("no STUN servers configured")
	}

	// Set total timeout
	ctx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()

	type result struct {
		ip   string
		port int
		err  error
	}

	results := make(chan result, len(p.servers))
	eg, egCtx := errgroup.WithContext(ctx)

	// Query each server in parallel
	for _, server := range p.servers {
		server := server // Capture for closure
		eg.Go(func() error {
			addr, err := ParseSTUNServer(server)
			if err != nil {
				results <- result{err: err}
				return nil
			}

			// Per-server timeout
			queryCtx, cancel := context.WithTimeout(egCtx, p.timeout)
			defer cancel()

			ip, port, err := queryWithContext(queryCtx, conn, addr)
			results <- result{ip: ip, port: port, err: err}
			return nil
		})
	}

	// Start goroutine to close results channel
	go func() {
		_ = eg.Wait()
		close(results)
	}()

	// Collect results with voting
	addresses := make(map[string]int) // IP -> count
	ports := make(map[int]int)        // port -> count
	var firstErr error

	for res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = res.err
			}
			continue
		}

		// Valid result
		if res.ip != "" && res.port > 0 {
			addresses[res.ip]++
			ports[res.port]++
		}
	}

	// Select most common address (voting)
	var bestIP string
	var bestIPCount int
	for ip, count := range addresses {
		if count > bestIPCount {
			bestIP = ip
			bestIPCount = count
		}
	}

	var bestPort int
	var bestPortCount int
	for port, count := range ports {
		if count > bestPortCount {
			bestPort = port
			bestPortCount = count
		}
	}

	if bestIP == "" || bestPort == 0 {
		return "", 0, fmt.Errorf("no valid STUN responses: %w", firstErr)
	}

	return bestIP, bestPort, nil
}

// Note: STUN server list should be provided by the server via RuntimeConfig.StunUrls.
// This ensures the client always uses the latest, most reliable STUN servers.
// STUNPool.QueryParallel() handles the parallel querying logic.

// queryWithContext queries a single STUN server with the given context.
func queryWithContext(ctx context.Context, conn *net.UDPConn, addr *net.UDPAddr) (string, int, error) {
	// Use existing Query function with timeout management
	done := make(chan struct{})
	var ip string
	var port int
	var err error

	go func() {
		ip, port, err = Query(conn, addr, 100*time.Millisecond)
		close(done)
	}()

	select {
	case <-done:
		return ip, port, err
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
}
