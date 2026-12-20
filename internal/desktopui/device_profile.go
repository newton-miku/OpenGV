package desktopui

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// DeviceProfile is a value copy of the fields visible to the same account.
// It deliberately cannot hold a MAC, UUID, IP address or login credential.
// The zero value means no information was shared for this directory row.
type DeviceProfile struct {
	Type, OS, OSVersion   string
	CPU, GPU, Motherboard string
	MemoryMiB             uint64
}

func (p DeviceProfile) system() string {
	os := p.OS
	switch strings.ToLower(os) {
	case "windows":
		os = "Windows"
	case "linux":
		os = "Linux"
	case "darwin":
		os = "macOS"
	case "android":
		os = "Android"
	case "ios":
		os = "iOS"
	}
	return strings.TrimSpace(os + " " + p.OSVersion)
}

func (p DeviceProfile) kind() string {
	switch p.Type {
	case "desktop":
		return "台式机"
	case "laptop":
		return "笔记本电脑"
	case "server":
		return "服务器"
	case "vm":
		return "虚拟机"
	case "phone":
		return "手机"
	case "tablet":
		return "平板电脑"
	case "other":
		return "其他"
	}
	return ""
}

func (p DeviceProfile) memory() string {
	switch {
	case p.MemoryMiB == 0:
		return ""
	case p.MemoryMiB%1024 == 0:
		return fmt.Sprintf("%d GiB", p.MemoryMiB/1024)
	default:
		return fmt.Sprintf("%d MiB", p.MemoryMiB)
	}
}

// Read the selected peer's latest snapshot on each UI revision. An omitted
// field must replace, not inherit, a previously displayed value.
func accountDeviceInfoCard(d AccountDevice) {
	p := d.Profile
	ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(4), s.Align(s.Stretch)).Children(func() {
		ui.Text("设备信息").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(colTxt))
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(4), s.Radius(6), s.Background(colField)).Children(func() {
			ui.Text(d.Name).Style(s.Width(s.Fill), s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
			status := "离线"
			if d.Online {
				status = "在线"
			}
			ui.Text("设备 ID："+formatAssistID(d.ID)+" · "+status).Style(s.FontSize(12), s.TextColor(colTxt2))
		})
		if p == (DeviceProfile{}) {
			note := "暂无设备资料。对方可能未共享，或客户端、服务版本较旧。"
			if !d.Online {
				note += "可在对方上线并共享后刷新。"
			} else {
				note += "可在对方的「账户」中开启「" + profileToggle + "」后刷新。"
			}
			ui.Text(note).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(colTxt2))
			return
		}
		for _, row := range [][2]string{
			{"系统", p.system()}, {"CPU", p.CPU}, {"显卡", p.GPU}, {"物理内存", p.memory()},
			{"设备类型", p.kind()}, {"主板", p.Motherboard},
		} {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(10), s.Align(s.Start)).Children(func() {
				ui.Text(row[0]).Style(s.Width(76), s.NoShrink(true), s.FontSize(13), s.TextColor(colTxt2))
				value, color := row[1], colTxt
				if value == "" {
					value, color = "未提供", colTxt2
				}
				ui.Text(value).Style(s.MinWidth(0), s.Grow(1), s.Basis(0), s.FontSize(13), s.TextColor(color))
			})
		}
		settingsDivider()
		note := "以上是该设备最近共享的资料，并非实时检测结果。"
		if !d.Online {
			note = "设备离线，显示的是上次共享的资料，可能已过期。"
		}
		ui.Text(note).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTxt2))
	})
}
