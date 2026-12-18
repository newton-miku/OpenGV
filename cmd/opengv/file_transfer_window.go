package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/svc"
)

type fileTransferPane struct {
	label, dir, status string
	parent             func(string) string
	list               func(string) ([]desktopui.TransferEntry, error)
	entries            []desktopui.TransferEntry
	selected           map[int]bool
	history            []string
	request            uint64
	ready, loading     bool
	hasListing         bool // dir was successfully listed, even if a later request failed.
}

type fileTransferJob struct {
	entry     desktopui.TransferEntry
	localDir  string
	remoteDir string
	send      bool
}

type fileTransferController struct {
	window        *mygo.Window
	view          desktopui.FileTransfer
	local, remote fileTransferPane
	ctx           context.Context
	copyFile      func(fileTransferJob) error
	// withService runs one service exchange; a client carried by the session
	// plugs in here instead of dialing the LAN port.
	withService  func(context.Context, func(*svc.Client) error) error
	closeService func()
	title        string
	// sessionLink marks a window that rides the session control channel: remote
	// paths are relative to the peer's home directory, and one connection carries
	// every exchange.
	sessionLink bool
	status      string
	demo, busy  bool
}

func openDemoFileTransferWindow() {
	const localDir, remoteDir = "/本地/桌面", "/远程/文档"
	local := demoTransferFiles{
		"/":                {{Name: "本地", Dir: true}},
		"/本地":              {{Name: "桌面", Dir: true}},
		localDir:           {{Name: "项目资料", Dir: true}, {Name: "OpenGV 使用说明.pdf", Size: "2.4 MB", Modified: "2026-05-20 10:30"}, {Name: "build.log", Size: "18 KB", Modified: "2026-05-21 14:05"}},
		localDir + "/项目资料": {{Name: "README.txt", Size: "3 KB", Modified: "2026-05-19 09:30"}},
	}
	remote := demoTransferFiles{
		"/":               {{Name: "远程", Dir: true}},
		"/远程":             {{Name: "文档", Dir: true}},
		remoteDir:         {{Name: "下载", Dir: true}, {Name: "report.docx", Size: "680 KB", Modified: "2026-05-21 13:50"}, {Name: "notes.txt", Size: "4 KB", Modified: "2026-05-21 14:10"}},
		remoteDir + "/下载": {},
	}
	localOptions := fileTransferDemoLocations(local, localDir, "演示桌面")
	remoteOptions := fileTransferDemoLocations(remote, remoteDir, "演示文档")
	c := &fileTransferController{
		view: desktopui.FileTransfer{
			LocalName: "本机 · 演示", RemoteName: "远程设备 · 演示",
			LocalPath: localDir, RemotePath: remoteDir,
			LocalPathOptions:  localOptions,
			RemotePathOptions: remoteOptions,
			Status:            "演示模式 · 所有操作仅使用内存数据",
		},
		local:  fileTransferPane{label: "本地", dir: localDir, parent: path.Dir, list: local.list},
		remote: fileTransferPane{label: "远程", dir: remoteDir, parent: path.Dir, list: remote.list},
		demo:   true,
		status: "演示模式 · 所有操作仅使用内存数据",
	}
	c.copyFile = func(job fileTransferJob) error {
		if job.send {
			return remote.add(job.remoteDir, job.entry)
		}
		return local.add(job.localDir, job.entry)
	}
	c.open()
}

// fileTransferDemoLocations builds navigable bookmarks using only the in-memory tree.
func fileTransferDemoLocations(tree demoTransferFiles, current, title string) []desktopui.TransferPathOption {
	options := []desktopui.TransferPathOption{{Label: title, Path: current}, {Label: "此电脑", Path: "/"}}
	for _, item := range []struct{ label, dir string }{
		{"(C:)", "C盘"}, {"(D:)", "D盘"}, {"(E:)", "E盘"}, {"网络位置 (Z:)", "Z盘"},
		{"我的文档", "我的文档"}, {"桌面", "桌面"}, {"图片", "图片"}, {"视频", "视频"}, {"音乐", "音乐"}, {"下载", "下载"},
	} {
		dir := "/" + item.dir
		tree["/"] = append(tree["/"], desktopui.TransferEntry{Name: item.dir, Dir: true})
		tree[dir] = nil
		options = append(options, desktopui.TransferPathOption{Label: item.label, Path: dir})
	}
	return options
}

