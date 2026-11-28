package account

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDesktopIDConsentAcrossAccounts(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	sender := testLogin(t, c, "alice", NewSecret(), "Controller")
	receiver := testLogin(t, c, "bob", NewSecret(), "Private hostname")
	observer := testLogin(t, c, "alice", NewSecret(), "Observer")
	self, target := sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID
	sk, rk := newTestViewKey(t), newTestViewKey(t)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, receiver.Token, DesktopTrusted))
	_, err := c.CreateDesktopIDInvitation(ctx, sender.Token, self, target, sk, "")
	expectViewError(t, ErrDesktopUnavailable, err)
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopTrusted, rk))
	_, err = c.CreateDesktopInvitation(ctx, sender.Token, target, sk)
	expectViewError(t, ErrDesktopUnavailable, err)
	v, err := c.CreateDesktopIDInvitation(ctx, sender.Token, self, target, sk, "")
	expectViewError(t, nil, err)
	if v.Access != DesktopIDAsk || v.Mode != DesktopAsk || v.Receiver.Name != "设备 "+target || v.Admitted {
		t.Fatal("manual ID inherited directory trust or disclosed the receiver name")
	}
	for _, token := range []string{sender.Token, observer.Token} {
		_, err = c.DecideDesktopInvitation(ctx, token, v.ID, true, newTestViewKey(t))
		expectViewError(t, ErrDesktopUnavailable, err)
	}
	rows, err := c.IncomingDesktopInvitations(ctx, receiver.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0].ID != v.ID || rows[0].Access != DesktopIDAsk {
		t.Fatal("missing receiver-only consent request")
	}
	accepted, err := c.DecideDesktopInvitation(ctx, receiver.Token, v.ID, true, rk)
	expectViewError(t, nil, err)
	a, err := sk.DeriveDesktop(accepted)
	expectViewError(t, nil, err)
	b, err := rk.DeriveDesktop(accepted)
	expectViewError(t, nil, err)
	if a != b {
		t.Fatal("ID peers derived different transport keys")
	}
	directory := accepted
	directory.Access = DesktopDirectory
	d, err := sk.DeriveDesktop(directory)
	expectViewError(t, nil, err)
	if a == d {
		t.Fatal("ID and directory key domains collide")
	}
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopTrusted, newTestViewKey(t)))
	_, err = c.DesktopInvitation(ctx, sender.Token, v.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
}

func TestDesktopIDPasswordProofBinding(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	sender := testLogin(t, c, "alice", NewSecret(), "Controller")
	receiver := testLogin(t, c, "bob", NewSecret(), "Receiver")
	observer := testLogin(t, c, "alice", NewSecret(), "Observer")
	sk, rk := newTestViewKey(t), newTestViewKey(t)
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, rk))
	const password = "fixture device password-2026"
	v, err := c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, sk, password)
	expectViewError(t, nil, err)
	rows, err := c.IncomingDesktopInvitations(ctx, receiver.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0].ID != v.ID {
		t.Fatal("proof-bearing invitation missing")
	}
	proof := rows[0]
	got, err := rk.OpenIDPassword(proof)
	expectViewError(t, nil, err)
	if got != password || strings.Contains(proof.PasswordBox, password) {
		t.Fatal("encrypted device proof mismatch")
	}
	for _, mutate := range []func(*DesktopInvitation){
		func(p *DesktopInvitation) { p.ID = NewSecret() },
		func(p *DesktopInvitation) { p.Viewer.ID = observer.Snapshot.DeviceID },
		func(p *DesktopInvitation) { p.Receiver.ID = observer.Snapshot.DeviceID },
		func(p *DesktopInvitation) { p.SenderKey = newTestViewKey(t).Public() },
		func(p *DesktopInvitation) { p.IDKey = newTestViewKey(t).Public() },
		func(p *DesktopInvitation) {
			b, _ := base64.RawURLEncoding.DecodeString(p.PasswordBox)
			b[len(b)-1] ^= 1
			p.PasswordBox = base64.RawURLEncoding.EncodeToString(b)
		},
	} {
		changed := proof
		mutate(&changed)
		if _, err := rk.OpenIDPassword(changed); err == nil {
			t.Fatal("modified device proof accepted")
		}
	}
	if _, err := sk.OpenIDPassword(proof); err == nil {
		t.Fatal("controller decrypted receiver-only proof")
	}
	expectViewError(t, nil, c.call(ctx, http.MethodPut, desktopInvitations+"/"+v.ID+"/device-proof", sender.Token, idPasswordProof{proof.PasswordBox}, nil))
	expectViewError(t, ErrDesktopUnavailable, c.call(ctx, http.MethodPut, desktopInvitations+"/"+v.ID+"/device-proof", observer.Token, idPasswordProof{proof.PasswordBox}, nil))
	accepted, err := c.DecideDesktopInvitation(ctx, receiver.Token, v.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	if accepted.PasswordBox != "" || accepted.SenderKey != "" || accepted.IDKey != "" {
		t.Fatal("decision retained the password proof")
	}
	expectViewError(t, ErrDesktopConflict, c.call(ctx, http.MethodPut, desktopInvitations+"/"+v.ID+"/device-proof", sender.Token, idPasswordProof{proof.PasswordBox}, nil))
	expectViewError(t, nil, c.CancelDesktopInvitation(ctx, sender.Token, v.ID))
	var pending DesktopInvitation
	expectViewError(t, nil, c.call(ctx, http.MethodPost, desktopPrefix+"id-invitations", sender.Token, idInviteRequest{receiver.Snapshot.DeviceID, sk.Public(), DesktopIDPassword}, &pending))
	rows, err = c.IncomingDesktopInvitations(ctx, receiver.Token)
	expectViewError(t, nil, err)
	if len(rows) != 0 {
		t.Fatal("incomplete proof reached the receiving inbox")
	}
	_, err = c.DecideDesktopInvitation(ctx, receiver.Token, pending.ID, true, newTestViewKey(t))
	expectViewError(t, ErrDesktopConflict, err)
}

func TestDesktopIDRateLimitAndRevocation(t *testing.T) {
	_, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	sender := testLogin(t, c, "alice", NewSecret(), "Controller")
	receiver := testLogin(t, c, "bob", NewSecret(), "Receiver")
	key := newTestViewKey(t)
	for range 6 {
		_, err := c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, key, "")
		expectViewError(t, ErrDesktopUnavailable, err)
	}
	_, err := c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, key, "")
	expectViewError(t, ErrBusy, err)
	advance(10 * time.Second)
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, newTestViewKey(t)))
	v, err := c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, key, "")
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, receiver.Token, DesktopOff))
	_, err = c.DesktopInvitation(ctx, sender.Token, v.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	advance(10 * time.Second)
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, newTestViewKey(t)))
	v, err = c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, key, "")
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.Logout(ctx, receiver.Token))
	_, err = c.DesktopInvitation(ctx, sender.Token, v.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
}
