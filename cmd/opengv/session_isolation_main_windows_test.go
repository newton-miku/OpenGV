package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"

	"opengv/internal/desktopui"
)

// Unlike the two-window test this never accepts a prebuilt client. Even with
// guest lookup off, a normal launch attaches services and listens for LAN
// discovery. --demo, on the other hand, never owns the children under test.
func TestMyGoSessionIsolationMainLoopback(t *testing.T) {
	if os.Getenv("OGV_ISOLATION_TEST_MAIN") != "1" {
		t.Skip("set OGV_ISOLATION_TEST_MAIN=1 on an idle interactive Windows desktop")
	}
	skipRunningOpenGV(t)
	exe := buildIsolationFixture(t)
	profile := filepath.Clean(t.TempDir())
	job := isolationJob(t)
	defer windows.CloseHandle(job)
	skipRunningOpenGV(t) // A client could have started during the build.

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, isolationMainRun, "-test.v")
	cmd.Dir = profile
	cmd.Env = []string{
		"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("SystemRoot"),
	}
	for _, key := range isolationProfileKeys {
		cmd.Env = append(cmd.Env, key+"="+profile)
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 2 * time.Second
	gate, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// No native loop or descendants until this exact child is in our job.
	err = withIsolationChild(cmd.Process, func(h windows.Handle) error {
		if err := windows.AssignProcessToJobObject(job, h); err != nil {
			return fmt.Errorf("isolate main process: %w", err)
		}
		_, err := fmt.Fprintln(gate, cmd.Process.Pid)
		return err
	})
	_ = gate.Close()
	waitErr := cmd.Wait()
	// A filtered-out test or an early native exit can also return zero.
	if err != nil || waitErr != nil || !strings.Contains(output.String(), fmt.Sprintf(isolationMainDone, cmd.Process.Pid)) {
		t.Fatalf("main isolation: handle=%v exit=%v\n%s", err, waitErr, output.String())
	}
	t.Log(output.String())
}

const (
	isolationMainRun  = "-test.run=^TestIsolationNativeParent$"
	isolationMainDone = "isolation verified for main PID [%d]"
)

var isolationProfileKeys = [...]string{"OGV_ISOLATION_PROFILE", "APPDATA", "LOCALAPPDATA", "USERPROFILE", "HOME", "TEMP", "TMP"}

// Windows can normalize separators and case in the working directory without
// changing the inherited environment. Check directory identity as well: a
// case-insensitive comparison alone is unsafe on case-sensitive directories.
func checkIsolationProfile() error {
	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("isolation working directory: %w", err)
	}
	cwd, err := os.Stat(".")
	if err != nil {
		return fmt.Errorf("stat isolation working directory: %w", err)
	}
	for _, key := range isolationProfileKeys {
		path := os.Getenv(key)
		if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Clean(path), filepath.Clean(dir)) {
			return fmt.Errorf("%s must name the absolute private isolation directory", key)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("stat isolation directory for %s: %w", key, err)
		}
		if !info.IsDir() || !os.SameFile(cwd, info) {
			return fmt.Errorf("%s does not refer to the private isolation directory", key)
		}
	}
	return nil
}

// Exercise the restricted file list on CI without launching any window,
// attaching services or relying on a real desktop.
func TestIsolationFixtureBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("building the private isolation executable")
	}
	buildIsolationFixture(t)
}