func openFileTransferWindow(addr, password string) {
	endpoint, endpointErr := normalizeSessionAddress(addr)
	localDir, err := os.UserHomeDir()
	if err != nil {
		localDir = "."
	}
	// The service resolves relative paths against the peer's home directory, so
	// the empty path is the top of what the window can browse.
	const remoteDir = ""
	c := &fileTransferController{
		view: desktopui.FileTransfer{
			LocalName: "本机", RemoteName: addr,
			LocalPath: localDir, RemotePath: remoteDir,
			LocalPathOptions:  []desktopui.TransferPathOption{{Label: "本机起始目录", Path: localDir}},
			RemotePathOptions: []desktopui.TransferPathOption{{Label: "远程主目录", Path: remoteDir}},
			Status:            "正在加载目录…",
		},
		local:  fileTransferPane{label: "本地", dir: localDir, parent: filepath.Dir, list: listLocalTransferFiles},
		remote: fileTransferPane{label: "远程", dir: remoteDir, parent: remoteTransferParent},
	}
	c.withService = func(ctx context.Context, use func(*svc.Client) error) error {
		return withFileTransferService(ctx, endpoint, password, use)
	}
	c.remote.list = func(dir string) ([]desktopui.TransferEntry, error) {
		if endpointErr != nil {
			return nil, endpointErr
		}
		return listRemoteTransferFiles(c.ctx, c.withService, dir)
	}
	c.copyFile = func(job fileTransferJob) error {
		return c.withService(c.ctx, job.copyWith)
	}
	c.open()
}

func (c *fileTransferController) open() {
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx = ctx
	title := c.title
	if title == "" {
		title = "OpenGV · 文件传输"
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: title, Width: 960, Height: 616, UseContentSize: true,
		MinWidth: desktopui.FileTransferMinWidth, MinHeight: desktopui.FileTransferMinHeight,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true,
		TitleBarHeight: desktopui.FileTransferTitleBarHeight,
		Content: ui.View(func() {
			ctx := ui.Current()
			ctx.SetTheme(ui.LightTheme())
			c.view.View()
		}),
	})
	c.window = w
	w.OnClosed(func() {
		cancel()
		if c.closeService != nil {
			c.closeService()
		}
	})
	w.OnMaximize(func() { c.update(nil) })
	w.OnUnmaximize(func() { c.update(nil) })
	c.update(func() {
		c.view.Window = desktopui.WindowControls{
			Minimize: w.Minimize, ToggleMaximize: w.ToggleMaximize, Close: w.Close,
			IsMaximized: w.IsMaximized,
		}
		c.view.OnLocalPath, c.view.OnRemotePath = c.navigate(&c.local), c.navigate(&c.remote)
		c.view.OnLocalSelect, c.view.OnRemoteSelect = c.selectFile(&c.local), c.selectFile(&c.remote)
		c.view.OnLocalSelectAll, c.view.OnRemoteSelectAll = c.selectAll(&c.local), c.selectAll(&c.remote)
		c.view.OnLocalRefresh, c.view.OnRemoteRefresh = c.refresh(&c.local), c.refresh(&c.remote)
		c.load(&c.local, c.local.dir, false)
		c.load(&c.remote, c.remote.dir, false)
	})
}

// Controller state and view state are owned by the UI thread. Workers only
// consume snapshots and publish results through this dispatcher.
func (c *fileTransferController) update(action func()) {
	if c.ctx.Err() != nil {
		return
	}
	desktopui.Update(c.window, func() {
		if c.ctx.Err() != nil {
			return
		}
		if action != nil {
			action()
		}
		c.publish()
	})
}

