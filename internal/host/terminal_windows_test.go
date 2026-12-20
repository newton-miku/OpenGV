package host

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestConsoleCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c, err := openPowerShell(ctx, 80, 24); !errors.Is(err, context.Canceled) || c != nil {
		t.Fatal("cancelled console was started")
	}
}

// Explicit opt-in: run only the built-in Windows shell as this interactive
// user. No listeners, accounts, remote input, files or desktop injection.
func TestPowerShellConsoleNative(t *testing.T) {
	if os.Getenv("OGV_TEST_CONPTY") != "1" {
		t.Skip("set OGV_TEST_CONPTY=1 on an interactive Windows session")
	}
	for _, mode := range []string{"natural", "cancel", "cancel-with-output"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			c, err := openPowerShell(ctx, 120, 40)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			read := make(chan []byte, 32)
			go func() {
				defer close(read)
				b := make([]byte, 8192)
				for {
					n, err := c.Read(b)
					if n > 0 {
						select {
						case read <- bytes.Clone(b[:n]):
						case <-ctx.Done():
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
			var buf strings.Builder
			wait := func(str string) {
				t.Helper()
				for !strings.Contains(buf.String(), str) {
					select {
					case <-ctx.Done():
						t.Fatalf("missing expected %q after %d bytes: %v", str, buf.Len(), ctx.Err())
					case b, ok := <-read:
						if !ok {
							t.Fatalf("early exit before %q after %d bytes", str, buf.Len())
						}
						if buf.Len() > 1<<20 {
							t.Fatal("excessive output")
						}
						buf.Write(b)
					}
				}
				buf.Reset()
			}
			wait("PS ")
			if err := c.Resize(100, 25); err != nil {
				t.Fatal(err)
			}
			send := func(text string) {
				t.Helper()
				if _, err := io.WriteString(c, text+"\r"); err != nil {
					t.Fatal(err)
				}
			}
			send("Write-Output ('ogv-' + (20 + 22))")
			wait("ogv-42")
			switch mode {
			case "natural":
				send("exit")
			case "cancel":
				cancel()
			case "cancel-with-output":
				send("1..2000 | ForEach-Object { 'test-output' }")
				wait("test-output")
				cancel()
			}
			select {
			case <-c.(*powerShellConsole).done:
			case <-time.After(6 * time.Second):
				t.Fatal("console did not stop")
			}
			if err := c.Resize(100, 24); err == nil {
				t.Fatal("resized a closed console")
			}
		})
	}
}
