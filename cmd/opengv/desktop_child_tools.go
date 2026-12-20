package main

import (
	"context"
	"errors"
	"io"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Local parent -> child, after the single startup record. Only window
// selectors are legal, never a path, command, input event or grant. Closing
// the inherited pipe still ends the child, as does any unexpected byte.
var directoryTools = [...]string{
	1: desktopui.DeviceToolTerminal,
	2: desktopui.DeviceToolFiles,
	3: desktopui.DeviceToolPortMap,
}

func (r desktopChildRequest) allowToolWindow() bool {
	return r.Access == account.DesktopDirectory && !r.ViewOnly
}

func readDesktopToolRequests(r io.ByteReader, allowed bool, open func(string)) {
	for {
		b, err := r.ReadByte()
		if err != nil || !allowed || b == 0 || int(b) >= len(directoryTools) {
			return
		}
		open(directoryTools[b])
	}
}

// A rendered window owns one bounded writer. Never block the directory UI
// on child I/O; a retired window cannot dispatch into a later session.
func desktopToolLauncher(live context.Context, w io.Writer) func(string) error {
	queue := make(chan byte, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-live.Done():
				return
			case b := <-queue:
				if live.Err() != nil {
					return
				}
				if n, err := w.Write([]byte{b}); err != nil || n != 1 {
					return
				}
			}
		}
	}()
	return func(tool string) error {
		for n, name := range directoryTools {
			if n == 0 || tool != name {
				continue
			}
			select {
			case <-live.Done():
				return errors.New("会话窗口已结束")
			case <-done:
				return errors.New("会话窗口不可用")
			default:
			}
			select {
			case queue <- byte(n):
				return nil
			default:
				return errors.New("正在打开工具，请稍后重试")
			}
		}
		return errors.New("不支持的会话工具")
	}
}

// Recheck at UI dispatch: the session may have ended, or reported a
// restricted scope since the user clicked the device card. Opening the
// manager does not start a shell or bypass the terminal permission prompt.
func (p *livePresenter) scheduleDirectoryTool(ctx context.Context, tool string) {
	open := p.toolOpener(tool)
	if open == nil || p.schedule == nil || ctx.Err() != nil {
		return
	}
	p.schedule(func() {
		p.mu.Lock()
		m := &p.model
		active := !p.closed && !m.ended && m.videoReady && m.quality.authorized &&
			!m.limitedAssist && p.toolControl != nil
		p.mu.Unlock()
		if active && ctx.Err() == nil {
			open()
		}
	})
}
