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
	"strconv"
	"strings"
	"testing"
	"time"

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
	runMyGoPlayback(t, true, false, false, true, &appLoopback{jpeg: b.Bytes(), closed: make(chan struct{})})
}

type appLoopback struct {
	jpeg   []byte
	opened proto.WindowStream
	closed chan struct{}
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
		list := proto.AppWindowList{Native: true, Windows: []proto.AppWindow{{ID: 27, Title: "OpenGV fixture", Width: 720, Height: 420}}}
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
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
$child=[int]$env:OGV_FIXTURE_PID
$filter=[System.Windows.Automation.PropertyCondition]::new([System.Windows.Automation.AutomationElement]::ProcessIdProperty,$child)
$session=[System.Windows.Automation.AutomationElement]::FromHandle([intptr][long]$env:OGV_FIXTURE_WINDOW)
if ($session.Current.ProcessId -ne $child) {throw 'Unexpected session process'}
function Find-ChildControl([string]$label,[string]$title) {
    $deadline=[datetime]::UtcNow.AddSeconds(10)
    $condition=[System.Windows.Automation.PropertyCondition]::new([System.Windows.Automation.AutomationElement]::NameProperty,$label)
    while ([datetime]::UtcNow -lt $deadline) {
        if ($title -eq 'OpenGV') {
            $roots=@($session)
        } else {
            $roots=[System.Windows.Automation.AutomationElement]::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children,$filter)
        }
        foreach ($root in $roots) {
            if (!$root.Current.Name.StartsWith($title)) {continue}
            $el=$root.FindFirst([System.Windows.Automation.TreeScope]::Descendants,$condition)
            if ($null -eq $el -or !$el.Current.IsEnabled) {continue}
            if ($label -eq '远程画面') {return $root.Current.NativeWindowHandle}
            $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke()
            return
        }
        Start-Sleep -Milliseconds 75
    }
    throw "Child control not found: $label"
}
# Reuse the display fixture: rejection, restoration, new pixels ahead of
# the switch reply, and a switch back requiring a fresh keyframe.
foreach ($index in @(2,2,2,1)) {
    Find-ChildControl "切换到显示屏 $index" 'OpenGV'
    Start-Sleep -Milliseconds 400
}
Find-ChildControl '独立窗口' 'OpenGV'
Find-ChildControl '独立打开' 'OpenGV · 独立窗口'
Find-ChildControl '远程画面' 'OpenGV rendered fixture'
`
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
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
	if err := closeSessionWindow(proxy); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("closed proxy did not retire its stream")
	}
	if sessionWindowPID(desktop) != pid {
		t.Fatal("closing proxy destroyed the desktop")
	}
	if err := closeSessionWindow(desktop); err != nil {
		t.Fatal(err)
	}
	t.Log("app list, native proxy first frame, updated caption, independent close and desktop teardown")
}
