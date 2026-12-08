package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
	"opengv/internal/svc"
)

const (
	// toolChunkBytes bounds one terminal or forwarded byte block on the wire.
	toolChunkBytes = 8 << 10
	// toolInputBytes keeps a pasted command under the host's 4 KiB input limit.
	toolInputBytes   = 4000
	toolScrollback   = 400
	toolTerminalCols = 120
	toolTerminalRows = 32
)

// sendTool wraps a tool payload the way both transports expect it: the LAN
// stream needs the blob length prefix, and the typed desktop channel keeps the
// same payload so one parser serves both.
func (l *liveLink) sendTool(typ uint32, body []byte) error {
	return l.send(typ, proto.Blob(body))
}

// handleTool routes an inbound tool message body. Both transports deliver the
// blob prefix on the wire; the caller strips it so this parser sees the body.
func (l *liveLink) handleTool(typ uint32, body []byte) error {
	switch typ {
	case proto.CtrlTerminalData:
		l.presenter.terminalData(body)
	case proto.CtrlTerminalClose:
		l.presenter.terminalClosed()
	case proto.CtrlPortMapResult:
		if len(body) != 8 {
			return fmt.Errorf("会话收到无效的端口映射结果")
		}
		l.presenter.portResult(binary.LittleEndian.Uint32(body), binary.LittleEndian.Uint32(body[4:]))
	case proto.CtrlPortMapData:
		if len(body) < 5 {
			return fmt.Errorf("会话收到无效的端口映射数据")
		}
		l.presenter.portData(binary.LittleEndian.Uint32(body), body[4:])
	case proto.CtrlPortMapClose:
		if len(body) != 8 {
			return fmt.Errorf("会话收到无效的端口映射关闭消息")
		}
		l.presenter.portClosed(binary.LittleEndian.Uint32(body), binary.LittleEndian.Uint32(body[4:]))
	case proto.CtrlSvcData:
		l.presenter.svcData(body)
	default:
		return fmt.Errorf("会话收到未知工具消息：%d", typ)
	}
	return nil
}

// terminalState is the client-side scrollback. The host owns the shell; this
// only keeps the tail the window paints.
type terminalState struct {
	mu      sync.Mutex
	lines   []string
	partial string
	status  string
	input   string
	window  *mygo.Window
}

func (t *terminalState) appendData(data []byte) {
	t.mu.Lock()
	text := t.partial + string(data)
	t.partial = ""
	lines := t.lines
	for {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSuffix(text[:i], "\r")
		// A carriage return inside a finished line rewrites it too: cmd.exe
		// progress output ends up as "10%\r50%\r\n".
		if j := strings.LastIndexByte(line, '\r'); j >= 0 {
			line = line[j+1:]
		}
		lines = append(lines, line)
		text = text[i+1:]
	}
	// A carriage return without a newline rewrites the same line (progress
	// output); keep only what follows the last one.
	if i := strings.LastIndexByte(text, '\r'); i >= 0 {
		text = text[i+1:]
	}
	t.partial = text
	if len(lines) > toolScrollback {
		lines = append([]string(nil), lines[len(lines)-toolScrollback:]...)
	}
	t.lines = lines
	w := t.window
	t.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

func (t *terminalState) setStatus(status string) {
	t.mu.Lock()
	t.status = status
	w := t.window
	t.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

func (t *terminalState) snapshot() (lines []string, partial, status, input string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.lines...), t.partial, t.status, t.input
}

// ensureTerminal creates the scrollback holder on first use.
func (p *livePresenter) ensureTerminal() *terminalState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.term == nil {
		p.term = &terminalState{status: "正在打开终端…"}
	}
	return p.term
}

func (p *livePresenter) setToolControl(fn func(uint32, []byte) error) {
	p.mu.Lock()
	p.toolControl = fn
	tool := p.autoTool
	p.autoTool = ""
	p.mu.Unlock()
	if tool != "" {
		p.scheduleTool(tool)
	}
}

