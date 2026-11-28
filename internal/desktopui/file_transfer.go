package desktopui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	// FileTransferTitleBarHeight matches the custom title bar in a hidden-chrome window.
	FileTransferTitleBarHeight = 40
	// FileTransferMinWidth and FileTransferMinHeight are the recommended minimum window dimensions in DIPs.
	FileTransferMinWidth  = 840
	FileTransferMinHeight = 520
)

// TransferEntry is a file or folder in one of the two directory listings.
type TransferEntry struct {
	Name     string
	Dir      bool
	Size     string
	Modified string
	Kind     string
}

// TransferTask contains the display fields for one transfer in either direction.
type TransferTask struct {
	Name, Status, Size, SendPath, ReceivePath string
}

// TransferPathOption is a caller-provided location in a path selector. Path is
// passed to the matching navigation callback unchanged.
type TransferPathOption struct {
	Label string
	Path  string
}

// FileTransfer presents a two-sided file browser and a transfer queue. Its zero
// value renders an empty window. The caller owns the paths, entries, selections
// and tasks, and publishes changes on the UI thread (for example via Window.Update).
// Event callbacks run on the UI thread and should return promptly; the view does
// not read directories or perform transfers. A nil action disables its control.
type FileTransfer struct {
	Window                                       WindowControls
	LocalName, RemoteName, LocalPath, RemotePath string
	LocalPathOptions, RemotePathOptions          []TransferPathOption
	Local, Remote                                []TransferEntry
	LocalSelected, RemoteSelected                map[int]bool
	Tasks                                        []TransferTask
	Status                                       string

	// Ready flags enable a direction for a transfer prepared externally. Otherwise
	// a file must be checked on the source side. A nil callback always disables it.
	SendReady, ReceiveReady bool

	// Path callbacks request navigation. The displayed path changes only when the
	// caller publishes it. Select callbacks report a listing index and checked state.
	OnLocalPath, OnRemotePath     func(string)
	OnLocalSelect, OnRemoteSelect func(int, bool)
	// Optional batch callbacks apply the state to files, not directories. If nil,
	// the per-row callback receives one notification for each changed file.
	OnLocalSelectAll, OnRemoteSelectAll                   func(bool)
	OnLocalBack, OnRemoteBack                             func()
	OnLocalUp, OnRemoteUp                                 func()
	OnLocalRefresh, OnRemoteRefresh                       func()
	OnNewFolderLocal, OnNewFolderRemote                   func()
	OnSend, OnReceive                                     func()
	OnPauseAll, OnStartAll, OnCancelAll, OnClearCompleted func()

	// OnClose handles the custom close button when set; otherwise it uses Window.Close.
	OnClose func()
}

// View builds the content for ui.View or a headless ui.Tester.
func (f *FileTransfer) View(c *ui.Context) {
	local := transferBrowser{
		heading: "本地设备", pathLabel: "本地路径", path: f.LocalPath, options: f.LocalPathOptions,
		entries: f.Local, selected: f.LocalSelected, onPath: f.OnLocalPath, onSelect: f.OnLocalSelect,
		onSelectAll: f.OnLocalSelectAll, onBack: f.OnLocalBack, onUp: f.OnLocalUp,
		onRefresh: f.OnLocalRefresh, onNewFolder: f.OnNewFolderLocal,
	}
	remote := transferBrowser{
		heading: "远程设备", pathLabel: "远程路径", path: f.RemotePath, options: f.RemotePathOptions,
		entries: f.Remote, selected: f.RemoteSelected, onPath: f.OnRemotePath, onSelect: f.OnRemoteSelect,
		onSelectAll: f.OnRemoteSelectAll, onBack: f.OnRemoteBack, onUp: f.OnRemoteUp,
		onRefresh: f.OnRemoteRefresh, onNewFolder: f.OnNewFolderRemote,
	}
	ui.Column(c).Fill().AlignItems(ui.Stretch).Background(colBG).Children(func() {
		f.transferTitleBar(c)
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(0, 24, 22, 24).Gap(16).AlignItems(ui.Stretch).Children(func() {
			f.transferOverview(c, local, remote)
			ui.Row(c).Grow(1).MinHeight(0).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
				local.view(c.Key("local"))
				remote.view(c.Key("remote"))
			})
			f.transferQueue(c)
		})
	})
}

