package nat

import "context"

// DesktopLink is the transport one desktop session needs. *DesktopPeer (ICE)
// and *DirectPeer (punched UDP) both satisfy it, so the host and the controller
// keep a single session implementation while the transport underneath changes.
// Switching transports mid-session is done with SwitchLink, never by rewriting
// the session.
type DesktopLink interface {
	WriteControl(ctx context.Context, typ uint32, body []byte) error
	ReadControl(ctx context.Context) (DesktopMessage, error)
	WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error
	ReadVideoFragment(ctx context.Context) ([]byte, error)
	WriteAudioPacket(ctx context.Context, b []byte) error
	ReadAudioPacket(ctx context.Context) ([]byte, error)
	// Route reports only an observed path. A link that has not selected one
	// returns an error rather than a guessed pair.
	Route() (ProbeResult, error)
	// LocalCandidates counts the local addresses this link actually opened.
	LocalCandidates() LocalCandidateSet
	// DirectOnly reports the consent mode fixed when the link was created.
	DirectOnly() bool
	Done() <-chan struct{}
	Close()
}

var _ DesktopLink = (*DesktopPeer)(nil)
