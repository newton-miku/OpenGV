package account

import (
	"errors"
	"time"
)

const DesktopReceiverHeartbeat = ViewReceiverHeartbeat

// DesktopMode is set by the receiving login. Signing in starts with
// DesktopOff. Even in DesktopTrusted mode only the receiving application
// accepts an invitation and grants the corresponding desktop session.
type DesktopMode string

const (
	DesktopOff     DesktopMode = ""
	DesktopAsk     DesktopMode = "ask"
	DesktopTrusted DesktopMode = "trusted"
)

type DesktopAccess string

const (
	DesktopDirectory  DesktopAccess = "directory"
	DesktopIDPassword DesktopAccess = "idPassword"
)

func (a DesktopAccess) valid() bool {
	return a == DesktopDirectory || a == DesktopIDPassword || a == DesktopIDAsk
}

var (
	ErrDesktopUnavailable = errors.New("桌面邀请不可用，或对方未开启公网接收")
	ErrDesktopConflict    = errors.New("桌面邀请当前阶段不支持此操作")
)

func (m DesktopMode) receiving() bool { return m == DesktopAsk || m == DesktopTrusted }

type desktopReceiverRequest struct {
	Mode  DesktopMode `json:"mode"`
	IDKey string      `json:"idKey,omitempty"`
}

// DesktopInvitation is inaccessible through the viewing API. Accepted allows
// signaling. Admitted additionally records a grant by the receiving endpoint;
// neither state is a substitute for the endpoint's own local permission gate.
type DesktopInvitation struct {
	ViewInvitation
	Access      DesktopAccess `json:"access,omitempty"`
	IDKey       string        `json:"idKey,omitempty"`
	SenderKey   string        `json:"senderKey,omitempty"`
	PasswordBox string        `json:"passwordBox,omitempty"`
	Mode        DesktopMode   `json:"mode"`
	Admitted    bool          `json:"admitted,omitempty"`
	// RelayMaxKbps is broker response metadata for the admitted receiver, in
	// decimal kbit/s. Zero means not announced (including older brokers).
	RelayMaxKbps uint32 `json:"-"`
}

func (v DesktopInvitation) validAccess() bool {
	return v.Access.valid()
}

func (v DesktopInvitation) valid() bool {
	return v.validAccess() && v.Mode.receiving() && validViewInvitation(v.ViewInvitation) && (!v.Admitted || v.State == ViewAccepted)
}

func (k *ViewKey) DeriveDesktop(v DesktopInvitation) ([32]byte, error) {
	if !v.valid() {
		return [32]byte{}, ErrDesktopConflict
	}
	domain := "OpenGV account desktop / 1|" + string(v.Mode) + "|"
	if v.Access != DesktopDirectory {
		domain = "OpenGV device-ID desktop / 1|" + string(v.Access) + "|"
	}
	return k.derivePaired(v.ViewInvitation, domain, ErrDesktopConflict)
}

const desktopAdmissionLifetime = 8 * time.Hour

func desktopAdmittedUntil(now time.Time, viewer, receiver activeSession) time.Time {
	until := now.Add(desktopAdmissionLifetime)
	for _, expiry := range []time.Time{viewer.expires, receiver.expires} {
		if expiry.Before(until) {
			until = expiry
		}
	}
	return until
}