func (f *FileTransfer) transferOverview(c *ui.Context, local, remote transferBrowser) {
	send, receive := f.OnSend, f.OnReceive
	if !f.SendReady && !local.hasSelection() {
		send = nil
	}
	if !f.ReceiveReady && !remote.hasSelection() {
		receive = nil
	}
	ui.Row(c).FillWidth().Height(52).Shrink(0).Gap(12).AlignItems(ui.Center).Children(func() {
		transferDeviceCard(c, local.heading, f.LocalName, false)
		transferButton(c, "从本地发送到远程", "发送 →", 32, true, send).Width(82)
		transferButton(c, "从远程发送到本地", "← 发送", 32, true, receive).Width(82)
		transferDeviceCard(c, remote.heading, f.RemoteName, true)
	})
}

func transferDeviceCard(c *ui.Context, heading, device string, remote bool) {
	align, tag, color := ui.Start, "本机", colSel
	if remote {
		align, tag, color = ui.End, "远端", ui.RGB(0xB3, 0xEB, 0xD8)
	}
	ui.Row(c).Grow(1).Basis(0).MinWidth(0).Height(52).Gap(10).AlignItems(ui.Center).Justify(align).Children(func() {
		badge := func() {
			ui.Text(c, tag).Label(heading).Tooltip(heading).Padding(2, 5).Radius(4).Background(color).
				FontSize(12).TextColor(colTxt2).NoWrap().Shrink(0)
		}
		if remote {
			badge()
		}
		ui.Text(c, transferValue(device)).FontSize(24).Bold().TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine()
		if !remote {
			badge()
		}
	})
}

func (f *FileTransfer) transferTitleBar(c *ui.Context) {
	ui.Row(c).FillWidth().Height(FileTransferTitleBarHeight).Shrink(0).AlignItems(ui.Stretch).Background(colWhite).
		BorderWidth(0, 0, 1, 0).BorderColor(colLine).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).PaddingX(16).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
			brandMark(c, 19)
			ui.Text(c, "文件传输").FontSize(14).Bold().TextColor(colTxt).NoWrap().PassThrough()
		})
		label, icon := "最大化", iconMax
		if f.Window.IsMaximized != nil && f.Window.IsMaximized() {
			label, icon = "还原", iconRestore
		}
		closeWindow := f.OnClose
		if closeWindow == nil {
			closeWindow = f.Window.Close
		}
		transferWindowButton(c, "最小化", iconMin, f.Window.Minimize, false)
		transferWindowButton(c, label, icon, f.Window.ToggleMaximize, false)
		transferWindowButton(c, "关闭", iconClose, closeWindow, true)
	})
}

func transferWindowButton(c *ui.Context, label string, icon *ui.SVG, action func(), closeButton bool) {
	button := ui.ButtonBase(c).Size(44, FileTransferTitleBarHeight).Shrink(0).Label(label).Tooltip(label).
		Disabled(action == nil).OnClick(action)
	fg := colTxt
	switch {
	case action == nil:
		fg = colTxt3
	case button.Hovered() && closeButton:
		button.Background(ui.RGB(0xE8, 0x11, 0x23))
		fg = colWhite
	case button.Hovered() || button.Focused():
		button.Background(colSel)
	}
	button.Children(func() { chromeIcon(c, icon, 14, fg) })
}

type transferBrowser struct {
	heading, pathLabel, path             string
	options                              []TransferPathOption
	entries                              []TransferEntry
	selected                             map[int]bool
	onPath                               func(string)
	onSelect                             func(int, bool)
	onSelectAll                          func(bool)
	onBack, onUp, onRefresh, onNewFolder func()
}

