package desktopui

import (
	"net"
	"net/netip"
	"strings"

	"github.com/egoist/mygo/ui"
	"opengv/internal/wake"
)

// The origin is captured when the dialog is opened. Account IDs and LAN
// endpoints are separate namespaces; never reuse connection form credentials.
type wakeTarget struct{ user, id, endpoint, name, lanIP string }
type wakeRequest struct {
	target          wakeTarget
	ip, mac, status string
	sent, open      bool
}

func (a *App) selectedWakeTarget() (wakeTarget, string) {
	if a.Nav != navDevice {
		return wakeTarget{}, "请先选择设备"
	}
	if a.outboundBlocked() {
		return wakeTarget{}, outboundLockMessage
	}
	if id := a.selectedAccountID; id != "" {
		d, ok := a.accountDevice(id)
		switch {
		case !a.Account.Configured || a.Account.Username == "":
			return wakeTarget{}, "请先登录设备所属的账户"
		case a.Account.Busy:
			return wakeTarget{}, "设备目录正在更新"
		case !ok:
			return wakeTarget{}, "设备已不在我的设备中"
		case d.Current:
			return wakeTarget{}, "当前选择的是本机"
		}
		return wakeTarget{user: a.Account.Username, id: id, name: d.Name}, ""
	}
	d := a.selected
	if d.Addr == "" {
		return wakeTarget{}, "请先选择设备"
	}
	if a.isLocalLANDevice(d) {
		return wakeTarget{}, "当前选择的是本机"
	}
	if current, ok := a.deviceAt(d.Addr); ok && (current.ID != d.ID || current.Name != d.Name || a.isLocalLANDevice(current)) {
		return wakeTarget{}, "所选设备已变化，请重新选择"
	}
	host := d.Addr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return wakeTarget{}, "该局域网设备未提供可绑定的私有 IPv4 地址"
	}
	return wakeTarget{id: d.ID, endpoint: d.Addr, name: d.Name, lanIP: ip.String()}, ""
}

func (a *App) wakeAction() (func(), string) {
	target, why := a.selectedWakeTarget()
	if why != "" {
		return nil, why
	}
	if a.OnWakeDevice == nil {
		return nil, "此客户端未启用局域网唤醒"
	}
	return func() {
		if now, why := a.selectedWakeTarget(); why != "" || now != target || a.OnWakeDevice == nil {
			return
		}
		a.wakeRequest = &wakeRequest{target: target, open: true, ip: target.lanIP}
	}, ""
}

func (a *App) submitWake(r *wakeRequest) {
	if r == nil || a.wakeRequest != r || !r.open || r.sent {
		return
	}
	if target, why := a.selectedWakeTarget(); why != "" || target != r.target || a.OnWakeDevice == nil {
		a.wakeRequest = nil
		return
	}
	ip, mac := strings.TrimSpace(r.ip), strings.TrimSpace(r.mac)
	if r.target.lanIP != "" {
		ip = r.target.lanIP // A discovery row cannot be redirected by form state.
	}
	if err := wake.Validate(ip, mac); err != nil {
		r.status = err.Error()
		return
	}
	if err := a.OnWakeDevice(ip, mac); err != nil {
		r.status = "唤醒请求未发送：" + err.Error()
		return
	}
	r.sent = true
	r.status = "已发送唤醒请求，不代表设备已上线。请稍后查看设备状态。"
}

func (a *App) deviceWakeDialog(c *ui.Context) {
	r := a.wakeRequest
	if r == nil {
		return
	}
	if target, why := a.selectedWakeTarget(); !r.open || why != "" || target != r.target || a.OnWakeDevice == nil {
		a.wakeRequest = nil
		return
	}
	w, h := c.Size()
	panel := ui.DialogBase(c, &r.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label("局域网唤醒").Size(min(420, max(1, w-32)), min(375, max(1, h-32))).Radius(8).Clip().Background(colWhite)
		ui.Column(c).Fill().Padding(16).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "远程开机 · "+r.target.name).FontSize(18).Bold().TextColor(colTxt).FillWidth()
			ui.Scroll(c.Key("wake-fields")).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(8).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, "请核对所选设备的有线网卡信息。两台电脑须在同一局域网，目标设备须启用网络唤醒。不会经账号服务转发。").FontSize(12).TextColor(colTxt2).FillWidth()
					ui.Text(c, "设备的局域网 IPv4").FontSize(12).TextColor(colTxt2)
					if r.target.lanIP != "" || r.sent {
						ui.Text(c, r.ip).FontSize(14).TextColor(colTxt)
					} else {
						accountInput(c.Key("wake-ip"), &r.ip, "目标 IPv4 地址", false, nil)
					}
					ui.Text(c, "网卡 MAC 地址（示例：02:11:22:33:44:55）").FontSize(12).TextColor(colTxt2)
					if r.sent {
						ui.Text(c, r.mac).FontSize(14).TextColor(colTxt)
					} else {
						accountInput(c.Key("wake-mac"), &r.mac, "目标 MAC 地址", false, nil)
					}
					if r.status != "" {
						ui.Text(c.Key("wake-status"), r.status).Role(ui.RoleStatus).FillWidth().FontSize(13).TextColor(colTxt)
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
				label := "取消"
				if r.sent {
					label = "关闭"
				}
				accountButton(c.Key("wake-cancel"), label, func() { r.open = false; a.wakeRequest = nil }, false)
				if !r.sent {
					accountButton(c.Key("wake-submit"), "发送唤醒请求", func() { a.submitWake(r) }, true)
				}
			})
		})
	})
	if !r.open || panel.Valid() && panel.Dismissed() {
		a.wakeRequest = nil
	}
}