// scheduleTool opens the tool requested by --tool on the UI thread. A tool that
// cannot open reports in its own window; it never ends the session.
func (p *livePresenter) scheduleTool(tool string) {
	open := p.toolOpener(tool)
	if open == nil || p.schedule == nil {
		return
	}
	p.schedule(func() {
		p.mu.Lock()
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return
		}
		open()
	})
}

// toolOpener resolves a --tool value to the window it opens. A nil result means
// the value names no tool, so the session starts without an extra window.
func (p *livePresenter) toolOpener(tool string) func() {
	switch tool {
	case desktopui.DeviceToolTerminal:
		return p.openTerminal
	case desktopui.DeviceToolPortMap:
		return p.openPortMap
	case desktopui.DeviceToolFiles:
		return p.openFileTransfer
	}
	return nil
}

func (p *livePresenter) toolSend(typ uint32, body []byte) error {
	p.mu.Lock()
	fn := p.toolControl
	p.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("当前会话没有可用的控制通道")
	}
	return fn(typ, body)
}

// openTerminal opens the remote shell window. It runs on the UI thread; the
// wire side is handed to a worker so a slow transport never blocks rendering.
func (p *livePresenter) openTerminal() {
	t := p.ensureTerminal()
	t.mu.Lock()
	if t.window != nil {
		w := t.window
		t.mu.Unlock()
		w.Focus()
		return
	}
	t.mu.Unlock()
	view := &desktopui.Terminal{Title: "OpenGV · 远程终端"}
	var w *mygo.Window
	w = mygo.NewWindow(mygo.WindowOptions{
		Title: "OpenGV · 远程终端", Width: 960, Height: 620, UseContentSize: true,
		MinWidth: 640, MinHeight: 400,
		Content: ui.View(func(c *ui.Context) {
			lines, partial, status, input := t.snapshot()
			view.Lines, view.Partial, view.Status, view.Input = lines, partial, status, input
			view.OnSubmit = p.submitTerminal
			view.OnClose = w.Close
			view.View(c)
		}),
	})
	t.mu.Lock()
	t.window, t.status = w, "已连接"
	t.mu.Unlock()
	w.OnClosed(func() {
		t.mu.Lock()
		t.window = nil
		t.mu.Unlock()
		go func() { _ = p.toolSend(proto.CtrlTerminalClose, nil) }()
	})
	size := make([]byte, 8)
	binary.LittleEndian.PutUint32(size, toolTerminalCols)
	binary.LittleEndian.PutUint32(size[4:], toolTerminalRows)
	go func() {
		if err := p.toolSend(proto.CtrlTerminalOpen, size); err != nil {
			t.setStatus("打开终端失败：" + err.Error())
		}
	}()
}

// submitTerminal sends the typed line. It runs on the UI thread, so the wire
// write happens on a worker.
func (p *livePresenter) submitTerminal() {
	t := p.ensureTerminal()
	t.mu.Lock()
	text := strings.TrimRight(t.input, "\r\n")
	t.input = ""
	t.mu.Unlock()
	if text == "" {
		return
	}
	go func() {
		if err := p.sendTerminalInput(text + "\r"); err != nil {
			t.setStatus("发送失败：" + err.Error())
		}
	}()
}