// MyGo requires the initial goroutine. Build a private test executable with
// its own TestMain instead of modifying the picker/proxy tests or the app.
func buildIsolationFixture(t *testing.T) string {
	t.Helper()
	goCmd := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Env = append(cmd.Environ(), "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOTOOLCHAIN=local")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go %s: %v\n%s%s", args[0], err, out, stderr.Bytes())
		}
		return out
	}
	const activeFiles = "{{range .GoFiles}}{{println .}}{{end}}" +
		"{{range .TestGoFiles}}{{println .}}{{end}}{{range .SysoFiles}}{{println .}}{{end}}"
	files := goCmd("list", "-mod=readonly", "-f", activeFiles, ".")
	exe := filepath.Join(t.TempDir(), "isolation.test.exe")
	// A named-file build omits the Windows manifest unless explicitly linked.
	link := "-static -static-libgcc -static-libstdc++"
	var sources []string
	for _, file := range strings.Fields(string(files)) {
		if strings.HasSuffix(file, ".syso") {
			link += " " + file
			continue
		}
		// Include only the loopback and its shared consent/video fixtures.
		// Do not pull in unrelated test entry points or initializers.
		if strings.HasSuffix(file, "_test.go") {
			switch file {
			case "session_isolation_windows_test.go", "session_isolation_main_windows_test.go",
				"session_live_test.go", "session_video_windows_test.go", "session_display_windows_test.go",
				"session_app_loopback_windows_test.go", "session_input_windows_test.go", "session_uhd_windows_test.go",
				"session_repair_uhd_windows_test.go", "session_uhd_gate_windows_test.go", "session_composition_windows_test.go":
			default:
				continue
			}
		}
		sources = append(sources, file)
	}
	args := []string{"test", "-c", "-mod=readonly", "-buildvcs=false", "-o", exe,
		"-ldflags", "-H windowsgui -extldflags '" + link + "'", "session_isolation_entry_windows_test.go"}
	goCmd(append(args, sources...)...)
	return exe
}

const (
	isolationClipboard      = windows.JOB_OBJECT_UILIMIT_READCLIPBOARD | windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD
	isolationUIRestrictions = isolationClipboard | windows.JOB_OBJECT_UILIMIT_HANDLES
)

func isolationJob(t *testing.T) windows.Handle {
	t.Helper()
	return isolationJobWithUI(t, isolationUIRestrictions)
}

func isolationJobWithUI(t *testing.T, restrictions uint32) windows.Handle {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = 3 // Main window and its two children.
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err == nil {
		_, err = windows.SetInformationJobObject(job, windows.JobObjectBasicUIRestrictions,
			uintptr(unsafe.Pointer(&restrictions)), uint32(unsafe.Sizeof(restrictions)))
	}
	if err != nil {
		windows.CloseHandle(job)
		t.Fatal(err)
	}
	return job
}

func isolationUIRestricted(job windows.Handle) bool {
	var flags uint32
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)), nil)
	return err == nil && flags&isolationUIRestrictions == isolationUIRestrictions
}

// Only look for a conflict. Never post to, activate or open an existing
// process. The title also catches renamed clients hidden in the tray.
func skipRunningOpenGV(t *testing.T) {
	t.Helper()
	title, _ := windows.UTF16PtrFromString("OpenGV 远程")
	if hwnd, _, _ := findWindowW.Call(0, uintptr(unsafe.Pointer(title))); hwnd != 0 {
		t.Skip("exit the running OpenGV client before testing isolation")
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Skipf("cannot rule out a running OpenGV: %v", err)
	}
	defer windows.CloseHandle(snapshot)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snapshot, &p); err == nil; err = windows.Process32Next(snapshot, &p) {
		name := strings.ToLower(windows.UTF16ToString(p.ExeFile[:]))
		if int(p.ProcessID) != os.Getpid() && (strings.HasPrefix(name, "opengv") || strings.HasPrefix(name, "ogv-client")) {
			t.Skip("another OpenGV process is running")
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		t.Skipf("cannot rule out a running OpenGV: %v", err)
	}
}

func isolationSessionArgs(args []string) bool {
	if len(args) != 3 || args[0] != "--connect-session" || args[2] != reportSessionStateFlag {
		return false
	}
	addr, err := netip.ParseAddrPort(args[1])
	return err == nil && addr.Addr() == netip.MustParseAddr("127.0.0.1") && addr.Port() != 0
}

type isolationMainView struct {
	app   desktopui.App
	drawn atomic.Value // []string, published only by the view, never by the registry worker
}

