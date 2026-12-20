package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"
)

// For account and guest, derive the write subject only from the current
// bearer. This lookup does not touch last-seen, lease expiry or consent.
func (s *Server) profileSubjectLocked(k tokenHash, now time.Time) (enrollment, *guestReceiverLease, bool) {
	if a, ok := s.sessions[k]; ok && now.Before(a.expires) {
		cur, live := s.byDevice[a.device]
		_, exists := s.data.Users[a.device.username].Devices[a.device.installation]
		if live && cur == k && exists {
			return a.device, nil, true
		}
	}
	if g := s.guestReceiver(k, now); g != nil {
		if cur, ok := s.guests.byID[g.id]; ok && cur == k {
			return enrollment{}, g, true
		}
	}
	return enrollment{}, nil, false
}

type profileReport struct {
	DeviceProfile
	GuestProof string `json:"guestProof,omitempty"`
}

func readProfileBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return nil, false
	}
	if m, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || m != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return nil, false
	}
	if r.ContentLength > maxProfileRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxProfileRequest+1))
	if len(b) > maxProfileRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return nil, false
	}
	if err != nil || !utf8.Valid(b) {
		w.WriteHeader(http.StatusBadRequest)
		return nil, false
	}
	return b, true
}

func readProfileReport(w http.ResponseWriter, r *http.Request) (profileReport, bool) {
	var out profileReport
	b, ok := readProfileBody(w, r)
	if !ok {
		return out, false
	}
	if !decodeProfileReport(b, &out) {
		w.WriteHeader(http.StatusBadRequest)
		return profileReport{}, false
	}
	p, valid := out.DeviceProfile.normalized()
	if !valid {
		w.WriteHeader(http.StatusBadRequest)
		return profileReport{}, false
	}
	out.DeviceProfile = p
	return out, true
}

