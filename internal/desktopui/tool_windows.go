package desktopui

import (
	"github.com/egoist/mygo/ui"
)

// terminalVisibleLines bounds the scrollback the terminal window paints. The
// session keeps more history than this; only the tail is on screen.
const terminalVisibleLines = 30

// Terminal renders the remote shell window. The caller owns the state and only
// hands the view a snapshot, so the window can repaint from any goroutine that
// can reach its Update.
type Terminal struct {
	Title    string
	Status   string
	Lines    []string // scrollback, oldest first
	Partial  string   // the line the host has not terminated yet
	Input    string
	OnSubmit func()
	OnClose  func()
}

func (t *Terminal) View(c *ui.Context) {
	ui.Column(c).FillWidth().FillHeight().Background(colPage).Children(func() {
		ui.Row(c).FillWidth().Height(46).Shrink(0).Padding(0, 14).Gap(10).AlignItems(ui.Center).
			Background(colWhite).BorderWidth(0, 0, 1, 0).BorderColor(colLine).Children(func() {
			ui.Text(c, t.Title).FontSize(15).Bold().TextColor(colTxt)
			ui.Spacer(c)
			if t.Status != "" {
				ui.Text(c, t.Status).FontSize(12).TextColor(colTxt2).SingleLine()
			}
			if t.OnClose != nil {
				ui.ButtonBase(c.Key("terminal-close")).Size(72, 28).Radius(4).Center().Label("关闭").OnClick(t.OnClose).Children(func() {
					ui.Text(c, "关闭").FontSize(12).TextColor(colTxt).PassThrough()
				})
			}
		})
		lines := t.Lines
		if len(lines) > terminalVisibleLines {
			lines = lines[len(lines)-terminalVisibleLines:]
		}
		ui.Column(c).FillWidth().Grow(1).Padding(12, 14).Gap(2).Background(ui.RGB(0x14, 0x18, 0x1D)).Children(func() {
			if len(lines) == 0 && t.Partial == "" {
				ui.Text(c, "正在等待被控端输出…").FontSize(12).TextColor(ui.RGB(0x8A, 0x93, 0x9E))
			}
			for i, line := range lines {
				ui.Text(c.Key(i), line).FontSize(12).TextColor(ui.RGB(0xE6, 0xE9, 0xEC)).FillWidth().SingleLine()
			}
			if t.Partial != "" {
				ui.Text(c.Key("partial"), t.Partial).FontSize(12).TextColor(ui.RGB(0xE6, 0xE9, 0xEC)).FillWidth().SingleLine()
			}
		})
		ui.Row(c).FillWidth().Height(52).Shrink(0).Padding(10, 14).Gap(8).AlignItems(ui.Center).
			Background(colWhite).BorderWidth(1, 0, 0, 0).BorderColor(colLine).Children(func() {
			ui.TextInputBase(c.Key("terminal-input"), &t.Input).Grow(1).Height(32).PaddingX(10).Radius(4).
				Background(colWhite).Border(1, colLine).Placeholder("输入命令后回车发送，Ctrl+C 发送中断").FontSize(13).
				TextColor(colTxt).OnSubmit(t.OnSubmit)
			ui.ButtonBase(c.Key("terminal-send")).Size(84, 32).Radius(4).Background(colBlueD).Center().Label("发送").
				Disabled(t.OnSubmit == nil).OnClick(t.OnSubmit).Children(func() {
				ui.Text(c, "发送").FontSize(13).TextColor(colWhite).PassThrough()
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

func (p *PortMap) View(c *ui.Context) {
	ui.Column(c).FillWidth().FillHeight().Background(colPage).Children(func() {
		ui.Row(c).FillWidth().Height(46).Shrink(0).Padding(0, 14).Gap(10).AlignItems(ui.Center).
			Background(colWhite).BorderWidth(0, 0, 1, 0).BorderColor(colLine).Children(func() {
			ui.Text(c, p.Title).FontSize(15).Bold().TextColor(colTxt)
			ui.Spacer(c)
			if p.OnClose != nil {
				ui.ButtonBase(c.Key("portmap-close")).Size(72, 28).Radius(4).Center().Label("关闭").OnClick(p.OnClose).Children(func() {
					ui.Text(c, "关闭").FontSize(12).TextColor(colTxt).PassThrough()
				})
			}
		})
		ui.Column(c).FillWidth().Shrink(0).Padding(16).Gap(10).Children(func() {
			ui.Text(c, "把本机端口转发到被控端内网地址：连接 127.0.0.1:本机端口 即等于连接被控端的目标地址。").
				FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Row(c).FillWidth().Height(34).Shrink(0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.TextInputBase(c.Key("portmap-local"), &p.LocalPort).Width(110).Height(32).PaddingX(10).Radius(4).
					Background(colWhite).Border(1, colLine).Label("本机端口").Placeholder("本机端口").FontSize(13).TextColor(colTxt)
				ui.TextInputBase(c.Key("portmap-target"), &p.Target).Grow(1).Height(32).PaddingX(10).Radius(4).
					Background(colWhite).Border(1, colLine).Label("目标地址").Placeholder("被控端目标地址，例如 10.0.0.5:3389").
					FontSize(13).TextColor(colTxt).OnSubmit(p.OnStart)
				if p.Running {
					ui.ButtonBase(c.Key("portmap-stop")).Size(96, 32).Radius(4).Background(colLine).Center().Label("停止").
						Disabled(p.OnStop == nil).OnClick(p.OnStop).Children(func() {
						ui.Text(c, "停止").FontSize(13).TextColor(colTxt).PassThrough()
					})
				} else {
					ui.ButtonBase(c.Key("portmap-start")).Size(96, 32).Radius(4).Background(colBlueD).Center().Label("开始转发").
						Disabled(p.OnStart == nil).OnClick(p.OnStart).Children(func() {
						ui.Text(c, "开始转发").FontSize(13).TextColor(colWhite).PassThrough()
					})
				}
			})
			if p.Status != "" {
				ui.Text(c, p.Status).FontSize(12).TextColor(colTxt2).FillWidth()
			}
		})
		ui.Box(c).Height(1).Shrink(0).FillWidth().Background(colLine)
		ui.Column(c).FillWidth().Grow(1).Padding(16).Gap(6).Children(func() {
			ui.Text(c, "已转发的通道").FontSize(13).Bold().TextColor(colTxt)
			if len(p.Entries) == 0 {
				ui.Text(c, "暂无连接。启动转发后，本机每建立一条连接都会在此列出。").FontSize(12).TextColor(colTxt3)
			}
			for i, e := range p.Entries {
				ui.Row(c.Key(i)).FillWidth().Height(26).Shrink(0).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Text(c, e.Channel).Width(72).Shrink(0).FontSize(12).TextColor(colTxt2)
					ui.Text(c, e.Target).Grow(1).FontSize(12).TextColor(colTxt).SingleLine()
					ui.Text(c, e.State).Width(96).Shrink(0).FontSize(12).TextColor(colTxt2)
				})
			}
		})
	})
}
