package host

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opengv/internal/proto"
	"opengv/internal/svc"
)

// bridgeTestConn 让测试扮演控制器一端：写请求交给会话的文件传输桥，
// 读应答则从控制通道上取回 CtrlSvcData 分片。
type bridgeTestConn struct {
	s   *session
	c   net.Conn
	rem []byte
}

func (c *bridgeTestConn) Write(p []byte) (int, error) {
	if err := c.s.writeSvcData(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *bridgeTestConn) Read(p []byte) (int, error) {
	for len(c.rem) == 0 {
		// 控制通道消息 = 类型 + 长度前缀 + 负载，类型单独读掉。
		if _, err := proto.ReadType(c.c); err != nil {
			return 0, err
		}
		b, err := proto.ReadBlob(c.c, 1<<20)
		if err != nil {
			return 0, err
		}
		c.rem = b
	}
	n := copy(p, c.rem)
	c.rem = c.rem[n:]
	return n, nil
}

func (c *bridgeTestConn) Close() error { return nil }

// TestSvcBridgeListRoundTrip 覆盖文件传输桥的正常路径：连续灌入 CtrlSvcData 分片
// 能完成一次 List 往返，且关闭工具后 goroutine 退出、后续分片立即报错。
func TestSvcBridgeListRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("准备测试文件失败：%v", err)
	}
	hostSide, ctlSide := net.Pipe()
	defer hostSide.Close()
	defer ctlSide.Close()

	s := &session{c: hostSide}
	cl, err := svc.NewClient(&bridgeTestConn{s: s, c: ctlSide})
	if err != nil {
		t.Fatalf("NewClient：%v", err)
	}

	entries, err := cl.List(dir)
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	if len(entries) != 1 || entries[0].Name != "a.txt" || entries[0].IsDir {
		t.Fatalf("List 结果异常：%+v", entries)
	}

	fin := s.svcBridgeFinished()
	if fin == nil {
		t.Fatal("文件传输通道未建立")
	}
	s.closeTools()
	select {
	case <-fin:
	case <-time.After(3 * time.Second):
		t.Fatal("closeTools 后文件传输 goroutine 未退出")
	}
	if err := s.writeSvcData([]byte{1, 2, 3}); !errors.Is(err, errSvcClosed) {
		t.Fatalf("关闭后分片应报 errSvcClosed，实得 %v", err)
	}
}
