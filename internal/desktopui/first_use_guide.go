package desktopui

import (
	"strconv"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var firstUseSteps = [...]struct{ title, body string }{
	{"选择设备或邀请伙伴", "从左侧选择局域网设备；登录后，也可从「我的设备」选择。请伙伴帮忙时，在本机设备 ID 旁点「复制并分享」，把邀请链接发给对方；收到请求后仍须你同意。"},
	{"只看屏幕，还是操作电脑？", "「观看模式」不操作对方的键鼠。需要操作时，选「远程控制」或「进入桌面」。收到请求先核对对方和权限；结束时，在会话窗口点「断开连接」。"},
	{"先用自动画质", "默认用自动推荐，画质会随可用带宽调整。想自己指定帧率或带宽上限，再到「设置 → 高级设置」调整；常规设置里可以恢复自动推荐。"},
}

// Only this snapshot goes to the host store. Replay is local to this window.
type firstUseProgress struct {
	step                      int
	dismissed, qualityTipSeen bool
}

// FirstUseGuide is UI-thread state. Its zero value adds nothing to the home page.
type FirstUseGuide struct {
	progress                   firstUseProgress
	save                       func(step int, dismissed bool, qualityTipSeen bool) error
	replaying                  bool
	replayStep                 int
	qualityTipOpen, saveFailed bool
	deviceTip                  firstUseDevice
	deviceTipOffered           bool
}

// ConfigureFirstUseGuide binds existing local progress without writing or navigating.
// Without a store, the guide is still available on explicit replay.
func (a *App) ConfigureFirstUseGuide(step int, dismissed bool, qualityTipSeen bool, save func(step int, dismissed bool, qualityTipSeen bool) error) {
	a.FirstUseGuide = FirstUseGuide{
		progress: firstUseProgress{min(max(step, 0), len(firstUseSteps)-1), dismissed, qualityTipSeen},
		save:     save,
	}
}

func (g *FirstUseGuide) commit(p firstUseProgress) {
	if p == g.progress {
		return
	}
	g.progress = p // This window honors the action even if the disk write fails.
	if g.save != nil {
		g.saveFailed = g.save(p.step, p.dismissed, p.qualityTipSeen) != nil
	}
}

func (g *FirstUseGuide) homeVisible() bool {
	return g.replaying || (g.save != nil && !g.progress.dismissed)
}

func (g *FirstUseGuide) pageIndex() int {
	if g.replaying {
		return g.replayStep
	}
	return g.progress.step
}

// A guide is never placed over consent or offered in the middle of a live session.
// LANSessionWindows is a roster snapshot; no Show/Decide/Connect action is invoked.
func (a *App) firstUseInterrupted() bool {
	return a.assistBusy || a.assistConsentOpen || a.pendingAssistance() != nil || a.outboundBlocked() ||
		a.sessionsOpen || a.Account.Desktop.OutgoingID != "" || a.Account.Desktop.OnCancel != nil ||
		(a.LANSessionWindows != nil && len(a.LANSessionWindows()) != 0)
}

// ReplayFirstUseGuide opens the home guide explicitly. A replay never clears
// a durable dismissal or re-arms the first-use hint. Leave active consent alone.
func (a *App) ReplayFirstUseGuide() {
	if a.firstUseInterrupted() {
		return
	}
	g := &a.FirstUseGuide
	g.replaying, g.replayStep, g.qualityTipOpen = true, 0, false
	if a.Nav != navRemote {
		a.setNav(navRemote)
	}
}

// Only an explicit replay is transient. Browsing away from it must not
// make a previously dismissed guide reappear on a later home visit.
func (a *App) firstUseNavChanged(n int) {
	g := &a.FirstUseGuide
	g.qualityTipOpen = false
	g.deviceTip = firstUseDevice{}
	// SelectDevice/SelectAccountDevice have already populated the target. Check
	// replay before clearing it so leaving an explicit replay never raises a hint.
	if n == navDevice && !g.deviceTipOffered && g.wantsDeviceTip() && !a.firstUseInterrupted() {
		target := a.guideDevice()
		if target != (firstUseDevice{}) {
			g.deviceTip = target
		}
	}
	if n != navRemote {
		g.replaying = false
	}
}

func (a *App) turnGuidePage(from, to int) {
	g := &a.FirstUseGuide
	if a.Nav != navRemote || a.firstUseInterrupted() || !g.homeVisible() || from != g.pageIndex() || to < 0 || to >= len(firstUseSteps) {
		return
	}
	if g.replaying {
		g.replayStep = to
		return
	}
	p := g.progress
	p.step = to
	g.commit(p)
}

func (a *App) finishGuide(from int, skip bool) {
	g := &a.FirstUseGuide
	if a.Nav != navRemote || a.firstUseInterrupted() || !g.homeVisible() || from != g.pageIndex() || (!skip && from != len(firstUseSteps)-1) {
		return
	}
	p := g.progress
	if !p.dismissed {
		p.step = from
	}
	p.dismissed = true
	if skip {
		p.qualityTipSeen = true
		g.qualityTipOpen = false
	}
	g.replaying = false
	g.commit(p)
}

// FirstUseAdvancedChanged is called by the explicit advanced-settings navigation,
// not by painting the panel. Reopening, repainting or dismissing never writes twice.
func (a *App) FirstUseAdvancedChanged(open bool) {
	g := &a.FirstUseGuide
	g.qualityTipOpen = open && g.save != nil && !g.progress.qualityTipSeen && !a.firstUseInterrupted()
	if g.qualityTipOpen {
		p := g.progress
		p.qualityTipSeen = true
		g.commit(p)
	}
}

func guideLink(label string, run func()) {
	b := ui.ButtonBase().Style(style.Height(28), style.NoShrink(true), style.Padding(0, 8, 0, 8), style.Radius(4), style.Align(style.Center), style.Justify(style.Center)).Label(label).OnClick(action(run))
	b.Style(style.Hover(style.Background(colBluePale)), style.Focused(style.Background(colBluePale)))
	b.Children(func() {
		ui.Text(label).Style(style.FontSize(12), style.TextColor(colBlueD), style.NoWrap(true)).PassThrough(true)
	})
}

func (a *App) guideSaveNotice() {
	ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
		ui.Text("本次选择已生效，教学进度未保存；下次打开可能再次提示。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Grow(1), style.MinWidth(0))
		guideLink("收起提示", func() { a.FirstUseGuide.saveFailed = false })
	})
}