func (b transferBrowser) hasSelection() bool {
	for i, checked := range b.selected {
		if checked && i >= 0 && i < len(b.entries) && !b.entries[i].Dir {
			return true
		}
	}
	return false
}

func (b transferBrowser) view(c *ui.Context) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).
		Background(colWhite).Border(1, colLine).Radius(8).Children(func() {
		b.toolbar(c)
		transferTableRow(c, 28, colField).Children(func() {
			b.selectAll(c)
			transferCell(c, "名称", 3, colTxt2)
			transferCell(c, "修改时间", 2.5, colTxt2)
			transferCell(c, "类型", 1.25, colTxt2)
			transferCell(c, "大小", 1.25, colTxt2)
		})
		ui.Scroll(c.Key(b.path)).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if len(b.entries) == 0 {
				transferEmpty(c, "此目录为空")
			}
			for i, entry := range b.entries {
				b.entryRow(c.Key(entry.Name), i, entry)
			}
		})
	})
}

func (b transferBrowser) toolbar(c *ui.Context) {
	ui.Row(c).FillWidth().Height(46).Shrink(0).PaddingX(8).Gap(4).AlignItems(ui.Center).Children(func() {
		transferBrowseButton(c, b.heading+"：后退", iconArrow, b.onBack)
		transferBrowseButton(c, b.heading+"：上一级", iconChevronUp, b.onUp)
		transferBrowseButton(c, b.heading+"：刷新", iconRefresh, b.onRefresh)
		ui.Box(c).Size(1, 28).Shrink(0).Background(colLine).PassThrough()
		transferBrowseButton(c, b.heading+"：新建文件夹", iconFolder, b.onNewFolder)
		options, destinations := transferPathChoices(b.path, b.options)
		selected := options[0]
		control := ui.Select(c.Key(b.path), &selected, options).Grow(1).Basis(0).MinWidth(0).Label("选择" + b.pathLabel).
			Disabled(b.onPath == nil || len(options) < 2)
		if b.onPath != nil {
			control.OnChange(func() {
				if dest, ok := destinations[selected]; ok && dest != b.path {
					b.onPath(dest)
				}
			})
		}
	})
}

func transferBrowseButton(c *ui.Context, label string, icon *ui.SVG, onClick func()) {
	button := ui.ButtonBase(c).Size(30, 32).Shrink(0).Radius(4).Label(label).Tooltip(label).
		Disabled(onClick == nil).OnClick(onClick)
	color := colTxt2
	if onClick == nil {
		color = colTxt3
	} else if button.Hovered() || button.Focused() {
		button.Background(colBluePale)
	}
	button.Children(func() { chromeIcon(c, icon, 16, color) })
}

func (b transferBrowser) selectAll(c *ui.Context) {
	files, checked := 0, 0
	for i, entry := range b.entries {
		if !entry.Dir {
			files++
			if b.selected[i] {
				checked++
			}
		}
	}
	all := files > 0 && files == checked
	label := b.heading + "：全选文件"
	ui.Checkbox(c, &all, "").Width(18).Shrink(0).Label(label).Tooltip(label).
		Disabled(files == 0 || (b.onSelect == nil && b.onSelectAll == nil)).OnChange(func() {
		if b.onSelectAll != nil {
			b.onSelectAll(all)
			return
		}
		if b.onSelect != nil {
			for i, entry := range b.entries {
				if !entry.Dir && b.selected[i] != all {
					b.onSelect(i, all)
				}
			}
		}
	})
}

