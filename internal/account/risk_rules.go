package account

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	riskRulesFile      = "risk-rules.json"
	riskRulesVersion   = 1
	maxRiskRules       = 4096
	maxRiskReasonRunes = 256
)

var (
	errInvalidRiskRule   = errors.New("invalid access rule")
	errDuplicateRiskRule = errors.New("duplicate access rule")
	errMissingRiskRule   = errors.New("access rule not found")
	errRiskRulesFull     = errors.New("access rule capacity reached")
	errRiskDenied        = errors.New("access restricted")
)

type riskRule struct {
	ID        string       `json:"id"`
	Kind      string       `json:"kind"`
	Value     string       `json:"value"`
	Reason    string       `json:"reason,omitempty"`
	CreatedAt time.Time    `json:"createdAt"`
	ExpiresAt *time.Time   `json:"expiresAt,omitempty"`
	prefix    netip.Prefix // compiled at admission/restoration, never supplied by a client
}
type riskList struct {
	Rules []riskRule `json:"rules"`
}
type riskInput struct {
	Kind, Value, Reason string
	ExpiresAt           *time.Time
}

// The directory mutex orders policy changes against enrollment, lease renewals
// and pairing decisions. Published slices and their rows are immutable.
type riskRuleStore struct {
	path  string
	rules []riskRule
}

func validRiskID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func canonicalRiskIP(s string) (string, netip.Prefix, bool) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return a.String(), netip.PrefixFrom(a, a.BitLen()), true
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return "", netip.Prefix{}, false
	}
	// The IPv4-mapped /96 subtree denotes IPv4 TCP peers. A shorter prefix
	// denotes an IPv6 network, not a fabricated IPv4 address range.
	if a := p.Addr(); a.Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(a.Unmap(), p.Bits()-96)
	}
	p = p.Masked()
	value := p.String()
	if p.IsSingleIP() {
		value = p.Addr().String()
	}
	return value, p, true
}

func normalizeRiskRule(in riskInput, created time.Time) (riskRule, bool) {
	row := riskRule{Kind: in.Kind, Reason: strings.TrimSpace(in.Reason), CreatedAt: created.UTC()}
	if created.IsZero() || !utf8.ValidString(in.Reason) || strings.IndexFunc(in.Reason, unicode.IsControl) >= 0 || utf8.RuneCountInString(row.Reason) > maxRiskReasonRunes {
		return riskRule{}, false
	}
	if in.ExpiresAt != nil {
		t := in.ExpiresAt.UTC()
		if !created.Before(t) {
			return riskRule{}, false
		}
		row.ExpiresAt = &t
	}
	switch in.Kind {
	case "account":
		v, ok := normalizeUsername(in.Value)
		if !ok {
			return riskRule{}, false
		}
		row.Value = v
	case "device": // Exactly nine ASCII digits, never a number or whitespace-padded label.
		if len(in.Value) != 9 {
			return riskRule{}, false
		}
		for i := range len(in.Value) {
			if in.Value[i] < '0' || in.Value[i] > '9' {
				return riskRule{}, false
			}
		}
		row.Value = in.Value
	case "ip":
		v, p, ok := canonicalRiskIP(in.Value)
		if !ok {
			return riskRule{}, false
		}
		row.Value, row.prefix = v, p
	default:
		return riskRule{}, false
	}
	return row, true
}

// Decode one exact, case-sensitive object. Reject duplicate/unknown keys,
// nulls (except the documented optional expiry) and trailing JSON.
func decodeRiskFields(body []byte, fields map[string]any) bool {
	if !utf8.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return false
	}
	for d.More() {
		k, err := d.Token()
		name, is := k.(string)
		dst, ok := fields[name]
		if err != nil || !is || !ok {
			return false
		}
		delete(fields, name)
		var raw json.RawMessage
		if d.Decode(&raw) != nil || (name != "expiresAt" && bytes.Equal(raw, []byte("null"))) || json.Unmarshal(raw, dst) != nil {
			return false
		}
	}
	if t, err = d.Token(); err != nil || t != json.Delim('}') {
		return false
	}
	return d.Decode(new(json.RawMessage)) == io.EOF
}

