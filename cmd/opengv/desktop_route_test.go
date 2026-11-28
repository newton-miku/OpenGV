package main

import (
	"context"
	"strings"
	"testing"

	"opengv/internal/desktopui"
)

func TestConnectIDRejectsSameAccountDirectoryDevice(t *testing.T) {
	app := &desktopui.App{}
	app.Account.Configured = true
	app.Account.SetDirectory("owner", []desktopui.AccountDevice{{ID: "204958173", Name: "My-Laptop", Online: true}})
	d := accountDesktopController{ctx: t.Context(), app: app, login: desktopLogin{token: "fixture login", deviceID: "116307182"}}
	launched := false
	d.launch = func(context.Context, desktopChildRequest, bool, func(desktopWindowState)) error {
		launched = true
		return nil
	}
	d.connectID("204958173", "must not be sent")
	if launched || !strings.Contains(app.Account.Desktop.Outgoing, "我的设备") {
		t.Fatalf("same-account ID bypassed directory route: launched=%v status=%q", launched, app.Account.Desktop.Outgoing)
	}
}
