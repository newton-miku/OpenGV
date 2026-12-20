package host

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// No executable, arguments, working directory, environment, log file or
// inherited handles are selected by the viewer. Only a locally approved
// interactive user session may create a console. Never run it as a service.
func consoleAvailable() bool {
	return windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find() == nil
}

type terminalConsole interface {
	io.Reader
	io.Writer
	Resize(cols, rows int) error
	Close() // must unblock concurrent Read and Write on cancellation
}

type powerShellConsole struct {
	input, output *os.File
	mu            sync.Mutex
	console       windows.Handle
	job           windows.Handle
	killOnce      sync.Once
	done          chan struct{}
	stop          func() bool
}

func openPowerShell(ctx context.Context, cols, rows int) (terminalConsole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !consoleAvailable() {
		return nil, errors.New("系统不支持伪控制台")
	}
	interactive, err := windows.CreateWellKnownSid(windows.WinInteractiveSid)
	if err != nil {
		return nil, err
	}
	if ok, err := windows.Token(0).IsMember(interactive); err != nil || !ok {
		return nil, errors.New("缺少交互式用户")
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	exe := filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe")
	home, err := windows.GetCurrentProcessToken().GetUserProfileDirectory()
	if err != nil {
		return nil, err
	}
	cwd, err := windows.UTF16PtrFromString(home)
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return nil, err
	}
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "-NoLogo", "-NoProfile"}))
	if err != nil {
		return nil, err
	}
	// Attach before ResumeThread. Even if OpenGV exits unexpectedly, all
	// programs belonging to this shell are reclaimed by the kernel.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var ready bool
	defer func() {
		if !ready {
			windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, err
	}
	inputR, inputW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer inputR.Close()
	defer func() {
		if !ready {
			inputW.Close()
		}
	}()
	outputR, outputW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer outputW.Close()
	defer func() {
		if !ready {
			outputR.Close()
		}
	}()
	var pc windows.Handle
	if err = windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, windows.Handle(inputR.Fd()), windows.Handle(outputW.Fd()), 0, &pc); err != nil {
		return nil, err
	}
	defer func() {
		if !ready {
			outputR.Close() // don't let final console output stall rollback
			windows.ClosePseudoConsole(pc)
		}
	}()
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// Unlike HANDLE_LIST, the attribute value here is the opaque HPCON
	// pointer itself, not the address of the slot containing it.
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&pc)), unsafe.Sizeof(pc)); err != nil {
		return nil, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Do not inherit the launcher's redirected pipes, even when handle
	// inheritance is disabled. ConPTY must supply all three standard handles.
	si.Flags = windows.STARTF_USESTDHANDLES
	var pi windows.ProcessInformation
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = windows.CreateProcess(path, cmd, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_SUSPENDED, nil, cwd, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(pi.Thread)
	defer func() {
		if !ready {
			windows.TerminateProcess(pi.Process, 1)
			windows.CloseHandle(pi.Process)
		}
	}()
	if err = windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if _, err = windows.ResumeThread(pi.Thread); err != nil {
		return nil, err
	}

	t := &powerShellConsole{input: inputW, output: outputR, console: pc, job: job, done: make(chan struct{})}
	ready = true
	t.stop = context.AfterFunc(ctx, t.kill)
	go func() {
		defer close(t.done)
		windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		windows.CloseHandle(pi.Process)
		t.kill()
		t.mu.Lock()
		t.console = 0
		t.mu.Unlock()
		// ClosePseudoConsole can synchronously flush output on older
		// Windows. The reader continues draining on a different goroutine.
		windows.ClosePseudoConsole(pc)
		inputW.Close()
	}()
	return t, nil
}

func (t *powerShellConsole) kill() {
	// Cancellation must not wait for a console resize or output drain.
	t.killOnce.Do(func() { windows.CloseHandle(t.job) })
}
func (t *powerShellConsole) Resize(cols, rows int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.console == 0 {
		return io.ErrClosedPipe
	}
	return windows.ResizePseudoConsole(t.console, windows.Coord{X: int16(cols), Y: int16(rows)})
}
func (t *powerShellConsole) Read(b []byte) (int, error)  { return t.output.Read(b) }
func (t *powerShellConsole) Write(b []byte) (int, error) { return t.input.Write(b) }
func (t *powerShellConsole) Close() {
	t.stop()
	t.kill()
	t.output.Close()
	t.input.Close()
	<-t.done
}
