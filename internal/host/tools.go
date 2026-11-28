package host

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"opengv/internal/proto"
)

const (
	// toolChunk bounds one terminal or forwarded byte range in a control
	// message; the desktop channel refuses anything larger.
	toolChunk      = 8 << 10
	toolInputLimit = 4 << 10
	toolDialWait   = 6 * time.Second
)

// termSession owns one shell started for a controller's terminal window.
type termSession struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	done chan struct{}
	once sync.Once
}

// portSession is one forwarded TCP connection keyed by the controller channel.
type portSession struct {
	conn net.Conn
}

// toolControl dispatches the terminal and port-map messages shared by the LAN
// and public desktop transports. The caller passes the message body without any
// transport framing. handled reports whether typ belongs to the tool channel.
func (s *session) toolControl(typ uint32, body []byte) (handled bool, err error) {
	switch typ {
	case proto.CtrlTerminalOpen:
		if len(body) != 8 {
			return true, errors.New("终端请求长度无效")
		}
		return true, s.openTerminal()
	case proto.CtrlTerminalInput:
		if len(body) < 1 || len(body) > toolInputLimit {
			return true, errors.New("终端输入长度无效")
		}
		return true, s.terminalInput(body)
	case proto.CtrlTerminalResize:
		if len(body) != 8 {
			return true, errors.New("终端尺寸消息无效")
		}
		// cmd.exe has no pty: the console keeps its own geometry. The request is
		// accepted so a resizing controller does not tear the session down.
		return true, nil
	case proto.CtrlTerminalClose:
		if len(body) != 0 {
			return true, errors.New("终端关闭消息无效")
		}
		s.closeTerminal()
		return true, nil
	case proto.CtrlPortMapOpen:
		if len(body) < 7 || len(body) > 4+256 {
			return true, errors.New("端口映射请求长度无效")
		}
		ch := binary.LittleEndian.Uint32(body)
		return true, s.openPortMap(ch, string(body[4:]))
	case proto.CtrlPortMapData:
		if len(body) < 5 {
			return true, errors.New("端口映射数据长度无效")
		}
		ch := binary.LittleEndian.Uint32(body)
		return true, s.writePortMap(ch, body[4:])
	case proto.CtrlPortMapClose:
		if len(body) != 8 {
			return true, errors.New("端口映射关闭消息无效")
		}
		s.closePortMap(binary.LittleEndian.Uint32(body))
		return true, nil
	}
	return false, nil
}

func (s *session) openTerminal() error {
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	if s.term != nil {
		return errors.New("终端已打开")
	}
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outR, outW := io.Pipe()
	cmd.Stdout, cmd.Stderr = outW, outW
	if err := cmd.Start(); err != nil {
		_ = outW.Close()
		_ = outR.Close()
		return err
	}
	t := &termSession{cmd: cmd, in: in, done: make(chan struct{})}
	s.term = t
	go s.pumpTerminal(t, outR)
	go func() {
		_ = cmd.Wait()
		_ = outW.Close()
		_ = outR.Close()
		s.terminalExited(t)
	}()
	log.Printf("Terminal opened")
	return nil
}

