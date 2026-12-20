package account

import (
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"
)

// ProfileSharing is a preference of one account enrollment. Revision orders
// directory polls and explicit changes; a late enable cannot undo a withdrawal.
// The zero value (including all pre-feature enrollments) is private.
type ProfileSharing struct {
	Enabled  bool   `json:"enabled"`
	Revision uint64 `json:"revision"`
}

// Both change requests and receipts require an explicit choice and revision.
// In particular, the zero value of an omitted boolean is NOT a withdrawal.
func decodeProfileSharing(body []byte) (ProfileSharing, bool) {
	var value ProfileSharing
	fields := map[string]any{"enabled": &value.Enabled, "revision": &value.Revision}
	ok := decodeRiskFields(body, fields) && len(fields) == 0
	return value, ok
}

// SharedDeviceProfile is the complete directory wire allowlist. In particular
// it never embeds DeviceProfile, deviceInventory or any enrollment metadata.
type SharedDeviceProfile struct {
	Type        string `json:"type,omitempty"`
	OS          string `json:"os,omitempty"`
	OSVersion   string `json:"osVersion,omitempty"`
	Motherboard string `json:"motherboard,omitempty"`
	CPU         string `json:"cpu,omitempty"`
	GPU         string `json:"gpu,omitempty"`
	MemoryMiB   uint64 `json:"memoryMiB,omitempty"`
}

// Descriptions come from the reporting machine. Suppress labels containing
// recognizable identifiers even when pasted into an allowed field. Keep
// normal version numbers (including Windows builds) and model names intact.
var profileIdentifier = regexp.MustCompile(`(?i)[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}|` +
	`([a-f0-9]{2}[:-]){5}[a-f0-9]{2}|([a-f0-9]{4}\.){2}[a-f0-9]{4}|\b[a-f0-9]{12}\b|\b[a-f0-9]{32}\b`)
var profileIPv4 = regexp.MustCompile(`([0-9]+\.){3}[0-9]+`)

func sharedProfileText(s string) string {
	if len(s) > profileTextBytes || (len(s) >= 12 && profileIdentifier.MatchString(s)) {
		return ""
	}
	// Full and compressed IPv6, including scoped and bracketed addresses.
	if strings.Contains(s, "::") || strings.Count(s, ":") >= 7 {
		return ""
	}
	if strings.Count(s, ".") >= 3 {
		for _, word := range profileIPv4.FindAllString(s, -1) {
			if _, err := netip.ParseAddr(word); err == nil {
				return ""
			}
		}
	}
	// JSON escaping can expand a 128-byte label sixfold. Keep even a full
	// directory (including escaped device names) inside older clients' 64 KiB:
	// each row has 2048 bytes for 5 labels, a name (up to 768) and metadata.
	if strings.ContainsAny(s, "<>&\"\\\u2028\u2029") {
		if encoded, _ := json.Marshal(s); len(encoded) > 160 {
			return ""
		}
	}
	return s
}

func (p SharedDeviceProfile) sanitized() SharedDeviceProfile {
	p.OS = sharedProfileText(p.OS)
	p.OSVersion = sharedProfileText(p.OSVersion)
	p.CPU = sharedProfileText(p.CPU)
	p.GPU = sharedProfileText(p.GPU)
	p.Motherboard = sharedProfileText(p.Motherboard)
	return p
}

// Project on read from the last accepted report. No second copy to get out
// of sync with a partial replacement, a failed write or an opt-out.
func (d storedDevice) sharedProfile() *SharedDeviceProfile {
	if !d.ProfileSharing.Enabled || d.Inventory == nil || d.Inventory.Profile == nil {
		return nil
	}
	p := d.Inventory.Profile
	out := SharedDeviceProfile{
		Type: p.Type, OS: p.OS, OSVersion: p.OSVersion, CPU: p.CPU, GPU: p.GPU,
		Motherboard: p.Motherboard, MemoryMiB: p.MemoryMiB,
	}.sanitized()
	if out == (SharedDeviceProfile{}) {
		return nil
	}
	return &out
}

// SharedProfile returns a detached display-only value, never a reference to
// the original report. A missing, empty or noncanonical summary has no view.
func (d Device) SharedProfile() *DeviceProfile {
	p := d.Profile
	if p == nil || p.sanitized() != *p {
		return nil
	}
	out := DeviceProfile{
		Type: p.Type, OS: p.OS, OSVersion: p.OSVersion, CPU: p.CPU, GPU: p.GPU,
		Motherboard: p.Motherboard, MemoryMiB: p.MemoryMiB,
	}
	if normalized, ok := out.normalized(); !ok || normalized != out {
		return nil
	}
	return &out
}
