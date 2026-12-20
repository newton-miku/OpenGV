package account

import (
	"errors"
	"testing"
)

func TestDeviceRevocationHonorsPolicyButAllowsLogout(t *testing.T) {
	db, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	controller := testLogin(t, c, "alice", NewSecret(), "Controller")
	target := testLogin(t, c, "alice", NewSecret(), "Other")
	db.mu.Lock()
	db.risk.rules = []riskRule{{Kind: "device", Value: controller.Snapshot.DeviceID}}
	db.mu.Unlock()

	expectViewError(t, ErrPolicyBlocked, c.RemoveDevice(ctx, controller.Token, target.Snapshot.DeviceID))
	expectViewError(t, nil, c.Logout(ctx, controller.Token))
	if _, err := c.Devices(ctx, target.Token); err != nil {
		t.Fatalf("policy denial affected the target: %v", err)
	}
	_, err := c.Devices(ctx, controller.Token)
	expectViewError(t, ErrSession, err)
}

func TestDeviceRevocationDoesNotReviveEarlierQRReview(t *testing.T) {
	_, c, _ := qrTestServer(t, "alice")
	ctx := t.Context()
	owner := testLogin(t, c, "alice", NewSecret(), "Owner")
	install := NewSecret()
	desk := testLogin(t, c, "alice", install, "Desktop")
	expectViewError(t, nil, c.Logout(ctx, desk.Token))

	// The enrollment already exists but has no remembered login when the
	// phone inspects these two requests. Neither desktop polls during the
	// intervening password login and removal.
	approved, code := qrApproved(t, c, owner.Token, install)
	pending := qrStart(t, c, install)
	preview := qrInspect(t, c, owner.Token, pending)
	again := testLogin(t, c, "alice", install, "Desktop")
	if again.Snapshot.DeviceID != desk.Snapshot.DeviceID {
		t.Fatal("login did not reuse the enrollment")
	}
	expectViewError(t, nil, c.RemoveDevice(ctx, owner.Token, again.Snapshot.DeviceID))

	if state, err := c.PollQRLogin(ctx, pending); !errors.Is(err, ErrQRLoginGone) || state != "" {
		t.Errorf("pre-removal review still visible: state %q, err %v", state, err)
	}
	if got, err := c.ApproveQRLogin(ctx, owner.Token, preview); !errors.Is(err, ErrQRLoginGone) || got != "" {
		t.Errorf("old review could still be approved: %v", err)
	}
	// Redeem the second ticket directly, without first relying on a poll
	// to discover and consume the revocation.
	qrNoLogin(t, c, approved, code, ErrQRLoginGone)
	snapshot, err := c.Devices(ctx, owner.Token)
	if err != nil || len(snapshot.Devices) != 1 || snapshot.DeviceID != owner.Snapshot.DeviceID {
		t.Fatal("a removed device reappeared without a fresh sign-in", err)
	}
}

func TestDeviceRevocationQRScopeAndFreshStart(t *testing.T) {
	db, c, _ := setupViewDirectory(t)
	expectViewError(t, nil, db.EnableQRLogin())
	ctx := t.Context()
	install := NewSecret()
	owner := testLogin(t, c, "alice", NewSecret(), "Owner")
	removed := testLogin(t, c, "alice", install, "Removed")
	other := testLogin(t, c, "bob", NewSecret(), "Other account")

	// Two reviews fill the per-installation queue, but they belong to
	// different accounts. The removed device is also reviewing a third.
	target, targetCode := qrApproved(t, c, owner.Token, install)
	unrelated, otherCode := qrApproved(t, c, other.Token, install)
	source, sourceCode := qrApproved(t, c, removed.Token, NewSecret())
	expectViewError(t, nil, c.RemoveDevice(ctx, owner.Token, removed.Snapshot.DeviceID))

	// No old desktop needs to come back online and poll to free the slot.
	fresh := qrStart(t, c, install)
	qrExpectPoll(t, c, target, "", ErrQRLoginGone)
	qrExpectPoll(t, c, source, "", ErrQRLoginGone)
	qrNoLogin(t, c, target, targetCode, ErrQRLoginGone)
	qrNoLogin(t, c, source, sourceCode, ErrQRLoginGone)
	qrExpectPoll(t, c, unrelated, QRLoginApproved, nil)
	if result, err := c.RedeemQRLogin(ctx, unrelated, otherCode); err != nil || result.Snapshot.Username != "bob" {
		t.Fatal("removal affected another account on the same installation", err)
	}
	code, err := c.ApproveQRLogin(ctx, owner.Token, qrInspect(t, c, owner.Token, fresh))
	expectViewError(t, nil, err)
	result, err := c.RedeemQRLogin(ctx, fresh, code)
	if err != nil || result.Snapshot.DeviceID != removed.Snapshot.DeviceID || result.Token == removed.Token {
		t.Fatal("fresh explicit confirmation did not create an independent login", err)
	}
	_, err = c.Devices(ctx, removed.Token)
	expectViewError(t, ErrSession, err)
}
