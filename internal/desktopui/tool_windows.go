package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// terminalVisibleLines bounds the scrollback the terminal window paints. The
// session keeps more history than this; only the tail is on screen.
const terminalVisibleLines = 30

// Terminal renders the remote shell window. The caller owns the state and only
// hands the view a snapshot, so the window can repaint from any goroutine that
// can reach its Update.
type Terminal struct {
	Snapshot func()
	Title    string
	Status   string
	Lines    []string // scrollback, oldest first
	Partial  string   // the line the host has not terminated yet
	Input    string
	OnSubmit func()
	OnClose  func()
}

func (t *Terminal) View() {
	mount()
	if t.Snapshot != nil {
		ui.Watch(revision, func(_, _ uint64) { t.Snapshot() })
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colPage)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(46), s.NoShrink(true), s.Padding(0, 14), s.Gap(10), s.Align(s.Center), s.Background(colWhite), s.BorderColor(colLine), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(t.Title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Spacer()
			ui.Dynamic(func() {
				revision()
				if t.Status != "" {
					ui.Text(t.Status).Style(s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true))
				}
			})
			if t.OnClose != nil {
				ui.ButtonBase().Key("terminal-close").Style(s.Width(72), s.Height(28), s.Radius(4), s.Align(s.Center), s.Justify(s.Center)).Label("关闭").OnClick(t.OnClose).Children(func() {
					ui.Text("关闭").Style(s.FontSize(12), s.TextColor(colTxt)).PassThrough(true)
				})
			}
		})
		ui.Dynamic(func() {
			revision()
			lines := t.Lines
			if len(lines) > terminalVisibleLines {
				lines = lines[len(lines)-terminalVisibleLines:]
			}
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(12, 14), s.Gap(2), s.Background(s.RGB(0x14, 0x18, 0x1D))).Children(func() {
				if len(lines) == 0 && t.Partial == "" {
					ui.Text("正在等待被控端输出…").Style(s.FontSize(12), s.TextColor(s.RGB(0x8A, 0x93, 0x9E)))
				}
				for i, line := range lines {
					ui.Text(line).Key(i).Style(s.FontSize(12), s.TextColor(s.RGB(0xE6, 0xE9, 0xEC)), s.Width(s.Fill), s.SingleLine(true))
				}
				if t.Partial != "" {
					ui.Text(t.Partial).Key("partial").Style(s.FontSize(12), s.TextColor(s.RGB(0xE6, 0xE9, 0xEC)), s.Width(s.Fill), s.SingleLine(true))
				}
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(52), s.NoShrink(true), s.Padding(10, 14), s.Gap(8), s.Align(s.Center), s.Background(colWhite), s.BorderColor(colLine), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			ui.TextInputBase(editSignal(&t.Input)).
				Placeholder("输入命令后回车发送，Ctrl+C 发送中断").
				OnSubmit(action(t.OnSubmit)).Key("terminal-input").Style(s.Grow(1), s.Height(32), s.Padding(0, 10, 0, 10), s.Radius(4), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.FontSize(13), s.TextColor(colTxt))
			ui.ButtonBase().Key("terminal-send").Style(s.Width(84), s.Height(32), s.Radius(4), s.Background(colBlueD), s.Align(s.Center), s.Justify(s.Center)).Label("发送").
				Disabled(t.OnSubmit == nil).OnClick(action(t.OnSubmit)).Children(func() {
				ui.Text("发送").Style(s.FontSize(13), s.TextColor(colWhite)).PassThrough(true)
			})
		})
	})
}

// PortMapEntry is one forwarded TCP channel as the window lists it.
type PortMapEntry struct {
	Channel string
	Target  string
	State   string
}

// PortMap renders the TCP forwarding window: a start form plus the live list of
// forwarded channels.
type PortMap struct {
	Snapshot  func()
	Title     string
	LocalPort string
	Target    string
	Status    string
	Entries   []PortMapEntry
	Running   bool
	OnStart   func()
	OnStop    func()
	OnClose   func()
}

