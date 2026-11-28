package proto

// InviteVideoTier selects a bounded encoder input, not a promise of delivery.
// Its zero value keeps the compatibility tier unless a signed recvonly offer
// and the actual native bitstream both admit a higher sending level.
type InviteVideoTier uint8

const (
	Invite720p30 InviteVideoTier = iota
	Invite1080p60
)

type InviteVideoSettings struct{ Width, Height, FPS, Kbps int }

func (t InviteVideoTier) Settings() InviteVideoSettings {
	if t == Invite1080p60 {
		return InviteVideoSettings{1920, 1080, 60, 12000}
	}
	return InviteVideoSettings{1280, 720, 30, 4000}
}
