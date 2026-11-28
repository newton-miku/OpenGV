// Command ogv-castpreview is a standalone, one-viewer LAN mirror.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"

	"opengv/internal/castpair"
	"opengv/internal/castpreview"
)

const buildVersion = "0.1.0-preview.1"

type launcher struct {
	mu                      sync.Mutex
	opt                     options
	setup, owner, localHost string
	gateway                 *castpair.Gateway
	service                 *castpreview.Service
	outside                 *http.Server
	closing                 bool
	quit                    func()
	open                    func(options) (endpoint, error)
}

func httpServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
}

func (l *launcher) startShare() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return errors.New("启动器正在退出")
	}
	if l.service != nil {
		return nil
	}
	if l.opt.selfTest {
		l.service = castpreview.New(l.owner, "http://"+l.localHost+"/watch")
		return nil
	}
	ep, e := l.open(l.opt)
	if e != nil {
		return e
	}
	svc := castpreview.New(l.owner, ep.viewerURL)
	srv := httpServer(viewerSite(ep, svc.ViewerAPI()))
	l.service = svc
	l.outside = srv
	go func() {
		if err := srv.Serve(ep.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			l.quit()
		}
	}()
	return nil
}

func (l *launcher) close(ctx context.Context) {
	l.mu.Lock()
	l.closing = true
	s := l.outside
	l.mu.Unlock()
	if s != nil {
		_ = s.Shutdown(ctx)
		_ = s.Close()
	}
}
func (l *launcher) active() *castpreview.Service { l.mu.Lock(); defer l.mu.Unlock(); return l.service }

func replyJSON(w http.ResponseWriter, status int, x any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(x)
}
func setupPOST(w http.ResponseWriter, r *http.Request, token string) bool {
	fail := func(n int) bool {
		replyJSON(w, n, map[string]string{"error": "请求未通过本机启动校验"})
		return false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		return fail(405)
	}
	if len(r.Header.Values("Origin")) != 1 || !strings.EqualFold(r.Header.Get("Origin"), "http://"+r.Host) {
		return fail(403)
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site != "" && site != "same-origin" {
		return fail(403)
	}
	av := r.Header.Values("Authorization")
	if token == "" || len(av) != 1 || subtle.ConstantTimeCompare([]byte(av[0]), []byte("Bearer "+token)) != 1 {
		return fail(403)
	}
	ct, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || ct != "application/json" {
		return fail(415)
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 256))
	if e != nil {
		return fail(413)
	}
	var empty map[string]json.RawMessage
	if json.Unmarshal(b, &empty) != nil || empty == nil || len(empty) != 0 {
		return fail(400)
	}
	return true
}

func (l *launcher) local(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/":
		serveAsset(w, r, "start.html")
		return
	case "/assets/start.js":
		serveAsset(w, r, "start.js")
		return
	case "/assets/start.css":
		serveAsset(w, r, "start.css")
		return
	case "/share", "/watch":
		serveAsset(w, r, "web/index.html")
		return
	case "/api/setup/share":
		if !setupPOST(w, r, l.setup) {
			return
		}
		if e := l.startShare(); e != nil {
			replyJSON(w, 503, map[string]string{"error": e.Error()})
			return
		}
		replyJSON(w, 200, map[string]string{"shareURL": "/share#owner=" + l.owner})
		return
	case "/api/setup/quit":
		if !setupPOST(w, r, l.setup) {
			return
		}
		replyJSON(w, 200, map[string]bool{"ok": true})
		l.quit()
		return
	case "/api/receiver/pair":
		l.gateway.PairAPI().ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		webAsset(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/owner/") {
		if s := l.active(); s != nil {
			s.OwnerAPI().ServeHTTP(w, r)
			return
		}
		replyJSON(w, 409, map[string]string{"error": "请在本机首页选择发送"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/view/") {
		if l.opt.selfTest {
			if s := l.active(); s != nil {
				s.ViewerAPI().ServeHTTP(w, r)
				return
			}
		}
		l.gateway.ViewAPI().ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func openBrowser(u string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u)
	case "darwin":
		c = exec.Command("open", u)
	case "linux":
		c = exec.Command("xdg-open", u)
	default:
		return errors.New("没有桌面浏览器启动方式")
	}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

func run(o options) error {
	if err := o.validate(); err != nil {
		return err
	}
	local, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	defer local.Close()
	setup, e := newSecret()
	if e != nil {
		return e
	}
	own, e := newSecret()
	if e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	l := &launcher{opt: o, setup: setup, owner: own, localHost: local.Addr().String(), gateway: castpair.New(setup), quit: cancel, open: openEndpoint}
	if o.selfTest {
		if e = l.startShare(); e != nil {
			return e
		}
	}
	srv := httpServer(filtered(l.localHost, nil, http.HandlerFunc(l.local)))
	done := make(chan error, 1)
	go func() { done <- srv.Serve(local) }()
	if o.selfTest {
		fmt.Println("OWNER_URL=http://" + l.localHost + "/share#owner=" + own)
	} else {
		fmt.Println("OpenGV 局域网镜像预览：请使用刚打开的本机首页。按 Ctrl+C 或关闭此控制台即可退出。")
		if e = openBrowser("http://" + l.localHost + "/#setup=" + setup); e != nil {
			_ = srv.Close()
			return fmt.Errorf("打开默认桌面浏览器失败：%w", e)
		}
	}
	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-done:
	}
	stop, c := context.WithTimeout(context.Background(), 3*time.Second)
	defer c()
	l.close(stop)
	_ = srv.Shutdown(stop)
	_ = srv.Close()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func main() {
	var opt options
	var version bool
	flag.StringVar(&opt.ip, "lan-ip", "", "指定发送机实际连接 Wi-Fi / 网线的私有 IPv4")
	flag.IntVar(&opt.port, "port", 0, "发送端口；默认自动，可信 HTTPS 模式取自 --viewer-origin")
	flag.StringVar(&opt.origin, "viewer-origin", "", "用于浏览器直接观看的 HTTPS origin，例如 https://cast.example.com:8443")
	flag.StringVar(&opt.cert, "tls-cert", "", "与该 HTTPS 名称匹配的受信证书链 PEM")
	flag.StringVar(&opt.key, "tls-key", "", "PEM 私钥")
	flag.BoolVar(&opt.selfTest, "self-test-listen", false, "仅本机回环自动验收；机器可读输出含临时 owner 票据，请勿分享")
	flag.BoolVar(&version, "version", false, "显示版本")
	flag.Parse()
	if version {
		fmt.Println("OpenGV Cast " + buildVersion + " " + runtime.GOOS + "/" + runtime.GOARCH)
		return
	}
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(opt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