// Render in normal page flow, not a dialog: devices, inputs and connect actions
// remain usable without a single guide click. No widget requests focus.
func (a *App) firstUseHomeCard() {
	c := ui.Current()
	g := &a.FirstUseGuide
	if (!g.homeVisible() && !g.saveFailed) || a.firstUseInterrupted() {
		return
	}
	space(10)
	if g.homeVisible() {
		i := g.pageIndex()
		s := firstUseSteps[i]
		width := c.Size().Get().Width
		compact := width < 760 // sidebar + gutters leave less than 440 DIP for the card
		ui.Column().Key("guide-card").Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.Radius(5), style.BorderWidth(1), style.BorderColor(colLine), style.Background(colWhite), style.Padding(10, 14), style.Gap(5), style.Align(style.Stretch)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Height(28), style.Gap(9), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Height(22), style.NoShrink(true), style.Padding(0, 8, 0, 8), style.Radius(4), style.Align(style.Center), style.Justify(style.Center), style.Background(colBluePale)).Children(func() {
					ui.Text("使用引导  "+strconv.Itoa(i+1)+" / "+strconv.Itoa(len(firstUseSteps))).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(colBlueD), style.NoWrap(true))
				})
				if !compact {
					ui.Text(s.title).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt), style.MinWidth(0), style.SingleLine(true))
				}
				ui.Spacer()
				guideLink("跳过教学", func() { a.finishGuide(i, true) })
			})
			if compact {
				ui.Text(s.title).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Width(style.Fill))
			}
			ui.Text(s.body).Style(style.FontSize(13), style.TextColor(colTxt), style.Width(style.Fill), style.MinWidth(0))
			ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Gap(7), style.Align(style.Center)).Children(func() {
				if !compact {
					hint := "可以直接连接，不必看完引导"
					if i == len(firstUseSteps)-1 {
						hint = "以后可在常规设置里重看"
					}
					ui.Text(hint).Style(style.FontSize(12), style.TextColor(colTxt2), style.MinWidth(0), style.SingleLine(true))
				}
				ui.Spacer()
				if i > 0 {
					accountButton("上一步", func() { a.turnGuidePage(i, i-1) }, false)
				}
				if i+1 < len(firstUseSteps) {
					accountButton("下一步", func() { a.turnGuidePage(i, i+1) }, true)
				} else {
					accountButton("完成教学", func() { a.finishGuide(i, false) }, true)
				}
			})
		})
	}
	if g.saveFailed {
		a.guideSaveNotice()
	}
}

