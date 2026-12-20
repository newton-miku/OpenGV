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
	"opengv/internal/svc"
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
	if typ == proto.CtrlTerminalMux {
		msg, err := proto.ParseTerminalPacket(body, true)
		if err != nil {
			return true, err
		}
		return true, s.dispatchTerminal(msg)
	}
	if s.desktop != nil && typ >= proto.CtrlTerminalOpen && typ <= proto.CtrlTerminalClose {
		return true, s.legacyDesktopTerminal(typ, body)
	}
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
	case proto.CtrlSvcData:
		if len(body) == 0 || len(body) > toolChunk {
			return true, errors.New("文件传输分片长度无效")
		}
		return true, s.writeSvcData(body)
	}
	return false, nil
}

func (s *session) openTerminal() error {
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	if s.toolsClosed || s.term != nil {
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
	s.toolMu.Lock()
	s.toolsClosed = true
	mux := s.mux
	s.toolMu.Unlock()
	if mux != nil {
		mux.stop()
	}
	s.closeTerminal()
	s.closeSvcBridge()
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

// svcBridge 把服务通道（文件传输）寄宿在已认证的控制通道上：控制器发来的
// CtrlSvcData 分片先入队，再由专用 goroutine 按序写进管道；svc.Server 从管道读
// 请求，应答由适配器写回控制通道。
//
// 入队而不是直接写管道：控制通道的读循环一旦阻塞在管道上，一个大目录响应就能
// 让键鼠和剪贴板一起停摆。队列满时宁可让这次传输失败，也不拖住会话。
type svcBridge struct {
	pr   *io.PipeReader
	pw   *io.PipeWriter
	conn *svcBridgeConn

	frames   chan []byte
	done     chan struct{}
	finished chan struct{}

	mu     sync.Mutex
	queued int
	closed bool
	once   sync.Once
	wg     sync.WaitGroup
}

const (
	// svcBridgeQueueFrames / svcBridgeQueueBytes 给文件传输分片队列封顶。
	svcBridgeQueueFrames = 64
	svcBridgeQueueBytes  = 512 << 10
)

var (
	// errSvcClosed 说明文件传输通道已随会话结束关闭。
	errSvcClosed = errors.New("文件传输通道已关闭")
	// errSvcQueueFull 说明文件传输分片积压超限，该通道已被丢弃。
	errSvcQueueFull = errors.New("文件传输积压超限")
)

func (b *svcBridge) close() {
	b.once.Do(func() {
		b.mu.Lock()
		b.closed = true
		b.mu.Unlock()
		close(b.done)
		_ = b.pw.CloseWithError(errSvcClosed)
		_ = b.pr.CloseWithError(errSvcClosed)
	})
}

func (b *svcBridge) rollback(n int) {
	b.mu.Lock()
	b.queued -= n
	b.mu.Unlock()
}

// push 把一帧分片放进队列，永不阻塞：队列满或通道已关都立即返回错误。
func (b *svcBridge) push(f []byte) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errSvcClosed
	}
	if b.queued+len(f) > svcBridgeQueueBytes {
		b.mu.Unlock()
		return errSvcQueueFull
	}
	b.queued += len(f)
	b.mu.Unlock()
	// 调用方的缓冲区在返回后会被复用，入队必须留副本。
	cp := make([]byte, len(f))
	copy(cp, f)
	select {
	case b.frames <- cp:
		return nil
	case <-b.done:
		b.rollback(len(f))
		return errSvcClosed
	default:
		b.rollback(len(f))
		return errSvcQueueFull
	}
}

// pump 按序把队列里的分片写进管道；写失败说明服务端已退出，直接收摊。
func (b *svcBridge) pump() {
	for {
		select {
		case <-b.done:
			return
		case f := <-b.frames:
			if _, err := b.pw.Write(f); err != nil {
				b.close()
				return
			}
			b.rollback(len(f))
		}
	}
}

