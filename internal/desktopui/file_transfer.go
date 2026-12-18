package desktopui

import (
	"strings"

	s "github.com/egoist/mygo/style"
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
func (f *FileTransfer) View() {
	mount()
	ui.Dynamic(func() { revision(); f.content() })
}

func (f *FileTransfer) content() {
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
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch), s.Background(colBG)).Children(func() {
		f.transferTitleBar()
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 24, 22, 24), s.Gap(16), s.Align(s.Stretch)).Children(func() {
			f.transferOverview(local, remote)
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				local.view()
				remote.view()
			})
			f.transferQueue()
		})
	})
}

func (f *FileTransfer) transferOverview(local, remote transferBrowser) {
	send, receive := f.OnSend, f.OnReceive
	if !f.SendReady && !local.hasSelection() {
		send = nil
	}
	if !f.ReceiveReady && !remote.hasSelection() {
		receive = nil
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(52), s.NoShrink(true), s.Gap(12), s.Align(s.Center)).Children(func() {
		transferDeviceCard(local.heading, f.LocalName, false)
		transferButton("从本地发送到远程", "发送 →", 32, true, send).Style(s.Width(82))
		transferButton("从远程发送到本地", "← 发送", 32, true, receive).Style(s.Width(82))
		transferDeviceCard(remote.heading, f.RemoteName, true)
	})
}

func transferDeviceCard(heading, device string, remote bool) {
	align, tag, color := s.Start, "本机", colSel
	if remote {
		align, tag, color = s.End, "远端", s.RGB(0xB3, 0xEB, 0xD8)
	}
	ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(52), s.Gap(10), s.Align(s.Center), s.Justify(align)).Children(func() {
		badge := func() {
			ui.Text(tag).Label(heading).Tooltip(heading).Style(s.Padding(2, 5), s.Radius(4), s.Background(color), s.FontSize(12), s.TextColor(colTxt2), s.NoWrap(true), s.NoShrink(true))
		}
		if remote {
			badge()
		}
		ui.Text(transferValue(device)).Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
		if !remote {
			badge()
		}
	})
}

func (f *FileTransfer) transferTitleBar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(FileTransferTitleBarHeight), s.NoShrink(true), s.Align(s.Stretch), s.Background(colWhite), s.BorderColor(colLine), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 16, 0, 16), s.Gap(8), s.Align(s.Center)).DragWindow().Children(func() {
			brandMark(19)
			ui.Text("文件传输").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(colTxt), s.NoWrap(true)).PassThrough(true)
		})
		label, icon := "最大化", iconMax
		if f.Window.IsMaximized != nil && f.Window.IsMaximized() {
			label, icon = "还原", iconRestore
		}
		closeWindow := f.OnClose
		if closeWindow == nil {
			closeWindow = f.Window.Close
		}
		transferWindowButton("最小化", iconMin, f.Window.Minimize, false)
		transferWindowButton(label, icon, f.Window.ToggleMaximize, false)
		transferWindowButton("关闭", iconClose, closeWindow, true)
	})
}

func transferWindowButton(label string, icon *ui.SVG, action func(), closeButton bool) {
	button := ui.ButtonBase().Style(s.Width(44), s.Height(FileTransferTitleBarHeight), s.NoShrink(true)).Label(label).Tooltip(label).
		Disabled(action == nil).OnClick(action)
	fg := colTxt
	switch {
	case action == nil:
		fg = colTxt3
	case closeButton:
		button.Style(s.Hover(s.Background(s.RGB(0xE8, 0x11, 0x23))))
	default:
		button.Style(s.Hover(s.Background(colSel)), s.Focused(s.Background(colSel)))
	}
	button.Children(func() { chromeIcon(icon, 14, fg) })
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

func (b transferBrowser) view() {
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.Radius(8)).Children(func() {
		b.toolbar()
		transferTableRow(28, colField).Children(func() {
			b.selectAll()
			transferCell("名称", 3, colTxt2)
			transferCell("修改时间", 2.5, colTxt2)
			transferCell("类型", 1.25, colTxt2)
			transferCell("大小", 1.25, colTxt2)
		})
		ui.ScrollView().Key(b.path).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			if len(b.entries) == 0 {
				transferEmpty("此目录为空")
			}
			for i, entry := range b.entries {
				b.entryRow(i, entry)
			}
		})
	})
}