// Sharing is not a diagnostic report: no probe, new data, guest lease or
// diagnostic write throttle is needed to make a device private again.
func (s *Server) handleProfileSharing(w http.ResponseWriter, r *http.Request) {
	k, ok := bearer(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	s.mu.RLock()
	_, guest, ok := s.profileSubjectLocked(k, s.now())
	s.mu.RUnlock()
	if !ok || guest != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, ok := readProfileBody(w, r)
	if !ok {
		return
	}
	change, ok := decodeProfileSharing(body)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out, status := s.applyProfileSharing(r, k, change)
	switch status {
	case http.StatusOK:
		writeJSON(w, out)
	case http.StatusForbidden:
		writeRiskBlocked(w)
	default:
		w.WriteHeader(status)
	}
}

func (s *Server) applyProfileSharing(r *http.Request, k tokenHash, change ProfileSharing) (ProfileSharing, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	e, guest, ok := s.profileSubjectLocked(k, now) // may have changed while reading the body
	if !ok || guest != nil {
		return ProfileSharing{}, http.StatusUnauthorized
	}
	a := s.sessions[k]
	if change.Enabled && s.guardRequestLocked(r, now, k, a) {
		return ProfileSharing{}, http.StatusForbidden
	}
	u := s.data.Users[e.username]
	d := u.Devices[e.installation]
	if change.Revision != d.ProfileSharing.Revision {
		return ProfileSharing{}, http.StatusConflict
	}
	if change.Enabled == d.ProfileSharing.Enabled {
		return d.ProfileSharing, http.StatusOK
	}
	if change.Enabled {
		if a.shareEnables == nil {
			a.shareEnables = rate.NewLimiter(rate.Every(minProfileChangeInterval), 3)
			s.sessions[k] = a
		}
		if !a.shareEnables.AllowN(now, 1) {
			return ProfileSharing{}, http.StatusTooManyRequests
		}
	}
	change.Revision++
	d.ProfileSharing = change
	u.Devices = maps.Clone(u.Devices)
	u.Devices[e.installation] = d
	if err := s.save(s.data.withUser(e.username, u)); err != nil {
		return ProfileSharing{}, http.StatusInternalServerError
	}
	return change, http.StatusOK
}

// An exact allowlist with unique keys also rules out client-supplied addresses,
// dates and device IDs. Reject trailing JSON, nulls and wrong value types.
func decodeProfileReport(b []byte, out *profileReport) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return false
	}
	fields := map[string]any{
		"type": &out.Type, "os": &out.OS, "osVersion": &out.OSVersion, "uuid": &out.UUID,
		"motherboard": &out.Motherboard, "cpu": &out.CPU, "gpu": &out.GPU,
		"nicMAC": &out.NICMAC, "memoryMiB": &out.MemoryMiB, "guestProof": &out.GuestProof,
	}
	for d.More() {
		k, err := d.Token()
		name, isKey := k.(string)
		dst, known := fields[name]
		if err != nil || !isKey || !known {
			return false
		}
		delete(fields, name)
		var v json.RawMessage
		if d.Decode(&v) != nil || bytes.Equal(v, []byte("null")) || json.Unmarshal(v, dst) != nil {
			return false
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

func (s *Server) handleDeviceProfile(w http.ResponseWriter, r *http.Request) {
	k, ok := bearer(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	s.mu.RLock()
	_, _, ok = s.profileSubjectLocked(k, s.now())
	s.mu.RUnlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	// Do not read potentially slow request bodies while holding the account lock.
	report, ok := readProfileReport(w, r)
	if !ok {
		return
	}
	status := s.applyProfileReport(k, report)
	w.WriteHeader(status)
}

func (s *Server) applyProfileReport(k tokenHash, report profileReport) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	e, g, ok := s.profileSubjectLocked(k, now) // recheck after body read, before commit
	if !ok {
		return http.StatusUnauthorized
	}
	change := func(v deviceInventory) (deviceInventory, error) { return v.withProfile(report.DeviceProfile, now) }
	var err error
	if g != nil {
		if !s.verifyGuestProfileLocked(g, k, report, now) {
			return http.StatusUnauthorized
		}
		err = s.guestDeviceBindings.updateInventory(g.idKey, change)
	} else {
		if report.GuestProof != "" {
			return http.StatusBadRequest
		}
		err = s.updateAccountInventoryLocked(e, change)
	}
	switch {
	case err == nil:
		return http.StatusNoContent
	case errors.Is(err, ErrBusy):
		return http.StatusTooManyRequests
	case errors.Is(err, ErrSession):
		return http.StatusUnauthorized
	default:
		return http.StatusInternalServerError
	}
}

type adminProfileDetail struct {
	Kind         string         `json:"kind"`
	ID           string         `json:"id"`
	LastActiveIP string         `json:"lastActiveIP,omitempty"`
	ReportedAt   *time.Time     `json:"reportedAt,omitempty"`
	Profile      *DeviceProfile `json:"profile,omitempty"`
}

func (s *Server) adminDeviceProfile(w http.ResponseWriter, r *http.Request) {
	kind, id := r.PathValue("kind"), r.PathValue("id")
	if r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !validDeviceID(id) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var v deviceInventory
	var found bool
	switch kind {
	case "account":
		s.mu.RLock()
		for _, user := range s.data.Users {
			for _, d := range user.Devices {
				if d.ID == id {
					v, found = inventoryValue(d.Inventory), true
					break
				}
			}
			if found {
				break
			}
		}
		s.mu.RUnlock()
	case "guest":
		v, found = s.guestDeviceBindings.inventoryForID(id)
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	out := adminProfileDetail{Kind: kind, ID: id, LastActiveIP: v.LastActiveIP, Profile: v.Profile}
	if v.ReportedAt > 0 {
		at := time.Unix(v.ReportedAt, 0).UTC()
		out.ReportedAt = &at
	}
	writeJSON(w, out)
}
