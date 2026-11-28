package account

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

func checkAdmissionDay(t *testing.T, got dailyAdmissionDay, date string, count any, partial, capped bool) {
	t.Helper()
	var value any
	if got.Count != nil {
		value = *got.Count
	}
	if got.Date != date || value != count || got.Partial != partial || got.Capped != capped {
		t.Fatalf("day %s: count=%v partial=%v capped=%v; want %s, %v, %v, %v",
			got.Date, value, got.Partial, got.Capped, date, count, partial, capped)
	}
}

func TestAdmissionDailyCalendarAndCoverage(t *testing.T) {
	var d admissionDaily
	start := time.Date(2024, 2, 29, 4, 30, 0, 0, time.UTC) // 12:30 UTC+8
	midnight := time.Date(2024, 2, 29, 16, 0, 0, 0, time.UTC)
	const a, b = "100000001", "100000002"
	d.record(start, a) // A zero-value counter is unobserved until start.
	checkAdmissionDay(t, d.snapshot(start).Today, "2024-02-29", nil, false, false)
	d.start(start.In(time.FixedZone("other", -5*60*60)))
	d.start(start.Add(-24 * time.Hour)) // A repeated start must not backfill history.
	d.record(start.Add(-time.Nanosecond), b)
	for _, invalid := range []string{"", "private-token", "012345678"} {
		d.record(start, invalid)
	}
	out := d.snapshot(start)
	if out.Timezone != "UTC+08:00" || out.StartedAt != start {
		t.Fatalf("snapshot timezone/start: %q, %v; want UTC+08:00, %v (UTC)", out.Timezone, out.StartedAt, start)
	}
	checkAdmissionDay(t, out.Today, "2024-02-29", 0, true, false)
	checkAdmissionDay(t, out.Yesterday, "2024-02-28", nil, false, false)
	d.record(start, a)
	d.record(start.Add(time.Hour), a)
	d.record(midnight.Add(-time.Nanosecond), b)
	checkAdmissionDay(t, d.snapshot(midnight.Add(-time.Nanosecond)).Today, "2024-02-29", 2, true, false)
	out = d.snapshot(start.Add(-time.Nanosecond)) // Even on the same date, before startup is unknown.
	checkAdmissionDay(t, out.Today, "2024-02-29", nil, false, false)
	checkAdmissionDay(t, out.Yesterday, "2024-02-28", nil, false, false)

	out = d.snapshot(midnight)
	checkAdmissionDay(t, out.Today, "2024-03-01", 0, false, false)
	checkAdmissionDay(t, out.Yesterday, "2024-02-29", 2, true, false)
	d.record(midnight, a) // A genuinely new grant may count the same ID on another date.
	checkAdmissionDay(t, d.snapshot(midnight).Today, "2024-03-01", 1, false, false)

	later := midnight.AddDate(0, 0, 20)
	out = d.snapshot(later)
	checkAdmissionDay(t, out.Today, "2024-03-21", 0, false, false)
	checkAdmissionDay(t, out.Yesterday, "2024-03-20", 0, false, false)
	d.record(midnight, b) // A rewind cannot evict the newer window or recreate old counts.
	out = d.snapshot(midnight)
	checkAdmissionDay(t, out.Today, "2024-03-01", nil, false, false)
	checkAdmissionDay(t, out.Yesterday, "2024-02-29", nil, false, false)
	d.record(later.Add(-time.Second), b) // The retained previous day still accepts observations.
	checkAdmissionDay(t, d.snapshot(later).Yesterday, "2024-03-20", 1, false, false)
}

func TestAdmissionDailyCapIsPerDay(t *testing.T) {
	var d admissionDaily
	now := time.Date(2026, 6, 30, 16, 0, 0, 0, time.UTC) // startup exactly at local midnight
	d.start(now)
	for i := range dailyAdmissionLimit {
		d.record(now, strconv.Itoa(100000000+i))
	}
	d.record(now, "100000000") // A duplicate at the exact limit is not an overflow.
	checkAdmissionDay(t, d.snapshot(now).Today, "2026-07-01", dailyAdmissionLimit, false, false)
	for i := range 5 {
		d.record(now, strconv.Itoa(100000000+dailyAdmissionLimit+i))
	}
	checkAdmissionDay(t, d.snapshot(now).Today, "2026-07-01", dailyAdmissionLimit, false, true)
	next := now.AddDate(0, 0, 1)
	d.record(next, "100000000") // First access after midnight can be a write, not a read.
	out := d.snapshot(next)
	checkAdmissionDay(t, out.Today, "2026-07-02", 1, false, false)
	checkAdmissionDay(t, out.Yesterday, "2026-07-01", dailyAdmissionLimit, false, true)
	d.record(next.AddDate(0, 0, 7), "100000000")
	out = d.snapshot(next.AddDate(0, 0, 7))
	checkAdmissionDay(t, out.Today, "2026-07-09", 1, false, false)
	checkAdmissionDay(t, out.Yesterday, "2026-07-08", 0, false, false)
}

func TestAdmissionDailyConcurrentSnapshots(t *testing.T) {
	var d admissionDaily
	now := time.Date(2025, 6, 1, 8, 0, 0, 0, time.UTC)
	d.start(now)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			for range 4 {
				d.record(now, strconv.Itoa(100000000+i))
				_ = d.snapshot(now)
			}
		})
	}
	wg.Wait()
	checkAdmissionDay(t, d.snapshot(now).Today, "2025-06-01", 32, true, false)
}
