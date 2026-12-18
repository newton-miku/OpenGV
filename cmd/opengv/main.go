package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/proto"
	"opengv/internal/wake"
)

//go:embed desktop_preview_clean.png
var desktopPreviewPNG []byte

// Set only on the separately distributed, loopback moderation preview.
var moderationPreview string

const moderationPreviewOrigin = "http://127.0.0.1:18451"

const (
	desktopProtocolFlag = "--open-url"
	desktopProtocolURI  = "opengv://open"
)

// Set by the release build only; go run, tests and development builds must not
// install a handler in the real user profile when creating a window.
var desktopProtocolRelease string

// A registered protocol command always starts with the fixed marker. Consume
// exactly one literal URI before parsing any options. Do not normalize it,
// decode it, or echo it in errors: even a rejected URL may contain secrets.
func desktopStartupArgs(args []string) ([]string, error) {
	if len(args) == 2 && args[0] == desktopProtocolFlag && args[1] == desktopProtocolURI {
		return nil, nil // identical to opening the main window, including its single-instance wake
	}
	for _, arg := range args {
		if arg == desktopProtocolFlag || strings.HasPrefix(strings.ToLower(arg), "opengv:") {
			return nil, fmt.Errorf("网页入口只允许打开 OpenGV 主窗口")
		}
	}
	return args, nil
}

// isProtocolLaunch reports whether args indicate that the process was started by
// a registered opengv:// handler. The app can use this to open the assistance
// page immediately instead of the default devices page.
func isProtocolLaunch(args []string) bool {
	return len(args) == 2 && args[0] == desktopProtocolFlag && args[1] == desktopProtocolURI
}

func shouldRegisterDesktopProtocol(args []string, release, preview bool, getenv func(string) string) bool {
	return release && !preview && len(args) == 0 && getenv("OGV_SMOKE_TRAY") == "" && getenv("OGV_MYGO_TEST_CLIENT") == ""
}

// Set by the existing CI and tag builds with -X main.version=...
var version string