func (b transferBrowser) toolbar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(46), s.NoShrink(true), s.Padding(0, 8, 0, 8), s.Gap(4), s.Align(s.Center)).Children(func() {
		transferBrowseButton(b.heading+"：后退", iconArrow, b.onBack)
		transferBrowseButton(b.heading+"：上一级", iconChevronUp, b.onUp)
		transferBrowseButton(b.heading+"：刷新", iconRefresh, b.onRefresh)
		ui.Box().Style(s.Width(1), s.Height(28), s.NoShrink(true), s.Background(colLine)).PassThrough(true)
		transferBrowseButton(b.heading+"：新建文件夹", iconFolder, b.onNewFolder)
		options, destinations := transferPathChoices(b.path, b.options)
		selected := ui.NewSignal(options[0])
		control := ui.Select(selected, options).Key(b.path).Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Label("选择" + b.pathLabel).
			Disabled(b.onPath == nil || len(options) < 2)
		if b.onPath != nil {
			control.OnChange(func() {
				if dest, ok := destinations[selected.Peek()]; ok && dest != b.path {
					b.onPath(dest)
					Refresh()
				}
			})
		}
	})
}

func transferBrowseButton(label string, icon *ui.SVG, onClick func()) {
	button := ui.ButtonBase().Style(s.Width(30), s.Height(32), s.NoShrink(true), s.Radius(4)).Label(label).Tooltip(label).
		Disabled(onClick == nil).OnClick(onClick)
	color := colTxt2
	if onClick == nil {
		color = colTxt3
	} else {
		button.Style(s.Hover(s.Background(colBluePale)), s.Focused(s.Background(colBluePale)))
	}
	button.Children(func() { chromeIcon(icon, 16, color) })
}