func (p *PortMap) View() {
	mount()
	if p.Snapshot != nil {
		ui.Watch(revision, func(_, _ uint64) { p.Snapshot() })
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colPage)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(46), s.NoShrink(true), s.Padding(0, 14), s.Gap(10), s.Align(s.Center), s.Background(colWhite), s.BorderColor(colLine), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text(p.Title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Spacer()
			if p.OnClose != nil {
				ui.ButtonBase().Key("portmap-close").Style(s.Width(72), s.Height(28), s.Radius(4), s.Align(s.Center), s.Justify(s.Center)).Label("关闭").OnClick(p.OnClose).Children(func() {
					ui.Text("关闭").Style(s.FontSize(12), s.TextColor(colTxt)).PassThrough(true)
				})
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(16), s.Gap(10)).Children(func() {
			ui.Text("把本机端口转发到被控端内网地址：连接 127.0.0.1:本机端口 即等于连接被控端的目标地址。").
				Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.TextInputBase(editSignal(&p.LocalPort)).
					Placeholder("本机端口").Key("portmap-local").Style(s.Width(110), s.Height(32), s.Padding(0, 10, 0, 10), s.Radius(4), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.FontSize(13), s.TextColor(colTxt)).Label("本机端口")
				ui.TextInputBase(editSignal(&p.Target)).
					Placeholder("被控端目标地址，例如 10.0.0.5:3389").
					OnSubmit(p.OnStart).Key("portmap-target").Style(s.Grow(1), s.Height(32), s.Padding(0, 10, 0, 10), s.Radius(4), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.FontSize(13), s.TextColor(colTxt)).Label("目标地址")

				ui.Dynamic(func() {
					revision()
					if p.Running {
						ui.ButtonBase().Key("portmap-stop").Style(s.Width(96), s.Height(32), s.Radius(4), s.Background(colLine), s.Align(s.Center), s.Justify(s.Center)).Label("停止").
							Disabled(p.OnStop == nil).OnClick(p.OnStop).Children(func() {
							ui.Text("停止").Style(s.FontSize(13), s.TextColor(colTxt)).PassThrough(true)
						})
					} else {
						ui.ButtonBase().Key("portmap-start").Style(s.Width(96), s.Height(32), s.Radius(4), s.Background(colBlueD), s.Align(s.Center), s.Justify(s.Center)).Label("开始转发").
							Disabled(p.OnStart == nil).OnClick(p.OnStart).Children(func() {
							ui.Text("开始转发").Style(s.FontSize(13), s.TextColor(colWhite)).PassThrough(true)
						})
					}
				})
			})
			ui.Dynamic(func() {
				revision()
				if p.Status != "" {
					ui.Text(p.Status).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
				}
			})
		})
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Width(s.Fill), s.Background(colLine))
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(16), s.Gap(6)).Children(func() {
			ui.Text("已转发的通道").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Dynamic(func() {
				revision()
				if len(p.Entries) == 0 {
					ui.Text("暂无连接。启动转发后，本机每建立一条连接都会在此列出。").Style(s.FontSize(12), s.TextColor(colTxt3))
				}
				for i, e := range p.Entries {
					ui.Row().Key(i).Style(s.Width(s.Fill), s.Height(26), s.NoShrink(true), s.Gap(12), s.Align(s.Center)).Children(func() {
						ui.Text(e.Channel).Style(s.Width(72), s.NoShrink(true), s.FontSize(12), s.TextColor(colTxt2))
						ui.Text(e.Target).Style(s.Grow(1), s.FontSize(12), s.TextColor(colTxt), s.SingleLine(true))
						ui.Text(e.State).Style(s.Width(96), s.NoShrink(true), s.FontSize(12), s.TextColor(colTxt2))
					})
				}
			})
		})
	})
}
