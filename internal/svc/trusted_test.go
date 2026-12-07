package svc

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opengv/internal/logx"
)

// TestTrustedServerServesPreAuthorizedClient 验证 Trusted 服务端跳过准入握手：
// 控制器侧的 NewClient 直接把字节流当作已授权连接，首帧即 List 请求。
func TestTrustedServerServesPreAuthorizedClient(t *testing.T) {
	t.Run("ServeConn", func(t *testing.T) { runTrustedList(t, false) })
	t.Run("ServeConnAfterMagic", func(t *testing.T) { runTrustedList(t, true) })
}

func runTrustedList(t *testing.T, afterMagic bool) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "share")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "报告.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 日志放在被列目录之外，且测试结束前关闭，否则会污染目录列表并占住临时文件。
	logger := logx.New(filepath.Join(root, "svc.log"), false)
	defer logger.Close()
	clientConn, serverConn := net.Pipe()
	srv := &Server{Trusted: true, Log: logger}
	served := make(chan struct{})
	go func() {
		defer close(served)
		if afterMagic {
			// 模拟控制端口复用：首个 4 字节 magic 已被上层读取。
			var magic [4]byte
			if _, err := io.ReadFull(serverConn, magic[:]); err != nil {
				return
			}
			srv.ServeConnAfterMagic(serverConn)
			return
		}
		srv.ServeConn(serverConn)
	}()

	cl, err := NewClient(clientConn)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	entries, err := cl.List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "报告.txt" || entries[0].Size != 5 || entries[0].IsDir {
		t.Fatalf("List = %+v, want 单个 5 字节文件", entries)
	}
	if err := cl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("Trusted 服务端未在客户端关闭后退出")
	}
}

// TestNewClientRejectsNil 保证入口对空连接给出明确错误而不是空指针。
func TestNewClientRejectsNil(t *testing.T) {
	if _, err := NewClient(nil); err == nil {
		t.Fatal("NewClient(nil) = nil error")
	}
}