func (p *livePresenter) sendTerminalInput(text string) error {
	data := []byte(text)
	for len(data) > 0 {
		n := len(data)
		if n > toolInputBytes {
			n = toolInputBytes
		}
		if err := p.toolSend(proto.CtrlTerminalInput, data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (p *livePresenter) terminalData(data []byte) {
	p.ensureTerminal().appendData(data)
}

func (p *livePresenter) terminalClosed() {
	t := p.ensureTerminal()
	t.setStatus("被控端已结束终端会话")
}

// portMapHub owns the local listener and every forwarded connection. It is
// created when the window opens and torn down when it closes.
type portMapHub struct {
	mu      sync.Mutex
	send    func(uint32, []byte) error
	ln      net.Listener
	target  string
	next    uint32
	conns   map[uint32]net.Conn
	entries []desktopui.PortMapEntry
	status  string
	window  *mygo.Window
}

func (p *livePresenter) ensurePorts() *portMapHub {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ports == nil {
		p.ports = &portMapHub{send: p.toolSend, conns: map[uint32]net.Conn{}, status: "填写本机端口与被控端目标地址后开始转发。"}
	}
	return p.ports
}

// openPortMap opens the forwarding window on the UI thread.
func (p *livePresenter) openPortMap() {
	h := p.ensurePorts()
	h.mu.Lock()
	if h.window != nil {
		w := h.window
		h.mu.Unlock()
		w.Focus()
		return
	}
	h.mu.Unlock()
	view := &desktopui.PortMap{Title: "OpenGV · 端口映射", LocalPort: "13389"}
	var w *mygo.Window
	w = mygo.NewWindow(mygo.WindowOptions{
		Title: "OpenGV · 端口映射", Width: 880, Height: 560, UseContentSize: true,
		MinWidth: 640, MinHeight: 420,
		Content: ui.View(func(c *ui.Context) {
			h.fill(view)
			view.OnStart = func() { h.start(view.LocalPort, view.Target) }
			view.OnStop = func() { h.stop("已停止转发") }
			view.OnClose = w.Close
			view.View(c)
		}),
	})
	h.mu.Lock()
	h.window = w
	h.mu.Unlock()
	w.OnClosed(func() {
		h.stop("窗口已关闭，转发已停止")
		h.mu.Lock()
		h.window = nil
		h.mu.Unlock()
	})
}

// fill publishes hub state into the view. It must run on the UI thread.
func (h *portMapHub) fill(view *desktopui.PortMap) {
	h.mu.Lock()
	view.Status = h.status
	view.Running = h.ln != nil
	view.Entries = append([]desktopui.PortMapEntry(nil), h.entries...)
	h.mu.Unlock()
}

func (h *portMapHub) repaint() {
	h.mu.Lock()
	w := h.window
	h.mu.Unlock()
	if w != nil {
		w.Update(func() {})
	}
}

func (h *portMapHub) start(localPort, target string) {
	port, err := strconv.Atoi(strings.TrimSpace(localPort))
	if err != nil || port < 1 || port > 65535 {
		h.setStatus("本机端口必须是 1-65535 之间的整数")
		return
	}
	target = strings.TrimSpace(target)
	if host, portText, err := net.SplitHostPort(target); err != nil || host == "" || portText == "" {
		h.setStatus("目标地址需写成 host:port，例如 10.0.0.5:3389")
		return
	}
	h.mu.Lock()
	if h.ln != nil {
		h.mu.Unlock()
		h.setStatus("转发已在运行，先停止再修改端口")
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		h.mu.Unlock()
		h.setStatus("本机端口监听失败：" + err.Error())
		return
	}
	h.ln, h.target = ln, target
	h.conns = map[uint32]net.Conn{}
	h.entries = nil
	h.status = fmt.Sprintf("正在转发 127.0.0.1:%d → %s", port, target)
	h.mu.Unlock()
	h.repaint()
	go h.acceptLoop(ln)
}

func (h *portMapHub) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go h.serve(conn)
	}
}

func (h *portMapHub) serve(conn net.Conn) {
	ch, target := h.addConn(conn)
	if ch == 0 {
		_ = conn.Close()
		return
	}
	if err := h.send(proto.CtrlPortMapOpen, portMapOpenBody(ch, target)); err != nil {
		h.dropConn(ch, "打开失败："+err.Error())
		_ = conn.Close()
		return
	}
	h.pumpConn(ch, conn)
}

func (h *portMapHub) addConn(conn net.Conn) (uint32, string) {
	h.mu.Lock()
	if h.ln == nil {
		h.mu.Unlock()
		return 0, ""
	}
	h.next++
	ch := h.next
	h.conns[ch] = conn
	h.entries = append(h.entries, desktopui.PortMapEntry{
		Channel: "#" + strconv.Itoa(int(ch)),
		Target:  h.target,
		State:   "正在连接",
	})
	target := h.target
	h.mu.Unlock()
	h.repaint()
	return ch, target
}

func (h *portMapHub) pumpConn(ch uint32, conn net.Conn) {
	buf := make([]byte, toolChunkBytes)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			if sendErr := h.send(proto.CtrlPortMapData, portMapDataBody(ch, buf[:n])); sendErr != nil {
				h.dropConn(ch, "发送失败："+sendErr.Error())
				_ = conn.Close()
				return
			}
		}
		if err != nil {
			h.dropConn(ch, "已关闭")
			_ = h.send(proto.CtrlPortMapClose, portMapStatusBody(ch, 0))
			_ = conn.Close()
			return
		}
	}
}

