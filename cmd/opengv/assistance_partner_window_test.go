package main

import (
	"errors"
	"testing"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
)

func TestPartnerWindowNativeFactory(t *testing.T) {
	parent, child := &mygo.Window{}, &mygo.Window{}
	form := &desktopui.AssistancePartner{}
	calls := 0
	got := createPartnerWindow(parent, form, func(opts mygo.WindowOptions) *mygo.Window {
		calls++
		if opts.Parent != parent || opts.Content == nil || opts.Title != "OpenGV · 验证伙伴设备" {
			t.Fatal("partner form was not hosted in its own owned native window")
		}
		return child
	})
	if calls != 1 || got != child {
		t.Fatal("native window factory was not called exactly once or lost the child")
	}
	got = createPartnerWindow(parent, form, func(mygo.WindowOptions) *mygo.Window {
		panic("mygo: cannot create window: fixture backend unavailable")
	})
	if got != nil {
		t.Fatal("native creation failure did not invalidate the window")
	}
}

func TestPartnerWindowNativeFactoryRethrowsUnexpectedPanics(t *testing.T) {
	form := &desktopui.AssistancePartner{}
	for _, value := range []any{"mygo: NewWindow called before the application is ready", errors.New("mygo: cannot create window: unrelated typed error")} {
		func() {
			defer func() {
				if recover() != value {
					t.Error("the factory hid or changed an unrelated panic")
				}
			}()
			createPartnerWindow(&mygo.Window{}, form, func(mygo.WindowOptions) *mygo.Window { panic(value) })
		}()
	}
}
