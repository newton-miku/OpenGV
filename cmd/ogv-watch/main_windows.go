//go:build windows && mygo_retained

// Command ogv-watch is an isolated, read-only MyGo 1.0 viewer. It never
// accepts a control session, a password argument, or an account handoff.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/lanlink"
	"opengv/internal/mygowindow"
	"opengv/internal/proto"
	"opengv/internal/streamhud"
)

const watchInputTimeout = 5 * time.Second

// Parse the literal before adding a default port. The general LAN parser
// also accepts host names and strips unmatched brackets on bare addresses.
func watchAddr(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	ap, err := netip.ParseAddrPort(raw)
	if err != nil {
		// A bare IPv6 literal may also be enclosed in a pair of brackets.
		if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") && strings.Contains(raw, ":") {
			raw = raw[1 : len(raw)-1]
		}
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			return "", errors.New("请指定局域网 IP 地址")
		}
		ap = netip.AddrPortFrom(ip, proto.PortCtrl)
	}
	ip := ap.Addr()
	// Never resolve a name, accept a public endpoint or pass lanlink an
	// unsupported scoped or IPv4-mapped IPv6 literal.
	if ap.Port() == 0 || ip.Zone() != "" || ip.Is4In6() ||
		!(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return "", errors.New("仅支持可信局域网 IP 地址和有效端口")
	}
	return ap.String(), nil
}

func watchOptions(args []string, stdin io.Reader) (lanlink.Options, error) {
	var opts lanlink.Options
	if len(args) == 0 {
		return opts, nil
	}
	if len(args) != 3 || args[0] != "--connect-session" || args[2] != "--view-only" {
		return opts, errors.New("仅支持 --connect-session <局域网 IP[:端口]> --view-only")
	}
	addr, err := watchAddr(args[1])
	if err != nil {
		return opts, err
	}
	password, err := readWatchInput(stdin, watchInputTimeout)
	if err != nil {
		return opts, err
	}
	return lanlink.Options{Addr: addr, Password: password, WatchOnly: true}, nil
}

func readWatchInput(stdin io.Reader, limit time.Duration) (string, error) {
	// The launcher writes the exact bytes and closes the pipe. Never wait
	// for EOF on an interactive console or echo what the user types there.
	if stdin == nil {
		return "", errors.New("缺少观看会话的标准输入")
	}
	if file, ok := stdin.(*os.File); ok {
		var mode uint32
		if syscall.GetConsoleMode(syscall.Handle(file.Fd()), &mode) == nil {
			return "", errors.New("请通过标准输入管道传递观看凭据")
		}
	}
	// The byte limit alone cannot interrupt an inherited pipe whose writer
	// never closes. A timeout must reject even an otherwise valid prefix.
	var timeout *time.Timer
	if pipe, ok := stdin.(io.ReadCloser); ok {
		timeout = time.AfterFunc(limit, func() { _ = pipe.Close() })
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, lanlink.MaxPasswordLen+1))
	defer clear(raw)
	if timeout != nil && !timeout.Stop() {
		return "", errors.New("等待观看凭据超时")
	}
	if err != nil || len(raw) > lanlink.MaxPasswordLen {
		return "", errors.New("读取观看凭据失败")
	}
	return string(raw), nil
}

func main() {
	opts, err := watchOptions(os.Args[1:], os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	v := newViewer()
	stop := sync.OnceFunc(func() {
		cancel()
		if v.video != nil {
			v.video.Close()
		}
	})
	var worker sync.WaitGroup
	mygo.App.WhenReady(func() {
		title := "OpenGV  ·  仅观看（局域网未加密）   |   单击切换统计   ·   F11 全屏"
		if opts.Addr == "" {
			title = "OpenGV  ·  本机渲染预览   |   单击切换统计   ·   F11 全屏   ·   空格暂停"
			v.preview = make(chan previewState, 1)
		}
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: title, Width: 960, Height: 540, UseContentSize: true, MinWidth: 360, MinHeight: 240,
			Transparent: true, Content: ui.View(v.view),
		})
		v.attach(mygowindow.NewVideo(w.NativeHandle()))
		v.fullscreen = w.ToggleFullScreen
		v.leaveFullscreen = func() {
			if w.IsFullScreen() {
				w.SetFullScreen(false)
			}
		}
		w.OnClosed(stop)
		worker.Go(func() {
			post := func(fn func()) {
				if ctx.Err() != nil {
					return
				}
				w.Update(func() {
					if ctx.Err() == nil {
						fn()
					}
				})
			}
			stream, stopStream := context.WithCancelCause(ctx)
			defer stopStream(nil)
			errRender := errors.New("watch: native video failed")
			f := &feed{submit: v.video.Submit, buffers: make(watchBuffers, 2), hidden: v.hidden,
				renderFailed: func() { stopStream(errRender) },
				report:       func(sample streamhud.Sample) { post(func() { v.stats.Set(sample) }) }}
			f.ready = func() {
				post(func() {
					v.start(f.width, f.height)
					if f.trace != nil {
						f.trace.hwnd.Store(w.NativeHandle())
					}
				})
			}
			var err error
			if opts.Addr == "" {
				f.preview(stream, v.preview)
			} else {
				opts.OnWait = func() { post(func() { v.status.Set("等待被控端确认观看…") }) }
				err = f.watch(stream, &opts)
			}
			if ctx.Err() == nil {
				reason := "观看已结束"
				switch {
				case errors.Is(context.Cause(stream), errRender):
					reason = "视频渲染失败"
				case errors.Is(err, lanlink.ErrAuth):
					reason = "观看申请未通过，请检查访问密码"
				case errors.Is(err, lanlink.ErrRefused):
					reason = "对方拒绝了观看请求"
				case errors.Is(err, lanlink.ErrIncompatible):
					reason = "对方未确认仅观看，或媒体参数不兼容"
				case errors.Is(err, lanlink.ErrUnreachable):
					reason = "未能连接到设备，或连接已经中断"
				case errors.Is(err, context.DeadlineExceeded):
					reason = "等待画面超时"
				case errors.Is(err, errDecode):
					reason = "视频解码失败"
				}
				post(func() { v.end(reason) })
			}
		})
	})
	err = mygo.App.Run()
	stop()
	worker.Wait()
	opts.Password = ""
	if err != nil {
		log.Fatal(err)
	}
}
