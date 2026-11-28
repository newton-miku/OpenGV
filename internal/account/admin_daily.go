package account

import (
	"sync"
	"time"
)

const (
	dailyAdmissionTimezone = "UTC+08:00"
	dailyAdmissionLimit    = maxAccounts * MaxDevices
)

var dailyAdmissionZone = time.FixedZone(dailyAdmissionTimezone, 8*60*60)

type dailyAdmissionDay struct {
	Date    string `json:"date"`
	Count   *int   `json:"count"` // nil means unobserved, not zero admissions.
	Partial bool   `json:"partial"`
	Capped  bool   `json:"capped"` // Count is a lower bound once another distinct ID was seen.
}

type dailyAdmissionSnapshot struct {
	Timezone  string            `json:"timezone"`
	StartedAt time.Time         `json:"startedAt"`
	Today     dailyAdmissionDay `json:"today"`
	Yesterday dailyAdmissionDay `json:"yesterday"`
}

type admissionBucket struct {
	ids    map[string]struct{}
	capped bool
}

// Only first-time broker grants are observed. The two sets contain public
// controller device IDs, never tokens, media activity, or ongoing grants.
type admissionDaily struct {
	mu                sync.Mutex
	startedAt         time.Time
	latestDay         time.Time // high-water mark: a clock rewind must not recreate an evicted set
	current, previous admissionBucket
}

func admissionMidnight(t time.Time) time.Time {
	y, m, d := t.In(dailyAdmissionZone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, dailyAdmissionZone)
}

func (d *admissionDaily) start(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.startedAt.IsZero() && !now.IsZero() {
		d.startedAt = now.UTC()
		d.latestDay = admissionMidnight(now)
	}
}

// Caller holds d.mu. Advancing by multiple days discards both old sets at once.
func (d *admissionDaily) bucketLocked(day time.Time) *admissionBucket {
	if day.After(d.latestDay) {
		d.previous = admissionBucket{}
		if day.AddDate(0, 0, -1).Equal(d.latestDay) {
			d.previous = d.current
		}
		d.current = admissionBucket{}
		d.latestDay = day
	}
	switch {
	case day.Equal(d.latestDay):
		return &d.current
	case day.Equal(d.latestDay.AddDate(0, 0, -1)):
		return &d.previous
	default:
		return nil
	}
}

func (d *admissionDaily) record(now time.Time, id string) {
	if !validDeviceID(id) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.startedAt.IsZero() || now.Before(d.startedAt) {
		return
	}
	b := d.bucketLocked(admissionMidnight(now))
	if b == nil || b.capped {
		return
	}
	if _, seen := b.ids[id]; seen {
		return
	}
	if len(b.ids) >= dailyAdmissionLimit {
		b.capped = true
		return
	}
	if b.ids == nil {
		b.ids = make(map[string]struct{})
	}
	b.ids[id] = struct{}{}
}

func (d *admissionDaily) snapshot(now time.Time) dailyAdmissionSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	day := admissionMidnight(now)
	read := func(day time.Time) dailyAdmissionDay {
		out := dailyAdmissionDay{Date: day.Format(time.DateOnly)}
		if d.startedAt.IsZero() || now.Before(d.startedAt) || !d.startedAt.Before(day.AddDate(0, 0, 1)) {
			return out
		}
		if b := d.bucketLocked(day); b != nil {
			n := len(b.ids)
			out.Count, out.Partial, out.Capped = &n, d.startedAt.After(day), b.capped
		}
		return out
	}
	return dailyAdmissionSnapshot{
		Timezone: dailyAdmissionTimezone, StartedAt: d.startedAt,
		Today: read(day), Yesterday: read(day.AddDate(0, 0, -1)),
	}
}
