package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"

	"opengv/internal/account"
)

func TestSessionBackdropPipeScope(t *testing.T) {
	req := desktopChildRequest{Token: account.NewSecret(), Self: "123456789", Target: "234567891",
		Label: "fixture", Access: account.DesktopDirectory, Wallpaper: bytes.Repeat([]byte{1}, desktopWallpaperMax)}
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(req); err != nil {
		t.Fatal(err)
	}
	out, err := readDesktopChildRequest(bufio.NewReaderSize(&b, desktopChildMax+1))
	if err != nil || !bytes.Equal(out.Wallpaper, req.Wallpaper) {
		t.Fatal("bounded directory preview lost", err)
	}
	req.Access = account.DesktopIDAsk
	if req.validate() == nil {
		t.Fatal("wallpaper on external assistance request")
	}
	req.Access = account.DesktopDirectory
	req.Wallpaper = append(req.Wallpaper, 1)
	if req.validate() == nil {
		t.Fatal("oversized wallpaper accepted")
	}
}

func TestSessionBackdropWaitsForPresentation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var worker sync.WaitGroup
		var got [2]int
		var status string
		m := newModelMailbox(ctx, &worker, func(fn func()) { fn() }, func(model liveSessionModel, w, h int) {
			got = [2]int{w, h}
			status = model.status
		})
		m.publish(liveSessionModel{videoReady: true}, 0, 0)
		synctest.Wait()
		if got != [2]int{} {
			t.Fatal("decoded frame hid backdrop")
		}
		m.publish(liveSessionModel{videoReady: true, status: "replacement"}, 0, 0)
		m.presented(640, 480)
		synctest.Wait()
		if got != [2]int{640, 480} || status != "replacement" {
			t.Fatal("lost successful replacement frame or latest model")
		}
		m.publish(liveSessionModel{ended: true, status: "end"}, 0, 0)
		m.presented(640, 480)
		synctest.Wait()
		if got != [2]int{} || status != "end" {
			t.Fatal("late frame revived disconnected session")
		}
		cancel()
		worker.Wait()
	})
}