func main() {
	if tag := strings.TrimPrefix(version, "v"); tag != "" {
		ident.AppVersion = tag
	}
	args, launchErr := desktopStartupArgs(os.Args[1:])
	if launchErr != nil {
		log.Fatal(launchErr)
	}
	demoConnected := flag.Bool("demo-connected", false, "以示例数据预览已连接的设备卡片")
	reportState := flag.Bool("report-session-state", false, "向父进程报告 OpenGV 会话状态")
	demo := flag.Bool("demo", false, "使用示例数据预览 OpenGV 界面")
	demoSession := flag.Bool("demo-session", false, "仅打开 OpenGV 会话界面预览")
	demoFiles := flag.Bool("demo-files", false, "仅打开 OpenGV 文件传输界面预览")
	client := flag.String("session-client", "", "显式使用指定的旧 GDI 会话客户端")
	viewOnly := flag.Bool("view-only", false, "仅观看，保持远程输入关闭")
	assistDevLoopback := flag.Bool("assist-dev-loopback", false, "将主动开启的协助接收端限制在本机回环测试")
	webInviteConfig := registerWebInviteConfig(flag.CommandLine)
	accountDevHTTP := flag.Bool("account-dev-http", false, "仅允许编译时配置的本机回环账户服务器使用 HTTP")
	lookupGuestID := registerGuestIDLookup(flag.CommandLine)
	liveAddr := flag.String("connect-session", "", "打开独立 OpenGV 会话（密码通过标准输入传入）")
	sessionTool := flag.String("tool", "", "进入会话后自动打开的工具（terminal 或 portmap）")
	accountChild := flag.Bool(desktopChildFlag, false, "内部：从父进程的私有管道打开账户会话")
	punch := flag.Bool("desktop-punch", false, "实验性音视频打洞（默认关闭，控制保留在 ICE，媒体失败时回退）")
	iceFlags := registerDesktopICEFlags(flag.CommandLine)
	if err := flag.CommandLine.Parse(args); err != nil {
		log.Fatal(err)
	}
	tool, toolErr := sessionToolName(*sessionTool)
	if toolErr != nil {
		log.Fatal(toolErr)
	}
	preview := moderationPreview == "1"
	if preview {
		profile := os.Getenv("OGV_MODERATION_PREVIEW_PROFILE")
		if accountServerURL != moderationPreviewOrigin || !filepath.IsAbs(profile) ||
			os.Getenv("APPDATA") != filepath.Join(profile, "Roaming") ||
			os.Getenv("LOCALAPPDATA") != filepath.Join(profile, "Local") {
			log.Fatal("请用随包的 Preview.ps1 启动本机预览，以隔离账户和设备数据。")
		}
		if *liveAddr != "" || *client != "" || *punch {
			log.Fatal("本机预览只使用回环账户服务，不支持手动连接参数。")
		}
		*accountDevHTTP, *assistDevLoopback = true, true
		iceFlags.value, iceFlags.passwordFile = desktopICE{LoopbackOnly: true}, ""
	}
	setDesktopPunch(*punch)
	if *accountChild {
		if *liveAddr != "" || *demo || *demoConnected || *demoSession || *demoFiles || *viewOnly || *sessionTool != "" || flag.NArg() != 0 {
			log.Fatal("独立公网会话窗口启动参数冲突")
		}
		if err := runAccountDesktopChild(os.Stdin, *accountDevHTTP, *reportState); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *liveAddr != "" {
		addr, err := normalizeSessionAddress(*liveAddr)
		if err != nil {
			log.Fatal(err)
		}
		password, err := readSessionPassword(os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		if err := runReportedSessionWindow(addr, password, *viewOnly, *reportState, tool); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *demoFiles {
		mygo.App.WhenReady(func() { openDemoFileTransferWindow() })
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *demoSession {
		preview, err := ui.DecodeBitmap(desktopPreviewPNG)
		if err != nil {
			log.Fatal(err)
		}
		mygo.App.WhenReady(func() { openDemoSession(preview, *viewOnly) })
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}

	startup := beginStartup()
	defer startup.end()
	startup.watch(12*time.Second, startupNotice)
	startup.mark("instance-lock")
	releaseMain, instanceErr := acquireMainInstance()
	if mainInstanceBusy(instanceErr) {
		startup.finish("existing-instance")
		wakeMainInstance()
		log.Print("OpenGV 主客户端已在运行，已尝试唤醒主窗口。")
		return
	}
	if instanceErr != nil {
		startup.fail("profile-lock")
		log.Fatalf("检查 OpenGV 主客户端状态：%v", instanceErr)
	}
	defer releaseMain()
	startup.mark("preferences")

	var a *desktopui.App
	var sessions *sessionRegistry
	var invalidateDemo func()
	var stopAssistance func()
	var ice desktopICE
	var iceErr error
	demoMode := *demo || *demoConnected
	if !demoMode && strings.TrimSpace(accountServerURL) != "" {
		ice, iceErr = iceFlags.read()
	}
	if demoMode {
		a = demoApp(*demoConnected, func() {
			if invalidateDemo != nil {
				invalidateDemo()
			}
		})
	} else {
		sessionClient, err := sessionClientPath(*client)
		if err != nil {
			startup.fail("executable")
			log.Fatal(err)
		}
		name, err := os.Hostname()
		if err != nil || name == "" {
			name = "本机"
		}
		sessions = newSessionRegistry()
		a = &desktopui.App{
			Self:     desktopui.Device{Name: name},
			Fs:       desktopui.Files{SelL: -1, SelR: -1, Msg: "文件传输尚未接入 OpenGV 窗口"},
			Settings: desktopui.Settings{Quality: 1, Fps: 60},
			About:    "自由、开放、低延迟的远程桌面体验",
			Version:  ident.AppVersion,
			Nav:      desktopui.NavDevices,
			OnConnect: func(addr, password string) error {
				if preview {
					return fmt.Errorf("本机预览未开启局域网远控。")
				}
				if *client != "" {
					return startLegacySessionCommand(newSessionProcessCommand(sessionClient, addr, password, true))
				}
				return withOutboundRole(func() error {
					cmd, err := newSessionProcessCommand(sessionClient, addr, password, false)
					return sessions.start(addr, cmd, err)
				})
			},
			LANSessionWindows:   sessions.switchableWindows,
			HasControlSession:   sessions.active,
			OnShowSession:       sessions.show,
			OnDisconnectSession: sessions.disconnect,
			OnWatch: func(addr, password string) error {
				if preview {
					return fmt.Errorf("本机预览未开启局域网观看。")
				}
				self, err := sessionClientPath("")
				if err != nil {
					return err
				}
				return withOutboundRole(func() error {
					return startSessionCommand(newWatchCommand(self, addr, password))
				})
			},
			OnFilesWithPassword: func(addr, password string) {
				if preview {
					a.ConnectStatus = "本机预览未开启局域网文件传输。"
					return
				}
				if err := withOutboundRole(func() error { openFileTransferWindow(addr, password); return nil }); err != nil {
					a.ConnectStatus = err.Error()
				}
			},
			// A tool click starts the same control child as 连接 and asks it to
			// open one tool window; an open session is only brought forward.
			OnTool: func(addr, tool string) error {
				if preview {
					return fmt.Errorf("本机预览未开启局域网远控。")
				}
				if sessions.active(addr) {
					// The UI already reuses open sessions; this catches the race
					// between the check and a session that just became active.
					return desktopui.ErrSessionActive
				}
				if *client != "" {
					return fmt.Errorf("旧版会话客户端不支持直接打开工具，请进入桌面后从控制中心打开")
				}
				return withOutboundRole(func() error {
					cmd, err := newSessionProcessCommand(sessionClient, addr, a.AccessPassword, false)
					if err == nil {
						err = withSessionTool(cmd, tool)
					}
					return sessions.start(addr, cmd, err)
				})
			},
		}
		if isProtocolLaunch(os.Args[1:]) {
			a.Nav = desktopui.NavAssistance
		}
		if !preview {
			a.OnWakeDevice = func(ip, mac string) error {
				return withOutboundRole(func() error { return wake.Send(ip, mac) })
			}
			startup.mark("first-use")
			attachFirstUse(a) // before this launch can create account/inbox state
		}
	}
	const mainWidth, mainHeight = 920, 680
	var tray *residentTray
	var updates *updateController
	var mainWindowErr error
	startup.mark("ui-init")
	mygo.App.WhenReady(func() {
		startup.mark("create-window")
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: "OpenGV 远程", Width: mainWidth, Height: mainHeight, UseContentSize: true,
			MinWidth: mainWidth, MaxWidth: mainWidth, MinHeight: mainHeight, MaxHeight: mainHeight,
			DisableResize: true, DisableMaximize: true, DisableFullScreen: true,
			TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, TitleBarHeight: 48,
			// NativeHandle otherwise implicitly shows and renders before the
			// subclass, window callbacks and tray have been installed.
			Hidden:  true,
			Content: ui.View(a.View),
		})
		startup.mark("bind-window")
		w.OnReadyToShow(func() { startup.mark("first-frame") })
		w.OnShow(func() {
			startup.mark("shown")
			notifyUpdateStarted()
		})
		// A user may intentionally minimize to tray before the first paint.
		w.OnHide(func() { startup.finish("hidden") })
		bindMainWindowPrivacy(w, a)
		if mainWindowErr = installFixedMainWindow(w.NativeHandle(), func() {
			// Queue outside the subclass callback, just like other UI updates.
			desktopui.Update(w, func() {
				if !w.IsDestroyed() {
					revealMainWindow(w)
				}
			})
		}); mainWindowErr != nil {
			w.Close()
			mygo.App.Quit()
			return
		}
		a.Window = desktopui.WindowControls{Minimize: w.Minimize, Close: w.Close}

		if demoMode {
			invalidateDemo = func() { desktopui.Invalidate(w) }
		}
		if !demoMode {
			startup.mark("tray")
			tray = newResidentTray(w, a)
			a.OnQuit = tray.quit
			if out := os.Getenv("OGV_SMOKE_TRAY"); out != "" {
				go smokeResidentTray(w, tray, out)
			}
			ctx, cancel := context.WithCancel(context.Background())
			sessions.changed = func() {
				if ctx.Err() == nil {
					desktopui.Invalidate(w)
				}
			}
			w.OnClosed(cancel)
			startup.mark("media-settings")
			attachLocalMedia(ctx, w, a)
			// Publish only the current broker label to the LAN worker, never
			// UI state, credentials, or the old locally generated number.
			var label atomic.Value
			label.Store("")
			finished := attachAssistance(ctx, w, a, *assistDevLoopback, func() string { return label.Load().(string) })
			startup.mark("account")
			accountDone := attachAccount(ctx, w, a, *accountDevHTTP, *lookupGuestID, ice, iceErr, func() { label.Store(a.CurrentDeviceID()) })
			startup.mark("inbox")
			announcementsDone := attachAnnouncements(ctx, w, &a.Inbox, *accountDevHTTP)
			joinInvite := func() {}
			if !preview {
				joinInvite = attachWebInvite(ctx, w, a, *webInviteConfig)
				if !*accountDevHTTP && !*assistDevLoopback {
					updates = attachUpdates(ctx, desktopui.Updater(w), a, sessions, tray.quit)
				}
			}
			stopAssistance = func() { cancel(); joinInvite(); <-finished; accountDone(); announcementsDone() }
			if !preview {
				go discoverDevices(ctx, w, a)
			}
		}
		startup.mark("show-window")
		w.Show()
		if !demoMode && shouldRegisterDesktopProtocol(os.Args[1:], desktopProtocolRelease == "1", preview, os.Getenv) {
			go func() {
				if err := registerDesktopProtocol(); err != nil {
					log.Print("未能注册网页打开 OpenGV 的入口。仍可手动打开主窗口。")
				}
			}()
		}
	})
	err := mygo.App.Run()
	if mainWindowErr != nil {
		startup.fail("window-controls")
		log.Fatal(mainWindowErr)
	}
	if err != nil {
		startup.fail("ui-backend")
	}
	tray.destroy()
	if stopAssistance != nil {
		stopAssistance()
	}
	updates.finish(err == nil, releaseMain)
	if err != nil {
		log.Fatal(err)
	}
}

// LAN announcements describe endpoints, not screen contents. Only explicitly
// launched demo windows use the bundled sample desktop.
func discoveredRow(d lanDevice) desktopui.Device {
	return desktopui.Device{Addr: d.addr.String(), Name: d.name, Res: d.res}
}

func discoverDevices(ctx context.Context, w *mygo.Window, app *desktopui.App) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: proto.PortDisc})
	if err == nil {
		err = watchLAN(ctx, conn, localAddrSet(), func(found []lanDevice) {
			rows := make([]desktopui.Device, 0, len(found))
			for _, d := range found {
				rows = append(rows, discoveredRow(d))
			}
			desktopui.Update(w, func() {
				if ctx.Err() == nil {
					app.SetDiscoveredDevices(rows)
				}
			})
		})
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("LAN discovery on UDP %d: %v", proto.PortDisc, err)
		desktopui.Update(w, func() {
			if ctx.Err() == nil {
				app.SetDiscoveredDevices(nil)
				app.DiscoveryStatus = fmt.Sprintf("局域网发现不可用（UDP %d），仍可手动连接", proto.PortDisc)
			}
		})
	}
}