func (h *portMapHub) setStatus(status string) {
	h.mu.Lock()
	h.status = status
	h.mu.Unlock()
	h.repaint()
}

// dropConn closes one channel locally and removes it from the list.
func (h *portMapHub) dropConn(ch uint32, state string) {
	h.mu.Lock()
	conn := h.conns[ch]
	delete(h.conns, ch)
	for i := range h.entries {
		if h.entries[i].Channel == "#"+strconv.Itoa(int(ch)) {
			h.entries[i].State = state
		}
	}
	h.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	h.repaint()
}

func (h *portMapHub) stop(reason string) {
	h.mu.Lock()
	ln := h.ln
	conns := h.conns
	h.ln = nil
	h.conns = map[uint32]net.Conn{}
	if reason != "" {
		h.status = reason
	}
	h.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for ch, conn := range conns {
		_ = conn.Close()
		_ = h.send(proto.CtrlPortMapClose, portMapStatusBody(ch, 0))
	}
	h.repaint()
}

func (h *portMapHub) result(ch, status uint32) {
	h.mu.Lock()
	for i := range h.entries {
		if h.entries[i].Channel == "#"+strconv.Itoa(int(ch)) {
			if status == 1 {
				h.entries[i].State = "已连接"
			} else {
				h.entries[i].State = "被控端连接失败"
			}
		}
	}
	conn := h.conns[ch]
	if status != 1 {
		delete(h.conns, ch)
	}
	h.mu.Unlock()
	if status != 1 && conn != nil {
		_ = conn.Close()
	}
	h.repaint()
}

func (h *portMapHub) data(ch uint32, body []byte) {
	h.mu.Lock()
	conn := h.conns[ch]
	h.mu.Unlock()
	if conn == nil {
		return
	}
	if _, err := conn.Write(body); err != nil {
		h.dropConn(ch, "写入失败")
	}
}

func (h *portMapHub) closed(ch, status uint32) {
	state := "被控端已关闭"
	if status != 0 {
		state = "被控端连接失败"
	}
	h.dropConn(ch, state)
}

func (p *livePresenter) portResult(ch, status uint32) {
	p.mu.Lock()
	h := p.ports
	p.mu.Unlock()
	if h != nil {
		h.result(ch, status)
	}
}

func (p *livePresenter) portData(ch uint32, body []byte) {
	p.mu.Lock()
	h := p.ports
	p.mu.Unlock()
	if h != nil {
		h.data(ch, body)
	}
}

func (p *livePresenter) portClosed(ch, status uint32) {
	p.mu.Lock()
	h := p.ports
	p.mu.Unlock()
	if h != nil {
		h.closed(ch, status)
	}
}

func portMapOpenBody(ch uint32, target string) []byte {
	b := make([]byte, 4+len(target))
	binary.LittleEndian.PutUint32(b, ch)
	copy(b[4:], target)
	return b
}

func portMapDataBody(ch uint32, data []byte) []byte {
	b := make([]byte, 4+len(data))
	binary.LittleEndian.PutUint32(b, ch)
	copy(b[4:], data)
	return b
}

func portMapStatusBody(ch, status uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b, ch)
	binary.LittleEndian.PutUint32(b[4:], status)
	return b
}

// svcLinkAdapter carries the file service byte stream over the session control
// channel. Write splits it into CtrlSvcData fragments and Read hands back the
// fragments the host sent, in arrival order. Closing it ends only this window's
// stream, never the desktop session that carries it.
type svcLinkAdapter struct {
	send func(uint32, []byte) error

	mu      sync.Mutex
	chunks  [][]byte
	partial []byte
	queued  int
	closed  bool
	wake    chan struct{} // buffered(1): a fragment or the closure is waiting.
}

