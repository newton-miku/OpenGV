package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"opengv/internal/proto"
)

// Test the built production viewer against generated pixels only. UI Automation
// invokes semantic buttons of the child PID; no global mouse/keyboard events.
func TestMyGoAppWindowLoopback(t *testing.T) {
	if os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Skip("set OGV_MYGO_TEST_CLIENT to a built OpenGV.exe")
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 720, 420)), nil); err != nil {
		t.Fatal(err)
	}
	runMyGoPlayback(t, true, false, false, true, &appLoopback{jpeg: b.Bytes(), closed: make(chan struct{}), inputs: make(chan proto.AppWindowRequest, 16)})
}

type appLoopback struct {
	jpeg   []byte
	opened proto.WindowStream
	closed chan struct{}
	inputs chan proto.AppWindowRequest
}

func (a *appLoopback) respond(c net.Conn) error {
	b, err := proto.ReadBlob(c, proto.MaxAppWindowRequest)
	if err != nil {
		return err
	}
	q, err := proto.ParseAppWindowRequest(b)
	if err != nil {
		return err
	}
	if q.Op == proto.WindowList {
		list := proto.AppWindowList{Native: true, TextInput: true, Windows: []proto.AppWindow{{ID: 27, Title: "OpenGV fixture", Width: 720, Height: 420}}}
		data, _ := json.Marshal(list)
		return proto.WriteMsg(c, proto.CtrlAppWindowList, proto.Blob(data))
	}
	if q.ID != 27 || a.opened.ID != 0 && q.WindowStream != a.opened {
		return errors.New("wrong proxy identity")
	}
	switch q.Op {
	case proto.WindowPullNative:
		f := proto.AppWindowFrame{WindowStream: q.WindowStream, Status: proto.WindowIdle}
		if a.opened.ID == 0 {
			a.opened = q.WindowStream
			f.Status, f.JPEG = proto.WindowImage, a.jpeg
			f.Native = &proto.NativeWindowInfo{Width: 720, Height: 420, DPI: 144, Title: "OpenGV rendered fixture", Resizable: true}
		}
		return proto.WriteMsg(c, proto.CtrlAppWindowFrame, proto.Blob(f.Marshal()))
	case proto.WindowInput, proto.WindowText, proto.WindowBlur:
		if q.Op == proto.WindowInput && q.Event.Type == proto.InMouseAbs {
			return nil
		}
		select {
		case a.inputs <- q:
			return nil
		default:
			return errors.New("unexpected extra proxy inputs")
		}
	case proto.WindowClose:
		if a.opened.ID == 0 {
			return errors.New("closed before first pull")
		}
		select {
		case <-a.closed:
			return errors.New("duplicate close")
		default:
			close(a.closed)
		}
		return nil
	default:
		return fmt.Errorf("unexpected proxy operation %d", q.Op)
	}
}

