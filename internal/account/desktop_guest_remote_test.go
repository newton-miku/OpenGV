package account

import (
	"context"
	"os"
	"testing"
)

// Opt-in deployment smoke: register, renew and remove a real guest lease.
// No account credentials, TURN credentials or media sessions are involved.
func TestGuestDesktopRemoteSmoke(t *testing.T) {
	server := os.Getenv("OGV_ACCOUNT_TEST_SERVER")
	if server == "" {
		t.Skip("OGV_ACCOUNT_TEST_SERVER is not set")
	}
	api, err := NewClient(server, false)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := api.OpenGuestDesktopReceiver(t.Context(), newTestViewKey(t))
	if err != nil {
		t.Fatalf("open default guest receiver: %v", err)
	}
	defer func() { _ = api.CloseGuestDesktopReceiver(context.Background(), guest.Token) }()
	if len(guest.DeviceID) != 9 {
		t.Fatalf("guest device ID = %q", guest.DeviceID)
	}
	if err := api.RenewGuestDesktopReceiver(t.Context(), guest.Token); err != nil {
		t.Fatalf("renew guest receiver: %v", err)
	}
	if err := api.CloseGuestDesktopReceiver(t.Context(), guest.Token); err != nil {
		t.Fatalf("close guest receiver: %v", err)
	}
}