// svcLinkQueueBytes bounds how far the window may fall behind before its stream
// is dropped. Losing bytes silently would corrupt the service framing, so an
// overflow closes the link and lets the client report the failure.
const svcLinkQueueBytes = 1 << 20

func newSvcLink(send func(uint32, []byte) error) *svcLinkAdapter {
	return &svcLinkAdapter{send: send, wake: make(chan struct{}, 1)}
}

// Read fills p from the queued fragments without waiting for more once it has
// something to return, the way a byte stream is expected to behave.
func (a *svcLinkAdapter) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		a.mu.Lock()
		n := 0
		for n < len(p) {
			if len(a.partial) == 0 {
				if len(a.chunks) == 0 {
					break
				}
				a.partial, a.chunks = a.chunks[0], a.chunks[1:]
				a.queued -= len(a.partial)
			}
			c := copy(p[n:], a.partial)
			n += c
			a.partial = a.partial[c:]
			if len(a.partial) == 0 {
				a.partial = nil
			}
		}
		if n > 0 {
			a.mu.Unlock()
			return n, nil
		}
		closed := a.closed
		a.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		<-a.wake
	}
}

func (a *svcLinkAdapter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > toolChunkBytes {
			n = toolChunkBytes
		}
		a.mu.Lock()
		closed := a.closed
		a.mu.Unlock()
		if closed {
			return written, io.ErrClosedPipe
		}
		if err := a.send(proto.CtrlSvcData, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (a *svcLinkAdapter) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.chunks, a.partial, a.queued = nil, nil, 0
	a.mu.Unlock()
	a.signal()
	return nil
}

// deliver queues one inbound fragment. With no window reading, the presenter
// drops it instead of buffering it here.
func (a *svcLinkAdapter) deliver(body []byte) {
	if len(body) == 0 {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	if a.queued+len(body) > svcLinkQueueBytes {
		a.mu.Unlock()
		_ = a.Close()
		return
	}
	a.chunks = append(a.chunks, append([]byte(nil), body...))
	a.queued += len(body)
	a.mu.Unlock()
	a.signal()
}

func (a *svcLinkAdapter) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// fileWindow is the two-pane transfer window a session opened over its own
// control channel, plus the byte stream that carries it.
type fileWindow struct {
	window *mygo.Window
	link   *svcLinkAdapter
}

// svcData hands one inbound fragment to the open window; with no window the
// fragment is dropped.
func (p *livePresenter) svcData(body []byte) {
	p.mu.Lock()
	f := p.files
	p.mu.Unlock()
	if f != nil {
		f.link.deliver(body)
	}
}

// openFileTransfer opens the two-pane window on this session's own control
// channel: the service client speaks over CtrlSvcData fragments instead of
// dialing the LAN port, so an admitted desktop session needs no extra password.
// It runs on the UI thread; the wire side stays on the workers.
func (p *livePresenter) openFileTransfer() {
	p.mu.Lock()
	if f := p.files; f != nil && f.window != nil {
		w := f.window
		p.mu.Unlock()
		w.Focus()
		return
	}
	name := p.model.peerName
	p.mu.Unlock()
	f := &fileWindow{link: newSvcLink(p.toolSend)}
	client, err := svc.NewClient(f.link)
	if err != nil {
		_ = f.link.Close()
		log.Printf("打开文件传输：%v", err)
		return
	}
	// Register the stream before the window issues its first request: the reply
	// arrives as fragments, and dropping the first one would stall the client on
	// a frame it never finishes reading.
	p.mu.Lock()
	p.files = f
	p.mu.Unlock()
	w := openFileTransferClient(client, name, func() {
		p.mu.Lock()
		if p.files == f {
			p.files = nil
		}
		p.mu.Unlock()
		_ = f.link.Close()
	})
	p.mu.Lock()
	f.window = w
	p.mu.Unlock()
}