// pumpTerminal ships shell output as it arrives; a failed write means the
// controller is gone, so the shell is torn down instead of buffering forever.
func (s *session) pumpTerminal(t *termSession, out io.Reader) {
	buf := make([]byte, toolChunk)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			if sendErr := s.send(proto.CtrlTerminalData, proto.Blob(buf[:n])); sendErr != nil {
				s.closeTerminalIf(t)
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *session) terminalInput(b []byte) error {
	s.toolMu.Lock()
	t := s.term
	s.toolMu.Unlock()
	if t == nil {
		return errors.New("终端未打开")
	}
	if _, err := t.in.Write(b); err != nil {
		s.closeTerminalIf(t)
		return nil // the shell already exited; CtrlTerminalClose follows
	}
	return nil
}

// terminalExited reports the shell's end exactly once and clears the slot so a
// new terminal can be opened on the same session.
func (s *session) terminalExited(t *termSession) {
	t.once.Do(func() {
		close(t.done)
		s.toolMu.Lock()
		if s.term == t {
			s.term = nil
		}
		s.toolMu.Unlock()
		_ = t.in.Close()
		_ = s.send(proto.CtrlTerminalClose, proto.Blob(nil))
		log.Printf("Terminal closed")
	})
}

func (s *session) closeTerminalIf(t *termSession) {
	s.toolMu.Lock()
	if s.term == t {
		s.term = nil
	}
	s.toolMu.Unlock()
	t.once.Do(func() {
		close(t.done)
		if t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		_ = t.in.Close()
	})
}

// closeTerminal ends the shell without telling the controller; used when the
// controller asked to close or the whole session is going away.
func (s *session) closeTerminal() {
	s.toolMu.Lock()
	t := s.term
	s.term = nil
	s.toolMu.Unlock()
	if t == nil {
		return
	}
	t.once.Do(func() {
		close(t.done)
		if t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		_ = t.in.Close()
	})
}

func (s *session) openPortMap(ch uint32, target string) error {
	if ch == 0 {
		return errors.New("端口映射通道号无效")
	}
	conn, err := net.DialTimeout("tcp", target, toolDialWait)
	if err != nil {
		log.Printf("Port map %d -> %s failed: %v", ch, target, err)
		// A refused target is a normal answer, not a session error: the
		// controller keeps the session and shows the failure.
		return s.send(proto.CtrlPortMapResult, proto.Blob(portMapStatus(ch, 0)))
	}
	s.toolMu.Lock()
	if s.ports == nil {
		s.ports = make(map[uint32]*portSession)
	}
	if _, exists := s.ports[ch]; exists {
		s.toolMu.Unlock()
		_ = conn.Close()
		return errors.New("端口映射通道重复")
	}
	s.ports[ch] = &portSession{conn: conn}
	s.toolMu.Unlock()
	log.Printf("Port map %d -> %s connected", ch, target)
	if err := s.send(proto.CtrlPortMapResult, proto.Blob(portMapStatus(ch, 1))); err != nil {
		s.closePortMap(ch)
		return err
	}
	go s.pumpPortMap(ch, conn)
	return nil
}

func (s *session) pumpPortMap(ch uint32, conn net.Conn) {
	buf := make([]byte, toolChunk)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			body := make([]byte, 4+n)
			binary.LittleEndian.PutUint32(body, ch)
			copy(body[4:], buf[:n])
			if sendErr := s.send(proto.CtrlPortMapData, proto.Blob(body)); sendErr != nil {
				s.closePortMap(ch)
				return
			}
		}
		if err != nil {
			s.closePortMap(ch)
			_ = s.send(proto.CtrlPortMapClose, proto.Blob(portMapStatus(ch, 0)))
			return
		}
	}
}

func (s *session) writePortMap(ch uint32, data []byte) error {
	s.toolMu.Lock()
	p := s.ports[ch]
	s.toolMu.Unlock()
	if p == nil {
		return errors.New("端口映射通道不存在")
	}
	if _, err := p.conn.Write(data); err != nil {
		s.closePortMap(ch)
	}
	return nil
}

func (s *session) closePortMap(ch uint32) {
	s.toolMu.Lock()
	p := s.ports[ch]
	delete(s.ports, ch)
	s.toolMu.Unlock()
	if p != nil {
		_ = p.conn.Close()
	}
}

// closeTools releases every tool worker when the session ends.
func (s *session) closeTools() {
	s.closeTerminal()
	s.toolMu.Lock()
	ports := make([]*portSession, 0, len(s.ports))
	for ch, p := range s.ports {
		ports = append(ports, p)
		delete(s.ports, ch)
	}
	s.toolMu.Unlock()
	for _, p := range ports {
		_ = p.conn.Close()
	}
}

func portMapStatus(ch, status uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b, ch)
	binary.LittleEndian.PutUint32(b[4:], status)
	return b
}