func newIsolationMainView(r *sessionRegistry) *isolationMainView {
	return &isolationMainView{app: desktopui.App{
		Nav: desktopui.NavDevices, Settings: desktopui.Settings{Quality: 1, Fps: 60},
		LANSessionWindows: r.switchableWindows, HasControlSession: r.active,
	}}
}

func (v *isolationMainView) view() {
	v.snapshot()
	v.app.View()
}

func (v *isolationMainView) snapshot() {
	// Supply only the synthetic peers to the real main sidebar; no discovery.
	var devices []desktopui.Device
	var addresses []string
	for _, w := range v.app.LANSessionWindows() {
		devices = append(devices, desktopui.Device{Name: w.Address, Addr: w.Address})
		addresses = append(addresses, w.Address)
	}
	v.app.SetDiscoveredDevices(devices)
	v.drawn.Store(addresses)
}

func (v *isolationMainView) matches(want []string) bool {
	got, ok := v.drawn.Load().([]string)
	return ok && slices.Equal(got, want)
}

func startIsolationMain(t *testing.T, r *sessionRegistry) func(...string) {
	t.Helper()
	v := newIsolationMainView(r)
	created := make(chan struct{})
	var hwnd uintptr
	var bindErr error
	mygo.App.WhenReady(func() {
		defer close(created)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: "OpenGV 远程", Width: 920, Height: 680, UseContentSize: true,
			DisableResize: true, DisableMaximize: true, DisableFullScreen: true,
			TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, TitleBarHeight: 48,
			Hidden: true, Content: ui.View(v.view),
		})
		hwnd = w.NativeHandle()
		if bindErr = installFixedMainWindow(hwnd, nil); bindErr != nil {
			return
		}
		v.app.Window = desktopui.WindowControls{Minimize: w.Minimize, Close: w.Close}
		r.changed = func() { desktopui.Update(w, v.snapshot) }
		w.ShowInactive()
	})
	select {
	case <-created:
		if bindErr != nil {
			t.Fatal(bindErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("main window was not created")
	}
	// As in TestMainStartupAndTrayRecall, require an uncloaked HWND and a
	// bounded WM_NULL response. Never re-find a replacement by its title.
	dwm := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	ping := user32wake.NewProc("SendMessageTimeoutW")
	check := func(want ...string) {
		t.Helper()
		slices.Sort(want)
		waitIsolation(t, fmt.Sprintf("responsive main window with sessions %v", want), 5*time.Second, func() bool {
			if sessionWindowPID(hwnd) != os.Getpid() {
				t.Fatal("lost the original main window")
			}
			iconic, _, _ := sessionIsIconic.Call(hwnd)
			if iconic != 0 || !v.matches(want) || !windows.IsWindowVisible(windows.HWND(hwnd)) {
				return false
			}
			var cloaked uint32
			const dwmwaCloaked = 14
			hr, _, _ := dwm.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
			if hr != 0 || cloaked != 0 || sessionWindowPID(hwnd) != os.Getpid() {
				return false
			}
			var result uintptr
			const wmNull, smtoAbortIfHung = 0, 2
			ok, _, _ := ping.Call(hwnd, wmNull, 0, 0, smtoAbortIfHung, 100, uintptr(unsafe.Pointer(&result)))
			return ok != 0
		})
		t.Logf("responsive main PID %d HWND %x, %d rendered sessions", os.Getpid(), hwnd, len(want))
	}
	check()
	return check
}

func TestIsolationProfile(t *testing.T) {
	dir, other := filepath.Clean(t.TempDir()), t.TempDir()
	t.Chdir(dir)
	// Reproduce a forward-slash TEMP path with a native suffix and a
	// differently cased drive letter, without touching the real profile.
	mixed := strings.Replace(dir, `\`, "/", 1)
	if vol := filepath.VolumeName(dir); len(vol) == 2 {
		mixed = strings.ToLower(vol) + mixed[len(vol):]
	}
	for _, key := range isolationProfileKeys {
		t.Setenv(key, mixed)
	}
	t.Setenv("TMP", dir)
	if err := checkIsolationProfile(); err != nil {
		t.Fatal(err)
	}
	for _, key := range isolationProfileKeys {
		t.Run(key, func(t *testing.T) {
			for _, invalid := range []string{"", ".", other, filepath.Join(dir, "missing")} {
				t.Setenv(key, invalid)
				if err := checkIsolationProfile(); err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("expected rejection of %s=%q, got %v", key, invalid, err)
				}
			}
		})
	}
	t.Chdir(other)
	if err := checkIsolationProfile(); err == nil {
		t.Fatal("accepted a working directory outside the private profile")
	}
}

func TestIsolationJobLimits(t *testing.T) {
	job := isolationJob(t) // Empty: no native app or process assignment here.
	defer windows.CloseHandle(job)
	if !isolationUIRestricted(job) {
		t.Fatal("isolation job permits external window handles or clipboard access")
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil); err != nil {
		t.Fatal(err)
	}
	const required = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	if l := limits.BasicLimitInformation; l.LimitFlags&required != required || l.ActiveProcessLimit != 3 {
		t.Fatal("missing process cap or cleanup on job close")
	}
}

func TestIsolationRejectsBarePID(t *testing.T) {
	// These are inert records, not OS lookups. A numeric PID alone must
	// never cause the fixture to open a process or perform an action.
	for _, p := range []*os.Process{nil, {Pid: os.Getpid()}, {Pid: 123}} {
		if err := withIsolationChild(p, func(windows.Handle) error {
			t.Fatal("accepted an unverified process")
			return nil
		}); err == nil {
			t.Fatal("no error for an unverified process")
		}
	}
}

func TestIsolationMainViewTracksChildExit(t *testing.T) {
	const first, second = "127.0.0.1:10101", "127.0.0.1:20202"
	r := newSessionRegistry()
	r.byAddr[first] = &sessionRecord{hwnd: 1}
	r.byAddr[second] = &sessionRecord{hwnd: 2}
	v := newIsolationMainView(r)
	var c *ui.Context
	w := ui.NewTester(func() { c = ui.Current(); v.view() }, 920, 680)
	defer w.Close()
	r.changed = func() { c.Post(func() { v.snapshot(); desktopui.Refresh() }) }
	w.Frame()
	if !v.matches([]string{first, second}) || !w.HasText(first) || !w.HasText(second) {
		t.Fatal("missing loopback peers in the main view")
	}
	r.finish(first, r.byAddr[first])
	if v.matches([]string{second}) {
		t.Fatal("registry removal alone counted as a new frame")
	}
	w.Frame()
	if !v.matches([]string{second}) || w.HasText(first) || !w.HasText(second) {
		t.Fatal("main view did not render only the surviving peer")
	}
	r.finish(second, r.byAddr[second])
	w.Frame()
	if !v.matches(nil) || w.HasText(second) {
		t.Fatal("main view still shows a peer after disconnect")
	}
}

func TestIsolationSessionArgs(t *testing.T) {
	const connect, local = "--connect-session", "127.0.0.1:47000"
	cmd, err := newSessionProcessCommand("unused.exe", local, isolationFixturePassword, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareReportedSessionCommand(local, cmd); err != nil || !isolationSessionArgs(cmd.Args[1:]) {
		t.Fatalf("rejected the loopback control command: %v", err)
	}
	for _, args := range [][]string{
		nil, {connect, local}, {connect, local, "--view-only"},
		{connect, "example.org:47000", reportSessionStateFlag},
		{connect, "192.0.2.1:47000", reportSessionStateFlag},
		{connect, "127.0.0.1:0", reportSessionStateFlag},
		{connect, local, reportSessionStateFlag, "--tool", "terminal"},
	} {
		if isolationSessionArgs(args) {
			t.Fatalf("unexpectedly permitted %q", args)
		}
	}
}
