package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Only the test executable has this entry point: MyGo's native loop needs
// the main goroutine. The shipping client gets no picker-test flag.
func TestMain(m *testing.M) {
	if os.Getenv("OGV_TEST_APP_WINDOW") == "1" && os.Getenv("OGV_APP_PROXY_FIXTURE") == "1" {
		if err := runAppProxyFixture(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("OGV_PICKER_FIXTURE_CHILD") == "1" && os.Getenv("OGV_MYGO_PICKER_TEST") == "1" {
		if err := runSingleFilePickerFixture(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runSingleFilePickerFixture() error {
	title, dir := os.Getenv("OGV_PICKER_FIXTURE_TITLE"), os.Getenv("OGV_PICKER_FIXTURE_DIR")
	if title == "" || !filepath.IsAbs(dir) {
		return errors.New("missing native picker fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	done := make(chan error, 1)
	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{Title: title, Width: 480, Height: 220, Content: ui.View(func(c *ui.Context) { ui.Text(c, "仅测试一次本机文件选择与保存") })})
		w.OnClosed(cancel)
		go func() {
			defer mygo.App.Quit()
			p := newSingleFilePicker(w)
			err := func() error {
				src, err := p.chooseSource(ctx)
				if err != nil {
					return fmt.Errorf("native open: %w", err)
				}
				defer src.Close()
				if src.Offer().Name != "发送样本.bin" {
					return errors.New("wrong source choice")
				}
				if rx, e := p.chooseDestination(ctx, src.Offer()); rx != nil || !errors.Is(e, errPickerDismissed) {
					if rx != nil {
						rx.Close()
					}
					return fmt.Errorf("canceled save: %v", e)
				}
				if extra, e := p.chooseSource(ctx); extra != nil || !errors.Is(e, errPickerDismissed) {
					if extra != nil {
						extra.Close()
					}
					return fmt.Errorf("canceled open: %v", e)
				}
				rx, err := p.chooseDestination(ctx, src.Offer())
				if err != nil {
					return fmt.Errorf("native save: %w", err)
				}
				defer rx.Close()
				if _, err = io.Copy(rx, src); err != nil {
					return err
				}
				return rx.Commit()
			}()
			done <- err
		}()
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	// Normal Quit also closes the owner, so ctx.Done() is not the result.
	// Join the worker that validated and committed the selected content.
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		return errors.New("picker worker did not finish after window shutdown")
	}
}

func TestSingleFilePickerNative(t *testing.T) {
	if os.Getenv("OGV_MYGO_PICKER_TEST") != "1" {
		t.Skip("set OGV_MYGO_PICKER_TEST=1 on an interactive Windows desktop")
	}
	dir := t.TempDir()
	data := bytes.Repeat([]byte{0, 255, 3, 185}, 20003)
	if err := os.WriteFile(filepath.Join(dir, "发送样本.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	title := "MyGo File Picker Fixture - " + rand.Text()
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, exe, "-test.run=^$")
	// The host package writes its process log in the working directory.
	// Keep it separate so the file-choice directory has no ignored entries.
	child.Dir = t.TempDir()
	child.Env = append(os.Environ(), "OGV_PICKER_FIXTURE_CHILD=1", "OGV_PICKER_FIXTURE_TITLE="+title, "OGV_PICKER_FIXTURE_DIR="+dir)
	var log bytes.Buffer
	child.Stdout, child.Stderr = &log, &log
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if child.ProcessState == nil {
			_ = child.Wait()
		}
	}()
	script, err := filepath.Abs(filepath.Join("..", "..", "tools", "smoke_single_file_picker.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	probe := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NoLogo", "-NonInteractive", "-File", script, "-FixturePID", strconv.Itoa(child.Process.Pid), "-OwnerTitle", title, "-FixtureDir", dir)
	probe.WaitDelay = time.Second
	out, err := probe.CombinedOutput()
	if err != nil {
		cancel()
		_ = child.Wait()
		t.Fatalf("native picker probe: %v\n%s\n%s", err, out, log.String())
	}
	t.Log(string(out))
	if err = child.Wait(); err != nil {
		t.Fatalf("fixture: %v\n%s", err, log.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "我的副本.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("native round trip differs: %v", err)
	}
	ls, err := os.ReadDir(dir)
	if err != nil || len(ls) != 2 {
		t.Fatalf("unexpected output after cancel/commit: %v %v", ls, err)
	}
}