func (a *appLoopback) probe(t *testing.T, pid int, desktop uintptr) {
	t.Helper()
	const script = `
$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
$child=[int]$env:OGV_FIXTURE_PID
$filter=[System.Windows.Automation.PropertyCondition]::new([System.Windows.Automation.AutomationElement]::ProcessIdProperty,$child)
$session=[System.Windows.Automation.AutomationElement]::FromHandle([intptr][long]$env:OGV_FIXTURE_WINDOW)
if ($session.Current.ProcessId -ne $child) {throw 'Unexpected session process'}
function Wait-ChildControl([string]$label,[string]$title='OpenGV') {
    $timer=[Diagnostics.Stopwatch]::StartNew()
    $condition=[System.Windows.Automation.PropertyCondition]::new([System.Windows.Automation.AutomationElement]::NameProperty,$label)
    while ($timer.ElapsedMilliseconds -lt 10000) {
        try {
            if ($title -eq 'OpenGV') {
                $roots=@($session)
            } else {
                $roots=[System.Windows.Automation.AutomationElement]::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children,$filter)
            }
            foreach ($root in $roots) {
                if (!$root.Current.Name.StartsWith($title)) {continue}
                $el=$root.FindFirst([System.Windows.Automation.TreeScope]::Descendants,$condition)
                if ($null -eq $el -or !$el.Current.IsEnabled) {continue}
                if ($el.Current.ProcessId -ne $child) {throw "Unexpected control process: $label"}
                return @{Control=$el;Window=$root.Current.NativeWindowHandle}
            }
        } catch [System.Windows.Automation.ElementNotAvailableException] {
            # A UI update can invalidate a read. Never replay an action.
        }
        Start-Sleep -Milliseconds 75
    }
    throw "Timed out waiting for enabled control '$label' in '$title'"
}
function Invoke-ChildControl([string]$label,[string]$title='OpenGV') {
    $el=(Wait-ChildControl $label $title).Control
    $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke()
}
(Wait-ChildControl '控制中心').Control.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern).Expand()
Invoke-ChildControl '远控选项'
$null=Wait-ChildControl '鼠标：智能  ·  输入法：远端'
Invoke-ChildControl '关闭选项'
# The same tab can still look enabled before the previous Invoke is processed.
# Require each distinct result before sending the next of exactly four requests.
Invoke-ChildControl '切换到显示屏 2'
$null=Wait-ChildControl '被控端未切换显示屏，已保留原画面'
Invoke-ChildControl '切换到显示屏 2'
$null=Wait-ChildControl '切换失败，已恢复原显示屏'
Invoke-ChildControl '切换到显示屏 2'
$null=Wait-ChildControl '单击画面进入游戏视角  ·  Shift + Esc 释放鼠标'
Invoke-ChildControl '切换到显示屏 1'
# The original resolution returns only after the replacement keyframe.
Invoke-ChildControl '连接信息'
$null=Wait-ChildControl '分辨率'
$null=Wait-ChildControl '%d × %d'
Invoke-ChildControl '连接信息'
$null=Wait-ChildControl '远程画面'
Invoke-ChildControl '独立窗口'
Invoke-ChildControl '独立打开' 'OpenGV · 独立窗口'
(Wait-ChildControl '远程画面' 'OpenGV rendered fixture').Window
`
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", fmt.Sprintf(script, fixtureWidth, fixtureHeight))
	cmd.Env = append(cmd.Environ(), "OGV_FIXTURE_PID="+strconv.Itoa(pid), "OGV_FIXTURE_WINDOW="+strconv.FormatUint(uint64(desktop), 10))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("proxy probe: %v: %s", err, out)
	}
	id, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	proxy := uintptr(id)
	if err != nil || proxy == desktop || sessionWindowPID(proxy) != pid {
		t.Fatalf("invalid proxy: %s", out)
	}
	t.Log("smart mouse default and disarmed game hint on second display observed")
	a.checkText(t, pid, proxy)
	if err := closeSessionWindow(proxy); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("closed proxy did not retire its stream")
	}
	select {
	case q := <-a.inputs:
		if q.Op != proto.WindowBlur || len(a.inputs) != 0 {
			t.Fatal("duplicate input or missing blur before close")
		}
	default:
		t.Fatal("closed an armed proxy without releasing input")
	}
	if sessionWindowPID(desktop) != pid {
		t.Fatal("closing proxy destroyed the desktop")
	}
	if err := closeSessionWindow(desktop); err != nil {
		t.Fatal(err)
	}
	t.Log("app list, native proxy first frame, updated caption, independent close and desktop teardown")
}

// Exercise the actual Windows event handler and transport, not a desktop
// input injector. Send only to this fixture's verified child control. The
// other end is a loopback recorder: it cannot type into any host application.
func fixtureSurface(t *testing.T, pid int, proxy uintptr) (func(uintptr, uintptr, uintptr), uintptr) {
	t.Helper()
	u := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("MyGoSurface")
	surface, _, _ := u.NewProc("FindWindowExW").Call(proxy, 0, uintptr(unsafe.Pointer(class)), 0)
	runtime.KeepAlive(class)
	var r windows.Rect
	if surface == 0 || sessionWindowPID(surface) != pid {
		t.Fatal("missing viewer surface")
	}
	if ok, _, _ := u.NewProc("GetClientRect").Call(surface, uintptr(unsafe.Pointer(&r))); ok == 0 || r.Right < 100 || r.Bottom < 100 {
		t.Fatal("bad surface dimensions")
	}
	send := u.NewProc("SendMessageTimeoutW")
	msg := func(code, wp, lp uintptr) {
		t.Helper()
		if sessionWindowPID(proxy) != pid || sessionWindowPID(surface) != pid {
			t.Fatal("fixture closed")
		}
		if ok, _, err := send.Call(surface, code, wp, lp, 2, 1500, 0); ok == 0 {
			t.Fatalf("surface message %x: %v", code, err)
		}
	}
	return msg, uintptr(r.Right/2) | uintptr(r.Bottom/2)<<16
}

