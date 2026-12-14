package mobilelive

import "opengv/internal/proto"

// SendText types text on the host as Unicode input. It needs the same control
// grant as the keyboard: a watch-only session never reports InputEnabled, and an
// epoch left over from a previous stream is refused so that text cannot land in
// the middle of the current one. The payload is rejected whole when it is empty,
// not valid UTF-8, or longer than proto.MaxTextInputBytes.
func (s *Session) SendText(epoch int64, text string) bool {
	body := []byte(text)
	if !proto.ValidTextInput(body) {
		return false
	}
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	// Older restricted LAN hosts close the session on unknown input messages.
	ok := (s.account || s.state.TextInputV1) && s.pending == nil && s.aliveLocked() && s.state.Epoch == epoch && s.state.Presented && s.state.InputEnabled
	s.mu.Unlock()
	if !ok {
		return false
	}
	return s.write(proto.CtrlTextInput, proto.Blob(body)) == nil
}
