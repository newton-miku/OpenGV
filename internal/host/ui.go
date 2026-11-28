// ui.go —— 被控端窗口：显示连接码、本机信息与会话状态。
package host

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"

	"opengv/internal/view"
	"opengv/internal/winapi"
)

func localIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	best, bestScore := "127.0.0.1", 0
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.To4() == nil {
			continue
		}
		ip := ipn.IP.String()
		score := 1
		switch {
		case strings.HasPrefix(ip, "192.168."):
			score = 4
		case strings.HasPrefix(ip, "10."):
			score = 3
		case strings.HasPrefix(ip, "172."):
			score = 2
		case strings.HasPrefix(ip, "169.254."):
			score = 0
		}
		if score > bestScore {
			best, bestScore = ip, score
		}
	}
	return best
}

// startUI 建立被控端窗口并运行消息泵（必须在固定 OS 线程上）。
func (h *Host) startUI(ctrlPort int) {
	runtime.LockOSThread()
	winapi.SetDpiAware()
	ui, err := view.CreateHostUI("OpenGV 被控端", 460, 520)
	if err != nil {
		log.Printf("host UI unavailable: %v", err)
		return
	}
	h.SetUI(ui)
	defer h.SetUI(nil)
	name, _ := os.Hostname()
	ui.SetLocal(name, fmt.Sprintf("%s:%d", localIPv4(), ctrlPort))
	code := h.password
	if h.noAuth {
		code = "免密"
	}
	ui.SetCode(code)
	ui.SetStatus("等待控制端连接…", "", false)
	var shown *ConsentRequest
	for {
		switch ev := ui.Pump(200); ev {
		case view.HostEvToggle:
			on := view.HostEnabled()
			h.SetEnabled(on)
			log.Printf("Allow remote control: %v", on)
		case view.HostEvAllow, view.HostEvDeny:
			if shown != nil && shown.Answer(ev == view.HostEvAllow) {
				ui.ClearRequest()
			}
		case view.HostEvQuit:
			log.Printf("Host UI requested exit")
			os.Exit(0)
		case view.HostEvClosed:
			h.SetEnabled(false)
			return
		}
		if pending := h.PendingConsent(); pending != shown {
			shown = pending
			if shown != nil {
				ui.SetRequest(shown.Peer())
			} else {
				ui.ClearRequest()
			}
		}
	}
}

// setPeer 更新窗口上的会话状态。
func (h *Host) setPeer(peer string, connected bool) {
	ui := h.ui.Load()
	if ui == nil {
		return
	}
	if connected {
		ui.SetStatus("已连接", peer, true)
	} else {
		ui.SetStatus("等待控制端连接…", "", false)
	}
}