func (c *fileTransferController) publish() {
	v := &c.view
	v.LocalPath, v.RemotePath = c.local.dir, c.remote.dir
	v.Local, v.Remote = c.local.entries, c.remote.entries
	v.LocalSelected, v.RemoteSelected = c.local.selected, c.remote.selected
	v.OnLocalBack, v.OnRemoteBack = c.back(&c.local), c.back(&c.remote)
	v.OnLocalUp, v.OnRemoteUp = c.up(&c.local), c.up(&c.remote)
	if c.sessionLink {
		// The service resolves relative paths against the peer's home directory, so
		// label the empty path as the home directory and keep the real path behind
		// the label.
		v.RemotePathOptions = []desktopui.TransferPathOption{{Label: remoteTransferBreadcrumb(c.remote.dir), Path: c.remote.dir}}
		if c.busy {
			// One request/response connection: a listing started during a copy waits
			// behind it, so take remote navigation out of reach while a transfer runs.
			v.OnRemotePath, v.OnRemoteRefresh, v.OnRemoteUp, v.OnRemoteBack = nil, nil, nil, nil
		} else {
			v.OnRemotePath = c.navigate(&c.remote)
		}
	}
	v.OnSend, v.OnReceive, v.OnClearCompleted = nil, nil, nil
	if !c.busy && c.local.ready && c.remote.ready && !c.local.loading && !c.remote.loading {
		v.OnSend = func() { c.update(func() { c.transfer(true) }) }
		v.OnReceive = func() { c.update(func() { c.transfer(false) }) }
	}
	if !c.busy && slices.ContainsFunc(v.Tasks, func(task desktopui.TransferTask) bool { return task.Status == "已完成" }) {
		v.OnClearCompleted = func() {
			c.update(func() {
				if !c.busy {
					v.Tasks = slices.DeleteFunc(v.Tasks, func(task desktopui.TransferTask) bool { return task.Status == "已完成" })
				}
			})
		}
	}
	var messages []string
	for _, message := range []string{c.local.status, c.remote.status, c.status} {
		if message != "" {
			messages = append(messages, message)
		}
	}
	if c.sessionLink && c.busy {
		messages = append(messages, "传输中，远程目录暂不可切换")
	}
	v.Status = strings.Join(messages, " · ")
}

func (c *fileTransferController) navigate(p *fileTransferPane) func(string) {
	return func(dir string) { c.update(func() { c.load(p, dir, false) }) }
}

func (c *fileTransferController) refresh(p *fileTransferPane) func() {
	return func() { c.update(func() { c.load(p, p.dir, false) }) }
}

func (c *fileTransferController) back(p *fileTransferPane) func() {
	if len(p.history) == 0 || p.loading {
		return nil
	}
	return func() {
		c.update(func() {
			if n := len(p.history); n > 0 && !p.loading {
				c.load(p, p.history[n-1], true)
			}
		})
	}
}

func (c *fileTransferController) up(p *fileTransferPane) func() {
	if p.parent(p.dir) == p.dir || p.loading {
		return nil
	}
	return func() {
		c.update(func() {
			if dir := p.parent(p.dir); !p.loading && dir != p.dir {
				c.load(p, dir, false)
			}
		})
	}
}

func (c *fileTransferController) selectFile(p *fileTransferPane) func(int, bool) {
	return func(i int, checked bool) {
		c.update(func() {
			if p.loading || i < 0 || i >= len(p.entries) || p.entries[i].Dir {
				return
			}
			if checked {
				p.selected[i] = true
			} else {
				delete(p.selected, i)
			}
		})
	}
}

func (c *fileTransferController) selectAll(p *fileTransferPane) func(bool) {
	return func(checked bool) {
		c.update(func() {
			if p.loading {
				return
			}
			clear(p.selected)
			if checked {
				for i, row := range p.entries {
					if !row.Dir {
						p.selected[i] = true
					}
				}
			}
		})
	}
}

func (c *fileTransferController) load(p *fileTransferPane, dir string, back bool) {
	p.request++
	request := p.request
	p.loading, p.ready, p.status = true, false, "正在读取"+p.label+"目录…"
	list := p.list
	finish := func(entries []desktopui.TransferEntry, err error) {
		if p.request != request {
			return
		}
		p.loading = false
		if err != nil {
			p.status = fmt.Sprintf("读取%s目录：%v", p.label, err)
			return
		}
		if p.dir != dir {
			if back {
				p.history = p.history[:len(p.history)-1]
			} else if p.hasListing {
				p.history = append(p.history, p.dir)
			}
		}
		p.dir, p.entries, p.ready, p.status = dir, entries, true, ""
		p.hasListing = true
		p.selected = make(map[int]bool)
	}
	if c.demo {
		entries, err := list(dir)
		finish(entries, err)
		return
	}
	go func() {
		entries, err := list(dir)
		c.update(func() { finish(entries, err) })
	}()
}

