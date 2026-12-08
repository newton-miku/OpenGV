// Package power performs restart and shutdown requests on this machine for an
// authenticated remote controller. The action set is closed and every OS
// argument is fixed here, so a controller can never inject a command.
package power

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Action is a power request a controller may ask for.
type Action uint32

const (
	Restart  Action = 1
	Shutdown Action = 2
)

// Delay is how long the local OS waits before acting. It gives this process
// time to send the result back and gives the local user a window to abort with
// shutdown /a.
var Delay = 5 * time.Second

// AbortHint tells the local user how to cancel a pending request.
const AbortHint = "如需取消，请在倒计时结束前运行：shutdown /a"

// Parse accepts only the actions a session may request.
func Parse(v uint32) (Action, bool) {
	a := Action(v)
	switch a {
	case Restart, Shutdown:
		return a, true
	}
	return 0, false
}

// Label names the action for logs and for the controller status line.
func (a Action) Label() string {
	switch a {
	case Restart:
		return "重启"
	case Shutdown:
		return "关机"
	}
	return "电源"
}

// DelayText renders Delay for user-facing status text.
func DelayText() string {
	secs := int(Delay / time.Second)
	if secs <= 0 {
		return "即将"
	}
	return strconv.Itoa(secs) + " 秒"
}

// Request asks the local OS to restart or shut down. It returns nil once the OS
// accepted the command; it never waits for the machine to go down, so the
// caller can only report acceptance and never a completed power state.
func Request(a Action) error {
	if _, ok := Parse(uint32(a)); !ok {
		return fmt.Errorf("不支持的电源动作：%d", uint32(a))
	}
	return runShutdown(ShutdownArgs(a, Delay)...)
}

// ShutdownArgs builds the fixed command line. No controller-supplied text ever
// reaches it: only the action and this package’s own delay.
func ShutdownArgs(a Action, delay time.Duration) []string {
	flag := "/s"
	note := "shutdown requested"
	if a == Restart {
		flag, note = "/r", "restart requested"
	}
	return []string{flag, "/t", strconv.Itoa(int(delay / time.Second)), "/d", "p:0:0", "/c", "OpenGV remote " + note}
}

// runShutdown is the single seam for tests; production always runs shutdown.exe.
var runShutdown = func(args ...string) error {
	out, err := exec.Command("shutdown.exe", args...).CombinedOutput()
	if err != nil {
		if detail := strings.TrimSpace(string(out)); detail != "" {
			return fmt.Errorf("%w（%s）", err, detail)
		}
		return err
	}
	return nil
}
