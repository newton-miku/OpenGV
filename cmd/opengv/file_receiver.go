package main

import (
	"context"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// fileExchange negotiates only the approved file invitation. The independent
// secret is not authority to list a directory or to read or write a file.
// The implementation must return when ctx ends. No production receiver is
// advertised until a file-only transport and local file selection are ready.
type fileExchange func(ctx context.Context, invitation account.FileInvitation, secret [32]byte) error

func (r *desktopReceiver) canReceiveFiles() bool {
	return !r.guest && r.api != nil && r.login.token != "" && desktopDeviceID(r.login.deviceID) &&
		(r.mode == account.DesktopAsk || r.mode == account.DesktopTrusted) && r.files != nil
}

func sameFilePair(a, b account.FileInvitation) bool {
	return a.ID == b.ID && a.Purpose == b.Purpose && a.Sender == b.Sender && a.Receiver == b.Receiver
}

func (r *desktopReceiver) answerFiles(ctx context.Context, stopAttempt context.CancelFunc, f account.FileInvitation, allow bool, activations chan<- *desktopActivation) error {
	if !r.canReceiveFiles() || !account.ValidSecret(f.ID) || f.State != account.ViewPending || f.Receiver.ID != r.login.deviceID || !desktopDeviceID(f.Sender.ID) || f.Sender.ID == f.Receiver.ID || !time.Now().Before(f.ExpiresAt) {
		return account.ErrFileUnavailable
	}
	token := r.login.token
	pending, stopPending := context.WithDeadline(ctx, f.ExpiresAt)
	defer stopPending()
	read := func(parent context.Context) (account.FileInvitation, error) {
		req, stop := context.WithTimeout(parent, desktopRequestLimit)
		defer stop()
		return r.api.FileInvitation(req, token, f.ID)
	}
	// A revoked/replaced prompt must never target a different exchange.
	seen, err := read(pending)
	if err != nil {
		return err
	}
	if !sameFilePair(f, seen) || seen.State != account.ViewPending || !seen.ExpiresAt.Equal(f.ExpiresAt) {
		return account.ErrFileConflict
	}
	if !allow {
		req, stop := context.WithTimeout(pending, desktopRequestLimit)
		defer stop()
		_, err = r.api.DecideFileInvitation(req, token, f.ID, false, nil)
		return err
	}
	defer func() {
		req, stop := context.WithTimeout(context.Background(), desktopRequestLimit)
		defer stop()
		_ = r.api.CancelFileInvitation(req, token, f.ID)
	}()
	key, err := account.NewViewKey()
	if err != nil {
		return err
	}
	session := &desktopui.AssistanceSession{Peer: desktopPeerLabel(f.Sender), Public: true, FilesOnly: true, Disconnect: stopAttempt}
	// The prompt deadline bounds the wait, not the lifetime of the Stop button.
	// The controller checks activation.ctx on every elapsed-time refresh.
	if err = awaitIncomingIndicator(ctx, activations, session, min(desktopRequestLimit, time.Until(f.ExpiresAt))); err != nil {
		return err
	}
	req, stop := context.WithTimeout(pending, desktopRequestLimit)
	accepted, err := r.api.DecideFileInvitation(req, token, f.ID, true, key)
	stop()
	if err != nil {
		return err
	}
	stopPending()
	if !sameFilePair(f, accepted) || accepted.State != account.ViewAccepted || accepted.ReceiverKey != key.Public() || !time.Now().Before(accepted.ExpiresAt) {
		return account.ErrFileConflict
	}
	secret, err := key.DeriveFiles(accepted)
	if err != nil {
		return err
	}
	defer clear(secret[:])
	lease, expire := context.WithDeadline(ctx, accepted.ExpiresAt)
	defer expire()
	link, cancel := context.WithCancelCause(lease)
	defer cancel(nil)
	check := func() error {
		current, err := read(link)
		if err != nil {
			return err
		}
		if !sameFilePair(accepted, current) || current.State != accepted.State || current.SenderKey != accepted.SenderKey || current.ReceiverKey != accepted.ReceiverKey || !current.ExpiresAt.Equal(accepted.ExpiresAt) {
			return account.ErrFileConflict
		}
		return link.Err()
	}
	if err = check(); err != nil {
		return err
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(desktopGrantPoll)
		defer tick.Stop()
		for {
			select {
			case <-link.Done():
				return
			case <-tick.C:
				if err := check(); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	err = r.files(link, accepted, secret)
	cancel(nil)
	<-finished
	if cause := context.Cause(link); cause != context.Canceled {
		return cause
	}
	return err
}