func checkDesktopKeys(t *testing.T, pid int, desktop uintptr, events <-chan proto.InputEvent) {
	t.Helper()
	msg, center := fixtureSurface(t, pid, desktop)
	msg(0x201, 1, center)
	msg(0x202, 0, center)
	msg(0x100, 'W', 0x00110001)
	msg(0x102, 'w', 0x00110001)
	msg(0x101, 'W', 0xc0110001)
	msg(0x102, '中', 1)
	msg(0x100, 9, 0x000f0001)
	msg(0x101, 9, 0xc00f0001)
	msg(0x100, 0x1b, 0x00010001)
	msg(0x101, 0x1b, 0xc0010001)
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for _, want := range []proto.InputEvent{
		{Type: proto.InMouseBtn, P1: 1, P2: 1}, {Type: proto.InMouseBtn, P1: 1},
		{Type: proto.InKey, P1: 'W', P2: 0x11, P3: 1}, {Type: proto.InKey, P1: 'W', P2: 0x11},
		{Type: proto.InKey, P1: 9, P2: 0x0f, P3: 1}, {Type: proto.InKey, P1: 9, P2: 0x0f},
		{Type: proto.InKey, P1: 0x1b, P2: 1, P3: 1}, {Type: proto.InKey, P1: 0x1b, P2: 1},
	} {
		for {
			select {
			case got := <-events:
				if got.Type == proto.InMouseAbs {
					continue
				}
				if got != want {
					t.Fatalf("desktop: got %+v; want %+v", got, want)
				}
			case <-timer.C:
				t.Fatalf("desktop: missing %+v", want)
			}
			break
		}
	}
	t.Log("full desktop: click, physical W, Tab and Esc pairs; Latin and Chinese WM_CHAR not sent as text")
}

func (a *appLoopback) checkText(t *testing.T, pid int, proxy uintptr) {
	t.Helper()
	msg, center := fixtureSurface(t, pid, proxy)
	msg(0x102, 'x', 1) // before click: ignored
	msg(0x201, 1, center)
	msg(0x202, 0, center)
	msg(0x100, 'A', 0x001e0001)
	msg(0x102, 'a', 0x001e0001)
	msg(0x101, 'A', 0xc01e0001)
	msg(0x102, '中', 1)
	msg(0x102, 0xd83d, 1)
	msg(0x102, 0xde42, 1)
	msg(0x100, 13, 0x001c0001)
	msg(0x102, 13, 0x001c0001)
	msg(0x101, 13, 0xc01c0001)
	for i := range 7 {
		var q proto.AppWindowRequest
		select {
		case q = <-a.inputs:
		case <-time.After(3 * time.Second):
			t.Fatalf("missing input %d", i)
		}
		switch i {
		case 0, 1:
			if q.Op != proto.WindowInput || q.Event.Type != proto.InMouseBtn || q.Event.P1 != 1 || q.Event.P2 != int32(1-i) {
				t.Fatal("wrong arming sequence", i)
			}
		case 2, 3, 4:
			if q.Op != proto.WindowText || q.Text != []string{"a", "中", "🙂"}[i-2] {
				t.Fatal("missing or duplicated commit", i, q.Op)
			}
		case 5, 6:
			if q.Op != proto.WindowInput || q.Event.Type != proto.InKey || q.Event.P1 != 13 || q.Event.P3 != int32(6-i) {
				t.Fatal("wrong Enter key pair", i)
			}
		}
	}
	t.Log("proxy click, Latin key + WM_CHAR, Chinese, UTF-16 surrogate pair and physical Enter received once in order")
}
