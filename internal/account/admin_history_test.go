package account

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func testHistoryGauges(account, guest, active, signal float64) (v [historyGaugeCount]*float64) {
	v[historyOnline] = historyNumber(account + guest)
	v[historyAccounts] = historyNumber(account)
	v[historyGuests] = historyNumber(guest)
	v[historyActive] = historyNumber(active)
	v[historySignals] = historyNumber(signal)
	return v
}

func mustRecordHistory(t *testing.T, m *metricHistory, at time.Time, v [historyGaugeCount]*float64, http adminOpCounts, covered bool) {
	t.Helper()
	if err := m.record(at, v, http, covered); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryHourlyRestartAndGaps(t *testing.T) {
	base := time.Date(2026, 11, 26, 11, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "history")
	var m metricHistory
	if err := m.load(dir, base); err != nil {
		t.Fatal(err)
	}
	first := testHistoryGauges(1, 1, 0, 1)
	first[historyCPU] = historyNumber(8)
	var requests adminOpCounts
	requests.add(400, 20*time.Millisecond)
	mustRecordHistory(t, &m, base.Add(time.Minute), first, requests, true)
	mustRecordHistory(t, &m, base.Add(time.Minute+time.Second), testHistoryGauges(999, 0, 0, 0), adminOpCounts{}, true)
	if info, err := os.Stat(filepath.Join(dir, base.Format(historyFileLayout))); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("history permissions: info=%v err=%v", info, err)
	}
	var resumed metricHistory
	if err := resumed.load(dir, base.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	mustRecordHistory(t, &resumed, base.Add(time.Minute), testHistoryGauges(999, 0, 0, 0), adminOpCounts{}, true)
	second := testHistoryGauges(4, 0, 2, 3)
	requests = adminOpCounts{}
	for range 3 {
		requests.add(503, 40*time.Millisecond)
	}
	mustRecordHistory(t, &resumed, base.Add(4*time.Minute), second, requests, true)
	end := base.Add(2*time.Hour + time.Minute)
	mustRecordHistory(t, &resumed, end, testHistoryGauges(0, 0, 0, 0), adminOpCounts{}, false)
	got := resumed.snapshot(end, 3)
	if got.CollectionError || got.LastSampleAt == nil || !got.LastSampleAt.Equal(end) || len(got.Buckets) != 3 {
		t.Fatalf("bad envelope: %+v", got)
	}
	h := got.Buckets[0]
	if h.Samples != 2 || h.OnlineDevices == nil || *h.OnlineDevices != (historyGauge{N: 2, Avg: 3, Max: 4, Last: 4}) ||
		h.ActiveRemoteSessions == nil || *h.ActiveRemoteSessions != (historyGauge{N: 2, Avg: 1, Max: 2, Last: 2}) ||
		h.CPUPercent == nil || *h.CPUPercent != (historyGauge{N: 1, Avg: 8, Max: 8, Last: 8}) {
		t.Fatalf("wrong hourly gauges: %+v", h)
	}
	if h.HTTP == nil || h.HTTP.Requests != 4 || h.HTTP.ClientErrors != 1 || h.HTTP.ServerErrors != 3 ||
		h.HTTP.Minutes != 2 || h.HTTP.AvgLatencyMs == nil || *h.HTTP.AvgLatencyMs != 35 {
		t.Fatalf("hourly HTTP weighting: %+v", h.HTTP)
	}
	if gap := got.Buckets[1]; !reflect.DeepEqual(gap, historyBucket{At: base.Add(time.Hour)}) {
		t.Fatalf("unobserved hour must be a gap: %+v", gap)
	}
	if zero := got.Buckets[2]; zero.Samples != 1 || zero.OnlineDevices == nil || zero.OnlineDevices.Last != 0 || zero.HTTP != nil {
		t.Fatalf("observed zero or partial HTTP: %+v", zero)
	}
}

func TestHistoryPrunesOnlyExpiredHourlyFiles(t *testing.T) {
	base := time.Date(2026, 11, 26, 11, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "history")
	var before metricHistory
	old := historyCutoff(base).Add(-time.Hour)
	if err := before.load(dir, old); err != nil {
		t.Fatal(err)
	}
	mustRecordHistory(t, &before, old.Add(time.Minute), testHistoryGauges(5, 0, 0, 0), adminOpCounts{}, true)
	kept := historyCutoff(base)
	mustRecordHistory(t, &before, kept.Add(time.Minute), testHistoryGauges(4, 0, 0, 0), adminOpCounts{}, true)
	broken := filepath.Join(dir, base.Format(historyFileLayout))
	unrelated := filepath.Join(dir, "unrelated-note.txt")
	for _, path := range []string{broken, unrelated} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var after metricHistory
	if err := after.load(dir, base); err != nil {
		t.Fatal(err)
	}
	if err := after.prune(base); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, old.Format(historyFileLayout))); !os.IsNotExist(err) {
		t.Fatalf("expired file still present: %v", err)
	}
	if err := after.record(base.Add(time.Minute), testHistoryGauges(0, 0, 0, 0), adminOpCounts{}, false); err == nil {
		t.Fatal("overwrote a corrupt file")
	}
	for _, path := range []string{broken, unrelated} {
		if body, err := os.ReadFile(path); err != nil || string(body) != "fixture" {
			t.Fatalf("not preserved: %s: %v", path, err)
		}
	}
	snap := after.snapshot(base, historyRetentionHours)
	if !snap.CollectionError || snap.UnreadableHours != 1 || snap.Buckets[0].Samples != 1 || snap.Buckets[len(snap.Buckets)-1].Samples != 0 {
		t.Fatal("wrong retention or unreadable-file status")
	}
}

