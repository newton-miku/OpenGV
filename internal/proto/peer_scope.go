package proto

// AssistRestriction decodes the optional limitedAssist member of a peer
// report. Omission is the legacy full-control shape. A literal null is
// not false, and an earlier restriction wins over a duplicate field.
type AssistRestriction struct{ Denied, Invalid bool }

func (r *AssistRestriction) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true":
		r.Denied = true
	case "false":
	default:
		// Keep decoding: a later explicit restriction still matters.
		r.Invalid = true
	}
	return nil
}
