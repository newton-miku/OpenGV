package main

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
	"opengv/internal/nativevideo"
)

const overlayRun = "-test.run=^TestSessionOverlay$"

// App.Run needs the main goroutine. Enter only in this exact child,
// before the package's shared TestMain hands control to testing.
func init() {
	if os.Getenv("OGV_TEST_OVERLAY") != "1" || os.Getenv("OGV_OVERLAY_CHILD") != "1" || len(os.Args) != 2 || os.Args[1] != overlayRun {
		return
	}
	if err := runOverlayFixture(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("overlay fixture passed")
	os.Exit(0)
}

func TestSessionOverlay(t *testing.T) {
	if os.Getenv("OGV_TEST_OVERLAY") != "1" {
		t.Skip("requires OGV_TEST_OVERLAY=1 and an interactive desktop")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, overlayRun)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "OGV_OVERLAY_CHILD=1", "MYGO_GENERATE=")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("overlay fixture passed")) {
		t.Fatalf("overlay child: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

func runOverlayFixture() error {
	// Keep the same event loop alive between the two windows.
	mygo.App.OnWindowAllClosed(func() {})
	done := make(chan error, 1)
	mygo.App.WhenReady(func() {
		go func() {
			defer mygo.App.Quit()
			for _, name := range []string{"desktop", "app"} {
				if err := checkOverlayWindow(name); err != nil {
					done <- fmt.Errorf("%s: %w", name, err)
					return
				}
			}
			done <- nil
		}()
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	default:
		return fmt.Errorf("overlay loop exited early")
	}
}

func checkOverlayWindow(name string) error {
	s := &desktopui.Session{}
	view := s.View
	if name == "app" {
		v := &desktopui.AppWindowView{}
		s = &v.Surface
		view = v.View
	}
	s.PeerName, s.Status = "Synthetic", "Opening"
	layout := bindVideoLayout(s)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "OpenGV overlay test " + name, Width: 480, Height: 300,
		UseContentSize: true, Hidden: true, TitleBarStyle: mygo.TitleBarHidden,
		HideWindowButtons: true, Transparent: true, Content: ui.View(view),
	})
	defer w.Destroy()
	r := nativevideo.New(w.NativeHandle())
	defer r.Close()
	w.Update(func() { layout.attach(r.SetLayout) })
	w.ShowInactive()
	if err := checkOverlayAlpha(w, name, "opening"); err != nil {
		return err
	}

	const width, height = 160, 90
	result := make(chan error, 1)
	if !r.Submit(nativevideo.Frame{
		Width: width, Height: height, RGBA: bytes.Repeat([]byte{35, 150, 90, 255}, width*height),
		OnPresented: func() { result <- nil },
		OnFailure:   func(err error) { result <- err },
	}) {
		return fmt.Errorf("synthetic frame rejected")
	}
	select {
	case err := <-result:
		if err != nil {
			return fmt.Errorf("present: %w", err)
		}
	case <-time.After(5 * time.Second):
		return fmt.Errorf("no native presentation")
	}
	desktopui.Update(w, func() { s.FrameWidth, s.FrameHeight, s.Status = width, height, "" })
	if err := checkOverlayAlpha(w, name, "live"); err != nil {
		return err
	}
	// Keep the last native frame and dimensions so Ended alone must cover it.
	desktopui.Update(w, func() { s.Ended, s.Status = true, "Disconnected" })
	return checkOverlayAlpha(w, name, "ended")
}

// CapturePage renders only our MyGo content. The native image must never
// appear in this PNG, even when the renderer has presented an opaque frame.
func checkOverlayAlpha(w *mygo.Window, name, phase string) error {
	data, err := w.CapturePage()
	if err != nil {
		return fmt.Errorf("%s capture: %w", phase, err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if width < 100 || height < 100 {
		return fmt.Errorf("%s invalid capture %dx%d", phase, width, height)
	}
	want := uint32(0xffff)
	if phase == "live" {
		want = 0
	}
	for _, y := range []int{height / 20, height / 3, height / 2, 4 * height / 5} {
		expected := want
		if y == height/20 && name == "desktop" {
			expected = 0xffff
		}
		for x := width / 10; x < width; x += width / 5 {
			_, _, _, a := img.At(x, y).RGBA()
			if a != expected {
				return fmt.Errorf("%s %dx%d at (%d,%d): alpha=%d want %d", phase, width, height, x, y, a, expected)
			}
		}
	}
	fmt.Printf("%s %s %dx%d body alpha=%d\n", name, phase, width, height, want>>8)
	return nil
}