func TestHistoryHTTPCoverageRespectsProcessRestart(t *testing.T) {
	base := time.Date(2026, 11, 26, 11, 0, 0, 0, time.UTC)
	var ops adminOps
	ops.start(base.Add(time.Second))
	ops.finish(base.Add(10*time.Second), time.Millisecond, 502, adminOpEvent{})
	if _, ok := ops.completedHistoryMinute(base); ok {
		t.Fatal("partial restart minute recorded as complete")
	}
	if c, ok := ops.completedHistoryMinute(base.Add(time.Minute)); !ok || c.requests != 0 {
		t.Fatalf("idle minute: %+v, %v", c, ok)
	}
	ops.finish(base.Add(2*time.Minute), time.Millisecond, 204, adminOpEvent{})
	if c, ok := ops.completedHistoryMinute(base.Add(2 * time.Minute)); !ok || c.requests != 1 {
		t.Fatalf("busy minute: %+v, %v", c, ok)
	}
	ops.finish(base.Add(62*time.Minute), time.Millisecond, 500, adminOpEvent{})
	if _, ok := ops.completedHistoryMinute(base.Add(2 * time.Minute)); ok {
		t.Fatal("reused ring slot yields synthetic zero")
	}
}

func TestAdminHistoryAuthorizationAndRange(t *testing.T) {
	s, token := newAdminActivityTestServer(t)
	cases := []struct {
		query, token string
		status, size int
	}{
		{"", "", 401, 0}, {"?hours=0", "", 401, 0},
		{"", token, 200, 24}, {"?hours=1", token, 200, 1}, {"?hours=720", token, 200, 720},
		{"?hours=0", token, 400, 0}, {"?hours=721", token, 400, 0},
		{"?hours=1&hours=2", token, 400, 0}, {"?hours=1&extra=1", token, 400, 0},
		{"?hours=hello", token, 400, 0}, {"?hours=01", token, 400, 0}, {"?unknown=1", token, 400, 0},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/v1/admin/history"+c.query, nil)
		if c.token != "" {
			r.Header.Set("Authorization", "Bearer "+c.token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%q: status=%d cache=%q", c.query, w.Code, w.Header().Get("Cache-Control"))
		}
		if w.Code == http.StatusOK {
			var out historySnapshot
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Buckets) != c.size || out.LastSampleAt != nil ||
				out.IntervalSeconds != 60 || out.BucketSeconds != 3600 || out.RetentionHours != 720 || out.Collecting || out.CollectionError ||
				!reflect.DeepEqual(out.Buckets[c.size-1], historyBucket{At: s.now().UTC().Truncate(time.Hour)}) {
				t.Fatalf("%q: wrong empty history, err=%v", c.query, err)
			}
		}
	}
}
