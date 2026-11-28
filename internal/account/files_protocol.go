package account

import (
	"errors"
	"time"
)

const (
	filePrefix            = "/v1/files/"
	fileInvitations       = filePrefix + "invitations"
	filePurpose           = "file-exchange-v1"
	FileReceiverHeartbeat = ViewReceiverHeartbeat
)

var (
	ErrFileUnavailable = errors.New("文件邀请不可用，或对方未开启文件接收")
	ErrFileConflict    = errors.New("文件邀请当前阶段不支持此操作")
)

// FileInvitation permits signaling only. It has no desktop address, remote
// path, transfer instruction, or reusable permission to access a filesystem.
// Use separate wire fields so a view or desktop response fails validation.
type FileInvitation struct {
	Purpose     string     `json:"purpose"`
	ID          string     `json:"id"`
	Sender      ViewDevice `json:"sender"`
	Receiver    ViewDevice `json:"receiver"`
	State       ViewState  `json:"state"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	SenderKey   string     `json:"senderKey,omitempty"`
	ReceiverKey string     `json:"receiverKey,omitempty"`
}

func (v *viewExchange) fileInvitation() FileInvitation {
	p := v.invitation
	return FileInvitation{Purpose: filePurpose, ID: p.ID, Sender: p.Viewer, Receiver: p.Receiver, State: p.State, ExpiresAt: p.ExpiresAt, SenderKey: p.ViewerKey, ReceiverKey: p.ReceiverKey}
}

func (f FileInvitation) pair() ViewInvitation {
	return ViewInvitation{ID: f.ID, Viewer: f.Sender, Receiver: f.Receiver, State: f.State, ExpiresAt: f.ExpiresAt, ViewerKey: f.SenderKey, ReceiverKey: f.ReceiverKey}
}

func (f FileInvitation) valid() bool {
	return f.Purpose == filePurpose && validViewInvitation(f.pair())
}

// DeriveFiles separates the file-channel secret from viewing and control even
// when the same pair of ephemeral keys and invitation id are used in a test.
func (k *ViewKey) DeriveFiles(f FileInvitation) ([32]byte, error) {
	if !f.valid() {
		return [32]byte{}, ErrFileConflict
	}
	return k.derivePaired(f.pair(), "OpenGV account file exchange / 1|", ErrFileConflict)
}
