// The Web controller only initiates connections explicitly selected in the browser.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"
)

const version = "0.1.0"

func launcher(u string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u)
	case "darwin":
		c = exec.Command("open", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	if e := c.Start(); e != nil {
		return e
	}
	go func() { _ = c.Wait() }()
	return nil
}
func openURL(origin, token string) string { return origin + "/#token=" + token }
func run(ctx context.Context, o options) error {
	ps, e := privateInterfaces()
	if e != nil {
		return e
	}
	cfg, e := makeConfig(o, ps)
	if e != nil {
		return e
	}
	var tc *tls.Config
	if cfg.lan {
		cc, e := tls.LoadX509KeyPair(cfg.cert, cfg.key)
		if e != nil {
			return e
		}
		leaf, e := x509.ParseCertificate(cc.Certificate[0])
		if e != nil {
			return e
		}
		u, _ := url.Parse(cfg.origin)
		if e = leaf.VerifyHostname(u.Hostname()); e != nil {
			return errors.New("TLS 证书的名称与浏览器 -origin 不匹配")
		}
		now := time.Now()
		if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
			return errors.New("TLS 证书不在有效期")
		}
		tc = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cc}, NextProtos: []string{"http/1.1"}}
	}
	l, e := net.Listen("tcp4", cfg.listen.String())
	if e != nil {
		return e
	}
	defer l.Close()
	if !cfg.lan {
		cfg.origin = "http://" + l.Addr().String()
	}
	var b [32]byte
	if _, e = rand.Read(b[:]); e != nil {
		return e
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	h := newBridge(ctx, cfg, token, nativeDial)
	defer h.stop()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 4 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	if tc != nil {
		l = tls.NewListener(l, tc)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	fmt.Println("OPEN_URL=" + openURL(cfg.origin, token))
	if !o.noOpen && !cfg.lan {
		if e := launcher(openURL(cfg.origin, token)); e != nil {
			fmt.Fprintln(os.Stderr, "请用本机浏览器打开上面的完整地址。")
		}
	}
	select {
	case <-ctx.Done():
		_ = srv.Close()
		e = <-done
	case e = <-done:
	}
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func main() {
	var o options
	var v bool
	flag.StringVar(&o.listen, "listen", "127.0.0.1:0", "浏览器监听；默认仅本机，端口自动选择")
	flag.StringVar(&o.target, "host", "", "固定被控端 IPv4[:端口]；本机模式可在页面手填")
	flag.StringVar(&o.origin, "origin", "", "LAN 模式的受信任 HTTPS origin")
	flag.StringVar(&o.cert, "tls-cert", "", "LAN HTTPS 证书链 PEM")
	flag.StringVar(&o.key, "tls-key", "", "LAN HTTPS 私钥 PEM")
	flag.BoolVar(&o.noOpen, "no-open", false, "不自动打开浏览器")
	flag.BoolVar(&v, "version", false, "显示版本")
	flag.Parse()
	if v {
		fmt.Println("OpenGV Web Controller", version, runtime.GOOS+"/"+runtime.GOARCH)
		return
	}
	ctx, end := signal.NotifyContext(context.Background(), os.Interrupt)
	defer end()
	if err := run(ctx, o); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
