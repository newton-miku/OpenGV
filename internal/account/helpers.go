package account

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"golang.org/x/time/rate"
)

// readJSON reads and decodes a JSON request body with size limit.
func readJSON(r *http.Request, out interface{}) error {
	if r.ContentLength < 0 || r.ContentLength > maxRequest {
		return fmt.Errorf("request body too large")
	}
	return json.NewDecoder(io.LimitReader(r.Body, maxRequest+1)).Decode(out)
}

// readAccountJSON reads JSON from request body with size limit and writes error if unsuccessful.
// Returns false if read failed, true if successful.
func readAccountJSON(w http.ResponseWriter, r *http.Request, out interface{}, limit int64) bool {
	if r.ContentLength > limit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return false
	}
	if r.ContentLength < 0 || json.NewDecoder(io.LimitReader(r.Body, limit+1)).Decode(out) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	return true
}

// writeJSON encodes and writes a JSON response.
func writeJSON(w http.ResponseWriter, out interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(out)
}

// readNewlineJSON reads newline-delimited JSON from reader.
func readNewlineJSON(r io.Reader, out interface{}) error {
	return json.NewDecoder(r).Decode(out)
}

// writeNewlineJSON writes newline-delimited JSON to writer.
func writeNewlineJSON(w io.Writer, out interface{}) error {
	encoder := json.NewEncoder(w)
	return encoder.Encode(out)
}

// loginPeer extracts peer identifier from remote address (IP only, no port).
func loginPeer(remoteAddr string) string {
	if remoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		// If no port, use whole address
		return remoteAddr
	}
	return host
}

// allowLogin checks rate limit for login attempts on a peer/account combination.
func (s *Server) allowLogin(peer, account string, now time.Time) bool {
	key := account + "|" + peer
	if s.loginLimits == nil {
		s.loginLimits = make(map[string]loginBucket)
	}
	bucket, exists := s.loginLimits[key]

	// Clean up stale buckets (older than 10 minutes)
	if exists && now.Sub(bucket.when) > 10*time.Minute {
		delete(s.loginLimits, key)
		exists = false
	}

	if !exists {
		// Create new bucket: 4 attempts per 10 seconds
		bucket = loginBucket{
			limiter: rate.NewLimiter(rate.Every(10*time.Second/8), 8),
			when:    now,
		}
	}

	bucket.when = now
	s.loginLimits[key] = bucket

	return bucket.limiter.Allow()
}

// allowLoginBucket checks rate limit for a specific bucket (for guest login).
func allowLoginBucket(buckets map[string]loginBucket, peer string, now time.Time, interval rate.Limit, burst int) bool {
	if buckets == nil {
		return false
	}
	bucket, exists := buckets[peer]
	if !exists {
		bucket = loginBucket{
			limiter: rate.NewLimiter(interval, burst),
			seen:    now,
		}
		buckets[peer] = bucket
	}
	bucket.seen = now
	buckets[peer] = bucket
	return bucket.limiter.AllowN(now, 1)
}