// A device hint lives only on the first selected remote device in this window.
// Address and account ID use separate namespaces. Neither is ever persisted.
type firstUseDevice struct{ accountID, addr string }

func (a *App) firstUseDeviceModes(t firstUseDevice) (watch, control bool) {
	if t.accountID != "" {
		// These two read-only queries are precisely what the existing buttons use.
		_, watchAction, _ := a.accountWatchAction(t.accountID)
		_, intent := a.accountDetailState(t.accountID)
		return watchAction != nil, intent == detailConnect
	}
	if t.addr == "" || a.hasControlSession(t.addr) {
		return false, false
	}
	if d, ok := a.deviceAt(t.addr); !ok || a.isLocalLANDevice(d) {
		return false, false
	}
	return a.OnWatch != nil, a.OnConnect != nil
}

func (a *App) guideDevice() firstUseDevice {
	target := firstUseDevice{accountID: a.selectedAccountID}
	if target.accountID == "" {
		target.addr = a.selected.Addr
	}
	return target
}

func (g *FirstUseGuide) wantsDeviceTip() bool {
	return g.save != nil && !g.replaying && !g.progress.dismissed && g.progress.step == 0
}

func (a *App) showingDeviceTip(target firstUseDevice) (watch, control bool) {
	g := &a.FirstUseGuide
	if target == (firstUseDevice{}) || g.deviceTip != target || !g.wantsDeviceTip() ||
		a.Nav != navDevice || a.firstUseInterrupted() || a.guideDevice() != target {
		return false, false
	}
	return a.firstUseDeviceModes(target)
}

func (a *App) acknowledgeDeviceTip(target firstUseDevice) {
	if watch, control := a.showingDeviceTip(target); !watch && !control {
		return
	}
	g := &a.FirstUseGuide
	g.deviceTip = firstUseDevice{}
	p := g.progress
	p.step = 1
	g.commit(p)
}

// FirstUseDeviceTip explains the existing buttons. Painting never requests a
// session, changes permissions or records progress. An explicit acknowledgement
// advances the home tutorial once; otherwise the device actions work as usual.
func (a *App) FirstUseDeviceTip() {
	g := &a.FirstUseGuide
	target := g.deviceTip
	if watch, canControl := a.showingDeviceTip(target); watch || canControl {
		g.deviceTipOffered = true // In-memory only: switching devices must not repeat the hint.
		control := "远程控制"
		if target.addr != "" {
			control = "进入桌面"
		}
		text := "「观看模式」只看画面；需要操作时才选「" + control + "」。以当前设备可用的按钮为准。"
		if !watch {
			text = "这台设备当前没有可用的观看模式。需要操作对方电脑时，才选「" + control + "」。"
		} else if !canControl {
			text = "这台设备当前只支持「观看模式」：查看画面，不操作对方的键鼠。"
		}
		space(6)
		ui.Row().Key("device-guide").Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(8, 12), style.Gap(8), style.Align(style.Center), style.Background(colBluePale), style.Radius(4)).Children(func() {
			ui.Text(text).Style(style.FontSize(12), style.TextColor(colTxt), style.Grow(1), style.MinWidth(0))
			guideLink("知道了", func() { a.acknowledgeDeviceTip(target) })
		})
	}
	if g.saveFailed && a.Nav == navDevice && !a.firstUseInterrupted() {
		a.guideSaveNotice()
	}
}

// FirstUseQualityTip draws an optional inline hint on the advanced page.
// Calling it from an immediate-mode render does not mutate durable state.
func (a *App) FirstUseQualityTip() {
	g := &a.FirstUseGuide
	if (!g.qualityTipOpen && !g.saveFailed) || a.firstUseInterrupted() {
		return
	}
	if g.qualityTipOpen {
		ui.Row().Key("advanced-hint").Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(8, 12), style.Gap(8), style.Align(style.Center), style.Background(colBluePale), style.Radius(4)).Children(func() {
			ui.Text("不确定怎么选？保留自动推荐即可。手动调整后，也能在常规设置里恢复自动。").Style(style.FontSize(12), style.TextColor(colTxt), style.Grow(1), style.MinWidth(0))
			guideLink("知道了", func() { g.qualityTipOpen = false })
		})
	}
	if g.saveFailed {
		a.guideSaveNotice()
	}
}