func (b transferBrowser) entryRow(c *ui.Context, i int, entry TransferEntry) {
	checked := !entry.Dir && b.selected[i]
	bg := colWhite
	if checked {
		bg = colBluePale
	}
	transferTableRow(c, 30, bg).Children(func() {
		if entry.Dir {
			ui.Box(c).Width(18).Shrink(0)
		} else {
			check := ui.Checkbox(c, &checked, "").Width(18).Shrink(0).Label(b.heading + "：选择 " + entry.Name).
				Disabled(b.onSelect == nil)
			if b.onSelect != nil {
				check.OnChange(func() { b.onSelect(i, checked) })
			}
		}
		if entry.Dir && b.onPath != nil {
			button := ui.ButtonBase(c).Grow(3).Basis(0).MinWidth(0).Height(28).Justify(ui.Start).
				Label(b.heading + "：打开 " + entry.Name).Tooltip(entry.Name).
				OnClick(func() { b.onPath(transferChildPath(b.path, entry.Name)) })
			button.Children(func() {
				ui.Text(c, entry.Name).FontSize(12).TextColor(colBlueD).MinWidth(0).SingleLine().PassThrough()
			})
		} else {
			transferCell(c, entry.Name, 3, colTxt)
		}
		kind := entry.Kind
		if kind == "" {
			kind = "文件"
			if entry.Dir {
				kind = "文件夹"
			}
		}
		transferCell(c, transferValue(entry.Modified), 2.5, colTxt2)
		transferCell(c, kind, 1.25, colTxt2)
		transferCell(c, transferValue(entry.Size), 1.25, colTxt2)
	})
}

func (f *FileTransfer) transferQueue(c *ui.Context) {
	ui.Column(c).FillWidth().Height(170).Shrink(0).AlignItems(ui.Stretch).Background(colWhite).
		Radius(8).Border(1, colLine).Children(func() {
		ui.Row(c).FillWidth().Height(40).Shrink(0).PaddingX(10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "传输列表").Grow(1).Basis(0).MinWidth(0).FontSize(13).Bold().TextColor(colTxt).SingleLine()
			transferButton(c, "全部暂停", "全部暂停", 26, false, f.OnPauseAll)
			transferButton(c, "全部开始", "全部开始", 26, false, f.OnStartAll)
			transferButton(c, "全部取消", "全部取消", 26, false, f.OnCancelAll)
			transferButton(c, "清除已完成", "清除已完成", 26, false, f.OnClearCompleted)
		})
		transferTableRow(c, 27, colField).Children(func() {
			transferTaskCells(c, TransferTask{
				Name: "文件名", Status: "状态", Size: "大小", SendPath: "发送路径", ReceivePath: "接收路径",
			}, "操作", colTxt2)
		})
		ui.Scroll(c.Key("tasks")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if len(f.Tasks) == 0 {
				transferEmpty(c, "暂无传输任务")
			}
			for _, task := range f.Tasks {
				transferTableRow(c, 28, colWhite).Children(func() { transferTaskCells(c, task, "—", colTxt) })
			}
		})
		ui.Row(c).FillWidth().Height(28).Shrink(0).PaddingX(10).AlignItems(ui.Center).
			BorderWidth(1, 0, 0, 0).BorderColor(colLine).Children(func() {
			status := f.Status
			if status == "" {
				status = "就绪"
			}
			ui.Text(c, status).Grow(1).Basis(0).MinWidth(0).FontSize(11).TextColor(colTxt2).SingleLine().Tooltip(status)
		})
	})
}

func transferButton(c *ui.Context, label, caption string, height float32, primary bool, onClick func()) ui.Element {
	button := ui.ButtonBase(c).Height(height).Shrink(0).PaddingX(9).Radius(5).Label(label).
		Disabled(onClick == nil).OnClick(onClick)
	bg, fg := colWhite, colTxt
	switch {
	case onClick == nil:
		bg, fg = colField, colTxt2
	case primary:
		bg, fg = colBlueD, colWhite
		if button.Hovered() {
			bg = colBlue
		}
	case button.Hovered():
		bg = colBluePale
	}
	button.Background(bg)
	if !primary || onClick == nil {
		button.Border(1, colLine)
	}
	return button.Children(func() {
		ui.Text(c, caption).FontSize(12).TextColor(fg).NoWrap().PassThrough()
	})
}

func transferTableRow(c *ui.Context, h float32, bg ui.Color) ui.Element {
	return ui.Row(c).FillWidth().Height(h).Shrink(0).PaddingX(10).Gap(6).AlignItems(ui.Center).Background(bg)
}