func (b transferBrowser) selectAll() {
	files, checked := 0, 0
	for i, entry := range b.entries {
		if !entry.Dir {
			files++
			if b.selected[i] {
				checked++
			}
		}
	}
	allSelected := ui.NewSignal(files > 0 && files == checked)
	label := b.heading + "：全选文件"
	ui.Checkbox(allSelected, "").Style(s.Width(18), s.NoShrink(true)).Label(label).Tooltip(label).
		Disabled(files == 0 || (b.onSelect == nil && b.onSelectAll == nil)).OnChange(func() {
		all := allSelected.Peek()
		defer Refresh()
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

func (b transferBrowser) entryRow(i int, entry TransferEntry) {
	checked := !entry.Dir && b.selected[i]
	bg := colWhite
	if checked {
		bg = colBluePale
	}
	transferTableRow(30, bg).Children(func() {
		if entry.Dir {
			ui.Box().Style(s.Width(18), s.NoShrink(true))
		} else {
			choice := ui.NewSignal(checked)
			check := ui.Checkbox(choice, "").Style(s.Width(18), s.NoShrink(true)).Label(b.heading + "：选择 " + entry.Name).
				Disabled(b.onSelect == nil)
			if b.onSelect != nil {
				check.OnChange(func() { b.onSelect(i, choice.Peek()); Refresh() })
			}
		}
		if entry.Dir && b.onPath != nil {
			button := ui.ButtonBase().Style(s.Grow(3), s.Basis(0), s.MinWidth(0), s.Height(28), s.Justify(s.Start)).
				Label(b.heading + "：打开 " + entry.Name).Tooltip(entry.Name).
				OnClick(func() { b.onPath(transferChildPath(b.path, entry.Name)) })
			button.Children(func() {
				ui.Text(entry.Name).Style(s.FontSize(12), s.TextColor(colBlueD), s.MinWidth(0), s.SingleLine(true)).PassThrough(true)
			})
		} else {
			transferCell(entry.Name, 3, colTxt)
		}
		kind := entry.Kind
		if kind == "" {
			kind = "文件"
			if entry.Dir {
				kind = "文件夹"
			}
		}
		transferCell(transferValue(entry.Modified), 2.5, colTxt2)
		transferCell(kind, 1.25, colTxt2)
		transferCell(transferValue(entry.Size), 1.25, colTxt2)
	})
}

func (f *FileTransfer) transferQueue() {
	ui.Column().Style(s.Width(s.Fill), s.Height(170), s.NoShrink(true), s.Align(s.Stretch), s.Background(colWhite), s.Radius(8), s.BorderWidth(1), s.BorderColor(colLine)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Padding(0, 10, 0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text("传输列表").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt), s.SingleLine(true))
			transferButton("全部暂停", "全部暂停", 26, false, f.OnPauseAll)
			transferButton("全部开始", "全部开始", 26, false, f.OnStartAll)
			transferButton("全部取消", "全部取消", 26, false, f.OnCancelAll)
			transferButton("清除已完成", "清除已完成", 26, false, f.OnClearCompleted)
		})
		transferTableRow(27, colField).Children(func() {
			transferTaskCells(TransferTask{
				Name: "文件名", Status: "状态", Size: "大小", SendPath: "发送路径", ReceivePath: "接收路径",
			}, "操作", colTxt2)
		})
		ui.ScrollView().Key("tasks").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			if len(f.Tasks) == 0 {
				transferEmpty("暂无传输任务")
			}
			for _, task := range f.Tasks {
				transferTableRow(28, colWhite).Children(func() { transferTaskCells(task, "—", colTxt) })
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 10, 0, 10), s.Align(s.Center), s.BorderColor(colLine), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			status := f.Status
			if status == "" {
				status = "就绪"
			}
			ui.Text(status).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(11), s.TextColor(colTxt2), s.SingleLine(true)).Tooltip(status)
		})
	})
}

func transferButton(label, caption string, height float32, primary bool, onClick func()) ui.Element {
	button := ui.ButtonBase().Style(s.Height(height), s.NoShrink(true), s.Padding(0, 9, 0, 9), s.Radius(5)).Label(label).
		Disabled(onClick == nil).OnClick(onClick)
	bg, fg := colWhite, colTxt
	switch {
	case onClick == nil:
		bg, fg = colField, colTxt2
	case primary:
		bg, fg = colBlueD, colWhite
		button.Style(s.Hover(s.Background(colBlue)))
	default:
		button.Style(s.Hover(s.Background(colBluePale)))
	}
	button.Style(s.Background(bg))
	if !primary || onClick == nil {
		button.Style(s.BorderWidth(1), s.BorderColor(colLine))
	}
	return button.Children(func() {
		ui.Text(caption).Style(s.FontSize(12), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
	})
}

func transferTableRow(h float32, bg s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Height(h), s.NoShrink(true), s.Padding(0, 10, 0, 10), s.Gap(6), s.Align(s.Center), s.Background(bg))
}

func transferCell(text string, weight float32, fg s.Color) {
	ui.Text(text).Style(s.Grow(weight), s.Basis(0), s.MinWidth(0), s.FontSize(12), s.TextColor(fg), s.SingleLine(true)).Tooltip(text)
}

func transferTaskCells(task TransferTask, operation string, fg s.Color) {
	transferCell(transferValue(task.Name), 2, fg)
	transferCell(transferValue(task.Status), 1.2, fg)
	transferCell(transferValue(task.Size), 1, fg)
	transferCell(transferValue(task.SendPath), 3, fg)
	transferCell(transferValue(task.ReceivePath), 3, fg)
	transferCell(operation, 1, fg)
}

func transferEmpty(label string) {
	ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true))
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
