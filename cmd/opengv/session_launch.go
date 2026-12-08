package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

const maxSessionPassword = 63

func sessionClientPath(override string) (string, error) {
	if override != "" {
		return filepath.Abs(override)
	}
	return os.Executable()
}

func normalizeSessionAddress(raw string) (string, error) {
	host := strings.TrimSpace(raw)
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, "/\\?#@") || strings.IndexFunc(host, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return "", fmt.Errorf("请输入主机名、IP 地址，或地址:端口")
	}
	port := strconv.Itoa(proto.PortCtrl)
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || strings.ContainsAny(host, "[]") {
		return "", fmt.Errorf("连接地址缺少有效的主机名或 IP")
	}
	if strings.Contains(host, ":") {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() {
			return "", fmt.Errorf("IPv6 地址带端口时请使用 [地址]:端口")
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", fmt.Errorf("端口应在 1–65535 之间")
	}
	return net.JoinHostPort(host, strconv.FormatUint(n, 10)), nil
}

func newSessionCommand(clientPath, rawAddr, password string) (*exec.Cmd, error) {
	return newSessionProcessCommand(clientPath, rawAddr, password, true)
}

func newSessionProcessCommand(clientPath, rawAddr, password string, legacy bool) (*exec.Cmd, error) {
	addr, err := normalizeSessionAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	if len(password) > maxSessionPassword {
		return nil, fmt.Errorf("访问密码最多 %d 字节", maxSessionPassword)
	}
	args := []string{"--connect-session", addr}
	if legacy {
		args = []string{"--host", addr, "--password-stdin"}
	}
	cmd := exec.Command(clientPath, args...)
	cmd.Dir = filepath.Dir(clientPath)
	cmd.Stdin = &sessionPasswordInput{remaining: password}
	return cmd, nil
}

const reportSessionStateFlag = "--report-session-state"

// sessionToolFlag asks a fresh control child to open one tool window as soon as
// its control channel is ready.
const sessionToolFlag = "--tool"

// sessionToolName validates a --tool value. Empty means "no tool".
func sessionToolName(raw string) (string, error) {
	tool := strings.TrimSpace(raw)
	if tool == "" {
		return "", nil
	}
	if !desktopui.ValidDeviceTool(tool) {
		return "", fmt.Errorf("未知的会话工具：%s", raw)
	}
	return tool, nil
}

// withSessionTool attaches tool to a control session command.
func withSessionTool(cmd *exec.Cmd, tool string) error {
	if cmd == nil {
		return fmt.Errorf("会话命令无效")
	}
	if !desktopui.ValidDeviceTool(tool) {
		return fmt.Errorf("未知的会话工具：%s", tool)
	}
	cmd.Args = append(cmd.Args, sessionToolFlag, tool)
	return nil
}

// prepareReportedSessionCommand keeps the registry on the normal OpenGV control
// path. Neither a legacy client nor a view-only child uses the status stream.
func prepareReportedSessionCommand(endpoint string, cmd *exec.Cmd) error {
	if cmd == nil || len(cmd.Args) < 3 || cmd.Args[1] != "--connect-session" {
		return fmt.Errorf("会话状态跟踪仅用于 OpenGV 控制模式")
	}
	childEndpoint, err := sessionEndpointKey(cmd.Args[2])
	if err != nil || childEndpoint != endpoint {
		return fmt.Errorf("会话命令的设备地址不匹配")
	}
	if err := checkControlOnlyArgs(cmd.Args[3:]); err != nil {
		return err
	}
	cmd.Args = append(cmd.Args, reportSessionStateFlag)
	return nil
}

// checkControlOnlyArgs accepts only the control child's own extra flags. A
// watching (--view-only) or legacy (--host) child keeps its own lifecycle.
func checkControlOnlyArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		if args[i] != sessionToolFlag {
			return fmt.Errorf("会话状态跟踪仅用于 OpenGV 控制模式")
		}
		if i+1 >= len(args) || !desktopui.ValidDeviceTool(args[i+1]) {
			return fmt.Errorf("会话工具参数无效")
		}
		i++
	}
	return nil
}

func newWatchCommand(clientPath, rawAddr, password string) (*exec.Cmd, error) {
	cmd, err := newSessionProcessCommand(clientPath, rawAddr, password, false)
	if err != nil {
		return nil, err
	}
	cmd.Args = append(cmd.Args, "--view-only")
	return cmd, nil
}

// The exec I/O goroutine is its sole reader. Drop the password reference
// after writing it rather than retaining it in exec.Cmd until the child exits.
type sessionPasswordInput struct{ remaining string }

func (r *sessionPasswordInput) Read(p []byte) (int, error) {
	n := copy(p, r.remaining)
	if n == len(r.remaining) {
		r.remaining = ""
		return n, io.EOF
	}
	r.remaining = r.remaining[n:]
	return n, nil
}

func readSessionPassword(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxSessionPassword+1))
	if err != nil {
		return "", fmt.Errorf("读取会话密码：%w", err)
	}
	if len(b) > maxSessionPassword {
		return "", fmt.Errorf("访问密码最多 %d 字节", maxSessionPassword)
	}
	return string(b), nil
}

func launchSession(clientPath, addr, password string) error {
	return startSessionCommand(newSessionCommand(clientPath, addr, password))
}

func startSessionCommand(cmd *exec.Cmd, err error) error {
	if err != nil {
		return err
	}
	return startSessionProcess(cmd, nil)
}

// A legacy client started here doesn't know about the role lease. Its OpenGV
// parent holds the lease until that particular child exits.
func startLegacySessionCommand(cmd *exec.Cmd, err error) error {
	if err != nil {
		return err
	}
	release, err := acquireSessionRole(false)
	if err != nil {
		return err
	}
	return startSessionProcess(cmd, release)
}

func startSessionProcess(cmd *exec.Cmd, release func()) error {
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		if release != nil {
			release()
		}
		return fmt.Errorf("打开会话客户端 %s：%w", filepath.Base(cmd.Path), err)
	}
	go func() {
		err := cmd.Wait()
		if release != nil {
			release()
		}
		if err != nil {
			log.Printf("会话进程退出：%v", err)
		}
	}()
	return nil
}
