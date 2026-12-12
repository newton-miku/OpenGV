package host

import (
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"time"

	"opengv/internal/proto"
)

const (
	controlAuthTimeout      = 10 * time.Second
	controlConsentTimeout   = 60 * time.Second
	controlPasswordAttempts = 3
)

// ConsentRequest is a one-shot approval for one connection. A saved pointer to
// an expired request cannot approve a later connection, even from the same peer.
type ConsentRequest struct {
	host              *Host
	peer              string
	watchOnly         bool
	appWindows        bool
	decision          chan bool
	expires           time.Time
	answered, revoked bool // guarded by host.confirmMu
}

func (r *ConsentRequest) AppWindows() bool { return r.appWindows }
func (r *ConsentRequest) Peer() string     { return r.peer }
func (r *ConsentRequest) WatchOnly() bool  { return r.watchOnly }

func (r *ConsentRequest) Answer(allow bool) bool {
	h := r.host
	h.confirmMu.Lock()
	defer h.confirmMu.Unlock()
	if h.confirmReq != r || r.answered || r.revoked || !h.enabled.Load() || !time.Now().Before(r.expires) {
		return false
	}
	r.answered = true
	r.decision <- allow
	return true
}

// PendingConsent is polled on the UI thread. Keep the returned request with
// the prompt and answer that request rather than looking it up again on click.
func (h *Host) PendingConsent() *ConsentRequest {
	h.confirmMu.Lock()
	defer h.confirmMu.Unlock()
	r := h.confirmReq
	if r == nil || r.answered || r.revoked || !time.Now().Before(r.expires) {
		return nil
	}
	return r
}

// SetEnabled controls new admission and cancels pending consent when disabled.
// It does not terminate sessions that have already been admitted.
func (h *Host) SetEnabled(on bool) {
	h.confirmMu.Lock()
	defer h.confirmMu.Unlock()
	on = on && !h.closing.Load()
	h.enabled.Store(on)
	if r := h.confirmReq; !on && r != nil {
		r.revoked = true
		if !r.answered {
			r.answered = true
			r.decision <- false
		}
	}
}

func (h *Host) auxiliaryAllowed() bool {
	// The auxiliary protocol has no local consent step. An assistance-mode
	// host must not admit those connections on the strength of a password alone.
	return h.enabled.Load() && !h.localAssistance && !h.noAuth && !h.confirmAll && h.password != ""
}

func sendControlAuth(c net.Conn, code int32) bool {
	return proto.WriteMsg(c, proto.CtrlAuthResult, proto.I32(code)) == nil
}

// authenticateControl runs before sending host or display information. The
// credential stage and the local consent stage must succeed independently.
func (h *Host) authenticateControl(c net.Conn, watchOnly bool, beforeOK func() bool) bool {
	if c.SetDeadline(time.Now().Add(controlAuthTimeout)) != nil {
		return false
	}
	if !h.enabled.Load() || (!h.noAuth && h.password == "") {
		sendControlAuth(c, proto.AuthLocked)
		return false
	}
	if !h.noAuth && !h.checkControlPassword(c) {
		return false
	}
	if !h.enabled.Load() {
		sendControlAuth(c, proto.AuthLocked)
		return false
	}
	if h.noAuth || h.confirmAll {
		approved := h.awaitControlConsent(c, watchOnly)
		if c.SetDeadline(time.Now().Add(controlAuthTimeout)) != nil {
			return false
		}
		if !approved {
			sendControlAuth(c, proto.AuthRejected)
			return false
		}
	}
	if !h.enabled.Load() {
		sendControlAuth(c, proto.AuthLocked)
		return false
	}
	if beforeOK != nil && !beforeOK() {
		sendControlAuth(c, proto.AuthLocked)
		return false
	}
	return sendControlAuth(c, proto.AuthOK) && c.SetDeadline(time.Time{}) == nil
}

func (h *Host) checkControlPassword(c net.Conn) bool {
	if !sendControlAuth(c, proto.AuthRequired) {
		return false
	}
	for range controlPasswordAttempts {
		typ, err := proto.ReadType(c)
		if err != nil || typ != proto.CtrlAuthReq {
			return false
		}
		password, err := proto.ReadBlob(c, 63)
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare(password, []byte(h.password)) == 1 {
			return true
		}
		if !sendControlAuth(c, proto.AuthBad) {
			return false
		}
	}
	return false
}

func (h *Host) awaitControlConsent(c net.Conn, watchOnly bool) bool {
	peer := c.RemoteAddr().String()
	if watchOnly {
		peer += "（仅观看）"
	}
	r := &ConsentRequest{host: h, peer: peer, watchOnly: watchOnly, decision: make(chan bool, 1), expires: time.Now().Add(controlConsentTimeout)}
	h.confirmMu.Lock()
	if !h.enabled.Load() || h.confirmReq != nil {
		h.confirmMu.Unlock()
		return false
	}
	h.confirmReq = r
	h.confirmMu.Unlock()
	defer func() {
		h.confirmMu.Lock()
		h.confirmReq = nil
		h.confirmMu.Unlock()
	}()
	if !sendControlAuth(c, proto.AuthWait) || c.SetReadDeadline(r.expires) != nil {
		return false
	}
	// A client sends nothing between AuthWait and the final answer. Watch for
	// EOF here so a cancelled viewer cannot leave an orphaned approval prompt.
	// Join the reader before replying; it must not consume post-auth messages.
	readDone := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(c, b[:])
		readDone <- err
	}()
	select {
	case allow := <-r.decision:
		if c.SetReadDeadline(time.Now()) != nil {
			_ = c.Close()
			<-readDone
			return false
		}
		var timeout net.Error
		err := <-readDone
		h.confirmMu.Lock()
		defer h.confirmMu.Unlock()
		return allow && errors.As(err, &timeout) && timeout.Timeout() && !r.revoked && h.enabled.Load() && time.Now().Before(r.expires)
	case <-readDone:
		return false
	}
}