func (c *fileTransferController) transfer(send bool) {
	if c.busy || !c.local.ready || !c.remote.ready || c.local.loading || c.remote.loading {
		return
	}
	source, dest := &c.remote, &c.local
	if send {
		source, dest = &c.local, &c.remote
	}
	var jobs []fileTransferJob
	start := len(c.view.Tasks)
	for i, entry := range source.entries {
		if entry.Dir || !source.selected[i] {
			continue
		}
		localFile := filepath.Join(c.local.dir, entry.Name)
		remoteFile := transferRemoteChild(c.remote.dir, entry.Name)
		from, to := remoteFile, localFile
		if send {
			from, to = localFile, remoteFile
		}
		jobs = append(jobs, fileTransferJob{entry, c.local.dir, c.remote.dir, send})
		c.view.Tasks = append(c.view.Tasks, desktopui.TransferTask{Name: entry.Name, Status: "等待中", Size: entry.Size, SendPath: from, ReceivePath: to})
	}
	if len(jobs) == 0 {
		return
	}
	clear(source.selected)
	c.busy, c.status = true, "正在传输…"
	dir := dest.dir
	failed := 0
	var lastErr error
	settle := func(i int, err error) {
		if err != nil {
			c.view.Tasks[start+i].Status = "失败：" + err.Error()
		} else {
			c.view.Tasks[start+i].Status = "已完成"
		}
	}
	finish := func() {
		c.busy = false
		c.status = fmt.Sprintf("传输完成：%d 成功，%d 失败", len(jobs)-failed, failed)
		if lastErr != nil {
			c.status += "（" + lastErr.Error() + "）"
		}
		if dest.dir == dir && !dest.loading {
			c.load(dest, dir, false)
		}
	}
	run := func(dispatch func(func())) {
		for i, job := range jobs {
			if c.ctx.Err() != nil {
				return
			}
			dispatch(func() { c.view.Tasks[start+i].Status = "传输中" })
			err := c.copyFile(job)
			if err != nil {
				failed++
				lastErr = err
			}
			dispatch(func() { settle(i, err) })
		}
		dispatch(finish)
	}
	if c.demo {
		run(func(action func()) { action() })
	} else {
		go run(c.update)
	}
}

func listLocalTransferFiles(dir string) ([]desktopui.TransferEntry, error) {
	rows, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]desktopui.TransferEntry, 0, len(rows))
	for _, row := range rows {
		info, err := row.Info()
		if err != nil || (!row.IsDir() && !info.Mode().IsRegular()) {
			continue
		}
		entries = append(entries, makeTransferEntry(row.Name(), row.IsDir(), uint64(info.Size()), info.ModTime()))
	}
	return entries, nil
}

func makeTransferEntry(name string, dir bool, size uint64, modified time.Time) desktopui.TransferEntry {
	entry := desktopui.TransferEntry{Name: name, Dir: dir, Modified: modified.Local().Format("2006-01-02 15:04")}
	if !dir {
		entry.Size = fmt.Sprintf("%d B", size)
		for i, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
			divisor := uint64(1) << (10 * (i + 1))
			if size < divisor {
				break
			}
			entry.Size = fmt.Sprintf("%.1f %s", float64(size)/float64(divisor), unit)
		}
	}
	return entry
}

func withFileTransferService(ctx context.Context, addr, password string, use func(*svc.Client) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	release, err := acquireSessionRole(false)
	if err != nil {
		return err
	}
	defer release()
	// Use the supplied endpoint and the exact password; admission is enforced by svc.Dial.
	client, err := svc.Dial(addr, password)
	if err != nil {
		return err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	return use(client)
}

func (job fileTransferJob) copyWith(client *svc.Client) error {
	name := job.entry.Name
	if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\:") {
		return fmt.Errorf("无效的文件名 %q", name)
	}
	localFile, remoteFile := filepath.Join(job.localDir, name), transferRemoteChild(job.remoteDir, name)
	// The service resumes based on size alone; don't append to or silently
	// accept a pre-existing destination that might be a different file.
	if job.send {
		if info, err := os.Lstat(localFile); err != nil {
			return err
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("不是普通文件：%s", localFile)
		}
		if _, exists, err := client.Stat(remoteFile); err != nil {
			return err
		} else if exists {
			return fmt.Errorf("远程文件已存在：%s", remoteFile)
		}
		_, err := client.Put(localFile, remoteFile)
		return err
	}
	if _, err := os.Lstat(localFile); err == nil {
		return fmt.Errorf("本地文件已存在：%s", localFile)
	} else if !os.IsNotExist(err) {
		return err
	}
	_, err := client.Get(remoteFile, localFile)
	return err
}

type demoTransferFiles map[string][]desktopui.TransferEntry

func transferRemoteChild(dir, name string) string {
	if strings.Contains(dir, "\\") {
		return strings.TrimRight(dir, "\\") + "\\" + name
	}
	return path.Join(dir, name)
}