func demoApp(connected bool, invalidate func()) *desktopui.App {
	preview, err := ui.DecodeBitmap(desktopPreviewPNG)
	if err != nil {
		log.Fatal(err)
	}
	a := &desktopui.App{
		DiscoveryStatus: "演示设备 · 未监听局域网广播",
		AssistDemo:      true, RemoteAssistEnabled: true, RemoteAssistCode: "48271536", AssistRecent: []string{"946981916"},
		Self: desktopui.Device{ID: "296942792", Name: "9950Station", Addr: "192.168.66.21:47000", Res: "3840x2160"},
		Devs: []desktopui.Device{
			{Name: "9950Station", Addr: "192.168.66.21:47000", Res: "3840x2160", Preview: preview},
			{Name: "Workstation", Addr: "192.168.66.35:47000", Res: "2560x1440", Preview: preview},
		},
		Fs: desktopui.Files{
			LocalDir: "C:/Users/YG/Desktop", RemoteDir: "C:/Users/Remote/Documents",
			SelL: 0, SelR: 0,
			Local: []desktopui.FileRow{
				{Name: "项目资料", Dir: true}, {Name: "截图", Dir: true},
				{Name: "OpenGV 使用说明.pdf", Size: "2.4 MB"}, {Name: "build.log", Size: "18 KB"},
				{Name: "demo.mp4", Size: "128 MB"},
			},
			Remote: []desktopui.FileRow{
				{Name: "工作文档", Dir: true}, {Name: "下载", Dir: true},
				{Name: "report.docx", Size: "680 KB"}, {Name: "notes.txt", Size: "4 KB"},
			},
			Msg: "已连接 127.0.0.1:47000，可开始传输",
		},
		Settings:            desktopui.Settings{Quality: 1, Fps: 60, Privacy: true, Auto: false, Password: "••••••••"},
		About:               "自由、开放、低延迟的远程桌面体验",
		Version:             ident.AppVersion,
		OnWatch:             func(_, _ string) error { openDemoSession(preview, true); return nil },
		OnFiles:             func(addr string) { fmt.Println("files:", addr) },
		OnFilesWithPassword: func(addr, password string) { openDemoFileTransferWindow() },
		OnTool:              func(addr, tool string) error { fmt.Println("tool:", tool, addr); return nil },
		OnNav:               func(n int) { fmt.Println("nav:", n) },
		OnFilesUpLocal:      func() { fmt.Println("files up local") },
		OnFilesUpRemote:     func() { fmt.Println("files up remote") },
		OnFilesUpload:       func() { fmt.Println("files upload") },
		OnFilesDownload:     func() { fmt.Println("files download") },
		OnFilesSelLocal:     func(i int) { fmt.Println("select local:", i) },
		OnFilesSelRemote:    func(i int) { fmt.Println("select remote:", i) },
		OnSettingsChange:    func() { fmt.Println("settings changed") },
	}
	// Demo windows and their artificial state are kept entirely on the UI thread.
	windows := make(map[string]*mygo.Window)
	seed := ""
	if connected {
		seed = a.Devs[0].Addr
	}
	a.HasControlSession = func(addr string) bool { return addr == seed || windows[addr] != nil }
	a.OnConnect = func(addr, _ string) error {
		w := openDemoSession(preview, false)
		windows[addr] = w
		w.OnClosed(func() {
			if windows[addr] == w {
				delete(windows, addr)
				if seed == addr {
					seed = ""
				}
				invalidate()
			}
		})
		return nil
	}
	a.OnShowSession = func(addr string) error {
		if w := windows[addr]; w != nil {
			if w.IsMinimized() {
				w.Restore()
			}
			w.Focus()
			return nil
		}
		return a.OnConnect(addr, "")
	}
	a.OnDisconnectSession = func(addr string) error {
		if seed == addr {
			seed = ""
		}
		if w := windows[addr]; w != nil {
			w.Close()
		}
		return nil
	}
	a.SelectDevice(a.Devs[0].Addr)
	return a
}