func transferCell(c *ui.Context, text string, weight float32, fg ui.Color) {
	ui.Text(c, text).Grow(weight).Basis(0).MinWidth(0).FontSize(12).TextColor(fg).SingleLine().Tooltip(text)
}

func transferTaskCells(c *ui.Context, task TransferTask, operation string, fg ui.Color) {
	transferCell(c, transferValue(task.Name), 2, fg)
	transferCell(c, transferValue(task.Status), 1.2, fg)
	transferCell(c, transferValue(task.Size), 1, fg)
	transferCell(c, transferValue(task.SendPath), 3, fg)
	transferCell(c, transferValue(task.ReceivePath), 3, fg)
	transferCell(c, operation, 1, fg)
}

func transferEmpty(c *ui.Context, label string) {
	ui.Row(c).FillWidth().Height(34).Center().Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(colTxt2).SingleLine()
	})
}

func transferValue(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

func transferPathChoices(current string, supplied []TransferPathOption) ([]string, map[string]string) {
	var labels []string
	destinations := make(map[string]string)
	seen := make(map[string]bool)
	add := func(label, path string) {
		if seen[path] {
			return
		}
		if label == "" {
			label = path
		}
		if label == "" {
			label = "请选择目录"
		}
		if _, exists := destinations[label]; exists {
			label += " (" + transferValue(path) + ")"
			for _, exists = destinations[label]; exists; _, exists = destinations[label] {
				label += "·"
			}
		}
		seen[path] = true
		destinations[label] = path
		labels = append(labels, label)
	}
	currentLabel := current
	for _, option := range supplied {
		if option.Path == current && option.Label != "" {
			currentLabel = option.Label
			break
		}
	}
	add(currentLabel, current)
	for _, option := range supplied {
		add(option.Label, option.Path)
	}
	for parent := transferParentPath(current); parent != ""; parent = transferParentPath(parent) {
		add(parent, parent)
	}
	return labels, destinations
}

// Paths belong to either endpoint and need not use the UI host's OS syntax.
func transferPathSyntax(p string) (separators string, root int) {
	const windows = "/\\"
	if len(p) >= 2 && p[1] == ':' && ('A' <= p[0] && p[0] <= 'Z' || 'a' <= p[0] && p[0] <= 'z') {
		if len(p) > 2 && strings.ContainsRune(windows, rune(p[2])) {
			return windows, 3
		}
		return windows, 2
	}
	if strings.HasPrefix(p, "\\\\") || strings.HasPrefix(p, "//") {
		if hostEnd := strings.IndexAny(p[2:], windows); hostEnd >= 0 {
			shareStart := hostEnd + 3
			if shareEnd := strings.IndexAny(p[shareStart:], windows); shareEnd >= 0 {
				return windows, shareStart + shareEnd
			}
		}
		return windows, len(p)
	}
	if strings.HasPrefix(p, "/") {
		return "/", 1
	}
	if strings.HasPrefix(p, "\\") {
		return windows, 1
	}
	if strings.Contains(p, "\\") {
		return windows, 0
	}
	return "/", 0
}

func transferParentPath(p string) string {
	if p == "." || p == ".." {
		return ""
	}
	seps, root := transferPathSyntax(p)
	rest := strings.TrimRight(p[root:], seps)
	if rest == "" {
		return ""
	}
	if i := strings.LastIndexAny(rest, seps); i >= 0 {
		return p[:root] + strings.TrimRight(rest[:i], seps)
	}
	if root != 0 {
		return p[:root]
	}
	return "."
}

func transferChildPath(p, name string) string {
	if p == "" {
		return name
	}
	seps, root := transferPathSyntax(p)
	if strings.ContainsRune(seps, rune(p[len(p)-1])) || root == 2 && len(p) == 2 && p[1] == ':' {
		return p + name
	}
	if i := strings.LastIndexAny(p, seps); i >= 0 {
		return p + p[i:i+1] + name
	}
	return p + seps[len(seps)-1:] + name
}