// writeSvcData 把一帧文件传输分片入队；首次调用时惰性建立通道。
func (s *session) writeSvcData(b []byte) error {
	s.toolMu.Lock()
	if s.toolsClosed {
		s.toolMu.Unlock()
		return errSvcClosed
	}
	bridge := s.svc
	if bridge == nil {
		bridge = s.openSvcBridgeLocked()
	}
	s.toolMu.Unlock()
	if err := bridge.push(b); err != nil {
		// 队列溢出或通道已关闭：丢弃这次文件传输，桌面会话照常继续。
		s.toolMu.Lock()
		if s.svc == bridge {
			s.svc = nil
		}
		s.toolMu.Unlock()
		bridge.close()
		log.Printf("文件传输通道已丢弃：%v", err)
		return err
	}
	return nil
}

// openSvcBridgeLocked 建立惰性通道；调用方需持有 toolMu。
func (s *session) openSvcBridgeLocked() *svcBridge {
	pr, pw := io.Pipe()
	b := &svcBridge{
		pr:       pr,
		pw:       pw,
		conn:     &svcBridgeConn{s: s, r: pr},
		frames:   make(chan []byte, svcBridgeQueueFrames),
		done:     make(chan struct{}),
		finished: make(chan struct{}),
	}
	s.svc = b
	var allow func() bool
	if s.h != nil {
		allow = s.h.auxiliaryAllowed
	}
	// Trusted：控制通道已完成鉴权，svc 侧不再握手，首帧即请求。
	srv := &svc.Server{Trusted: true, Log: log, Allow: allow}
	b.wg.Add(2)
	go func() {
		defer b.wg.Done()
		b.pump()
	}()
	go func() {
		defer b.wg.Done()
		srv.ServeConn(b.conn)
		s.toolMu.Lock()
		if s.svc == b {
			s.svc = nil
		}
		s.toolMu.Unlock()
		b.close()
	}()
	go func() {
		b.wg.Wait()
		close(b.finished)
	}()
	return b
}

// closeSvcBridge 关闭文件传输通道并让服务端 goroutine 退出。
func (s *session) closeSvcBridge() {
	s.toolMu.Lock()
	b := s.svc
	s.svc = nil
	s.toolMu.Unlock()
	if b != nil {
		b.close()
	}
}

// svcBridgeFinished 返回当前文件传输通道的退出信号（没有通道时返回 nil）。
func (s *session) svcBridgeFinished() <-chan struct{} {
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	if s.svc == nil {
		return nil
	}
	return s.svc.finished
}

// svcBridgeConn 把 svc 服务端的字节流适配成控制通道消息（net.Conn 最小实现）。
type svcBridgeConn struct {
	s *session
	r *io.PipeReader
}

func (c *svcBridgeConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *svcBridgeConn) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		n := len(p) - written
		if n > toolChunk {
			n = toolChunk
		}
		if err := c.s.send(proto.CtrlSvcData, proto.Blob(p[written:written+n])); err != nil {
			return written, err
		}
		written += n
	}
	return written, nil
}

func (c *svcBridgeConn) Close() error {
	_ = c.r.CloseWithError(errSvcClosed)
	return nil
}

// svcBridgeAddr 是文件传输通道的占位地址：它不是真实网络端点。
type svcBridgeAddr struct{}

func (svcBridgeAddr) Network() string { return "ogvsvc" }

func (svcBridgeAddr) String() string { return "desktop-session" }

func (c *svcBridgeConn) LocalAddr() net.Addr              { return svcBridgeAddr{} }
func (c *svcBridgeConn) RemoteAddr() net.Addr             { return svcBridgeAddr{} }
func (c *svcBridgeConn) SetDeadline(time.Time) error      { return nil }
func (c *svcBridgeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *svcBridgeConn) SetWriteDeadline(time.Time) error { return nil }

func portMapStatus(ch, status uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b, ch)
	binary.LittleEndian.PutUint32(b[4:], status)
	return b
}