func openRiskRuleStore(path string) (riskRuleStore, error) {
	store := riskRuleStore{path: path, rules: []riskRule{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return riskRuleStore{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxDirectorySize+1))
	if err != nil {
		return riskRuleStore{}, err
	}
	var ver int
	var rows []json.RawMessage
	if len(b) > maxDirectorySize || !decodeRiskFields(b, map[string]any{"version": &ver, "rules": &rows}) || ver != riskRulesVersion || rows == nil || len(rows) > maxRiskRules {
		return riskRuleStore{}, errInvalidRiskRule
	}
	ids := make(map[string]bool, len(rows))
	keys := make(map[[2]string]bool, len(rows))
	for _, b := range rows {
		var in riskInput
		var id string
		var created time.Time
		if !decodeRiskFields(b, map[string]any{"kind": &in.Kind, "value": &in.Value, "reason": &in.Reason, "expiresAt": &in.ExpiresAt, "createdAt": &created, "id": &id}) {
			return riskRuleStore{}, errInvalidRiskRule
		}
		row, ok := normalizeRiskRule(in, created)
		key := [2]string{row.Kind, row.Value}
		if !ok || !validRiskID(id) || row.Value != in.Value || row.Reason != in.Reason || ids[id] || keys[key] {
			return riskRuleStore{}, errInvalidRiskRule
		}
		row.ID = id
		ids[id], keys[key] = true, true
		store.rules = append(store.rules, row)
	}
	return store, nil
}

func (s *riskRuleStore) commit(next []riskRule) error {
	b, err := json.Marshal(struct {
		Version int        `json:"version"`
		Rules   []riskRule `json:"rules"`
	}{riskRulesVersion, next})
	if err != nil {
		return err
	}
	if len(b) > maxDirectorySize {
		return errRiskRulesFull
	}
	if err = writePrivateFile(s.path, b, ".risk-rules-*.tmp"); err != nil {
		return err
	}
	s.rules = next
	return nil
}
func (s *riskRuleStore) create(in riskInput, now time.Time) (riskRule, error) {
	row, ok := normalizeRiskRule(in, now)
	if !ok {
		return riskRule{}, errInvalidRiskRule
	}
	for _, r := range s.rules {
		if r.Kind == row.Kind && r.Value == row.Value {
			return riskRule{}, errDuplicateRiskRule
		}
	}
	if len(s.rules) >= maxRiskRules {
		return riskRule{}, errRiskRulesFull
	}
	var raw [16]byte
	for {
		rand.Read(raw[:])
		row.ID = hex.EncodeToString(raw[:])
		if !slices.ContainsFunc(s.rules, func(r riskRule) bool { return r.ID == row.ID }) {
			break
		}
	}
	if err := s.commit(append(slices.Clip(s.rules), row)); err != nil {
		return riskRule{}, err
	}
	return row, nil
}
func (s *riskRuleStore) remove(id string) error {
	i := slices.IndexFunc(s.rules, func(r riskRule) bool { return r.ID == id })
	if i < 0 {
		return errMissingRiskRule
	}
	next := make([]riskRule, 0, len(s.rules)-1)
	next = append(next, s.rules[:i]...)
	next = append(next, s.rules[i+1:]...)
	return s.commit(next)
}

type riskSubject struct {
	account, device string
	peer            netip.Addr
}

// Each active rule is independent (OR). A missing required peer blocks only
// while an active IP policy exists, so an empty or expired list changes nothing.
func (s *riskRuleStore) denied(now time.Time, sub riskSubject, requirePeer bool) bool {
	for _, r := range s.rules {
		if r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) {
			continue
		}
		switch r.Kind {
		case "ip":
			if (!sub.peer.IsValid() && requirePeer) || r.prefix.Contains(sub.peer) {
				return true
			}
		case "account":
			if sub.account == r.Value {
				return true
			}
		case "device":
			if sub.device == r.Value {
				return true
			}
		}
	}
	return false
}