// remoteTransferParent walks the service's relative paths: the empty path is the
// peer's home directory and is its own parent, so navigation stops there instead
// of climbing above it.
func remoteTransferParent(dir string) string {
	trimmed := strings.TrimRight(dir, "/\\")
	i := strings.LastIndexAny(trimmed, "/\\")
	if i < 0 {
		return ""
	}
	parent := strings.TrimRight(trimmed[:i], "/\\")
	if parent == "" || parent == "." || parent == ".." {
		return ""
	}
	return parent
}

// remoteTransferBreadcrumb labels a remote directory for the path selector: the
// root is the peer's home directory and children hang below it.
func remoteTransferBreadcrumb(dir string) string {
	parts := strings.FieldsFunc(dir, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return "远程主目录"
	}
	return "主目录 / " + strings.Join(parts, " / ")
}

func (files demoTransferFiles) list(dir string) ([]desktopui.TransferEntry, error) {
	entries, ok := files[dir]
	if !ok {
		return nil, fmt.Errorf("演示目录不存在：%s", dir)
	}
	return slices.Clone(entries), nil
}

func (files demoTransferFiles) add(dir string, entry desktopui.TransferEntry) error {
	for _, existing := range files[dir] {
		if existing.Name == entry.Name {
			return fmt.Errorf("演示目标已存在：%s", entry.Name)
		}
	}
	files[dir] = append(files[dir], entry)
	return nil
}

// fileTransferClient serialises the request/response exchanges one service
// channel can carry: the directory listing and the copy workers share a single
// client, and interleaving two requests would corrupt the stream.
type fileTransferClient struct {
	mu     sync.Mutex
	client *svc.Client
}

func (c *fileTransferClient) with(ctx context.Context, use func(*svc.Client) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return use(c.client)
}

// listRemoteTransferFiles lists one remote directory through a service channel.
// The service reports timestamps as Windows FILETIME ticks since 1601.
func listRemoteTransferFiles(ctx context.Context, withService func(context.Context, func(*svc.Client) error) error, dir string) ([]desktopui.TransferEntry, error) {
	var entries []desktopui.TransferEntry
	err := withService(ctx, func(client *svc.Client) error {
		rows, err := client.List(dir)
		for _, row := range rows {
			const ticksPerSecond = 10_000_000
			t := time.Unix(int64(row.Mtime/ticksPerSecond)-11_644_473_600, int64(row.Mtime%ticksPerSecond)*100)
			entries = append(entries, makeTransferEntry(row.Name, row.IsDir, row.Size, t))
		}
		return err
	})
	return entries, err
}

// openFileTransferClient opens the two-pane window on a service channel the
// session already admitted: the window never dials the LAN port or asks for a
// password again. Closing the window closes the client, which ends the link
// adapter behind it, and leaves the desktop session itself running. onClose
// lets the owner forget the window; it runs after the client is closed.
func openFileTransferClient(client *svc.Client, deviceName string, onClose func()) *mygo.Window {
	localDir, err := os.UserHomeDir()
	if err != nil {
		localDir = "."
	}
	// The service resolves relative paths against the peer's home directory, so
	// the empty path is the top of what the window can browse.
	const remoteDir = ""
	title := "文件传输 - " + deviceName
	c := &fileTransferController{
		title:       title,
		sessionLink: true,
		view: desktopui.FileTransfer{
			LocalName: "本机", RemoteName: deviceName,
			LocalPath: localDir, RemotePath: remoteDir,
			LocalPathOptions:  []desktopui.TransferPathOption{{Label: "本机起始目录", Path: localDir}},
			RemotePathOptions: []desktopui.TransferPathOption{{Label: "远程主目录", Path: remoteDir}},
			Status:            "正在加载目录…",
		},
		local:  fileTransferPane{label: "本地", dir: localDir, parent: filepath.Dir, list: listLocalTransferFiles},
		remote: fileTransferPane{label: "远程", dir: remoteDir, parent: remoteTransferParent},
	}
	service := &fileTransferClient{client: client}
	c.withService = service.with
	c.remote.list = func(dir string) ([]desktopui.TransferEntry, error) {
		return listRemoteTransferFiles(c.ctx, c.withService, dir)
	}
	c.copyFile = func(job fileTransferJob) error {
		return c.withService(c.ctx, job.copyWith)
	}
	c.closeService = func() {
		_ = client.Close()
		if onClose != nil {
			onClose()
		}
	}
	c.open()
	return c.window
}
