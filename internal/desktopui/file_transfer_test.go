package desktopui

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
)

func sampleFileTransfer() *FileTransfer {
	return &FileTransfer{
		LocalName: "Workstation", RemoteName: "Lab-PC",
		LocalPath: "C:\\Work", RemotePath: "/srv/share",
		Local: []TransferEntry{
			{Name: "资料", Dir: true},
			{Name: "report.txt", Size: "12 KB", Modified: "2026-11-22 10:00", Kind: "文本文档"},
		},
		Remote: []TransferEntry{{Name: "archive.zip", Size: "48 KB"}},
		Tasks: []TransferTask{{
			Name: "queued.txt", Status: "等待传输", Size: "2 KB",
			SendPath: "C:\\Work\\queued.txt", ReceivePath: "/srv/share/queued.txt",
		}},
		Status: "已连接",
	}
}

func TestFileTransferLayout(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{{"reference", 960, 616}, {"minimum", FileTransferMinWidth, FileTransferMinHeight}} {
		t.Run(tc.name, func(t *testing.T) {
			f := sampleFileTransfer()
			w := newTestWindow(t, f.View, tc.w, tc.h)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := w.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(tc.w)+1 || r.Y+r.H > float32(tc.h)+1 {
					t.Fatalf("%q missing or outside window: %+v, present=%t; texts=%q", label, r, ok, w.Texts())
				}
				return r
			}
			for _, label := range []string{
				"文件传输", "本地设备", "远程设备", "Workstation", "Lab-PC", "发送 →", "← 发送",
				"选择本地路径", "选择远程路径", "C:\\Work", "/srv/share", "名称", "修改时间", "类型", "大小",
				"report.txt", "archive.zip", "12 KB", "2026-11-22 10:00",
				"传输列表", "文件名", "状态", "发送路径", "接收路径", "操作", "—",
				"全部暂停", "全部开始", "全部取消", "清除已完成", "已连接",
				"queued.txt", "等待传输", "C:\\Work\\queued.txt", "/srv/share/queued.txt",
			} {
				find(label)
			}
			local, remote := find("选择本地路径"), find("选择远程路径")
			send, receive := find("从本地发送到远程"), find("从远程发送到本地")
			if !(local.X < send.X && send.X < receive.X && receive.X < remote.X && send.Y < local.Y && receive.Y < remote.Y) {
				t.Fatalf("direction controls should sit between device headers and above the path row: local=%+v send=%+v receive=%+v remote=%+v", local, send, receive, remote)
			}
			queue, clear := find("传输列表"), find("清除已完成")
			if clear.X <= queue.X || clear.Y >= queue.Y+queue.H || queue.Y >= clear.Y+clear.H {
				t.Fatalf("queue actions should share the heading row: title=%+v clear=%+v", queue, clear)
			}
		})
	}
}

func TestFileTransferSelectionAndDirection(t *testing.T) {
	f := sampleFileTransfer()
	f.Local = append(f.Local, TransferEntry{Name: "notes.txt"})
	f.LocalSelected = map[int]bool{0: true, 99: true} // A folder and a stale index are not transferable.
	f.RemoteSelected = make(map[int]bool)
	var selected []int
	f.OnLocalSelect = func(i int, checked bool) {
		selected = append(selected, i)
		f.LocalSelected[i] = checked
	}
	f.OnRemoteSelect = func(i int, checked bool) { f.RemoteSelected[i] = checked }
	var sent, received int
	f.OnSend, f.OnReceive = func() { sent++ }, func() { received++ }
	w := newTestWindow(t, f.View, 960, 616)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, w.Texts())
		}
	}
	const send, receive = "从本地发送到远程", "从远程发送到本地"
	_ = w.Click(send)
	_ = w.Click(receive)
	if sent != 0 || received != 0 {
		t.Fatalf("transfer fired without files: sent=%d received=%d", sent, received)
	}
	click("本地设备：全选文件")
	if !reflect.DeepEqual(selected, []int{1, 2}) || !f.LocalSelected[1] || !f.LocalSelected[2] {
		t.Fatalf("select all affected indices %v; selection=%v", selected, f.LocalSelected)
	}
	click(send)
	_ = w.Click(receive)
	click("远程设备：选择 archive.zip")
	click(receive)
	click("本地设备：全选文件")
	_ = w.Click(send)
	if !reflect.DeepEqual(selected, []int{1, 2, 1, 2}) || f.LocalSelected[1] || f.LocalSelected[2] || sent != 1 || received != 1 {
		t.Fatalf("unexpected selection/transfer result: indices=%v selection=%v sent=%d received=%d", selected, f.LocalSelected, sent, received)
	}
}

func TestFileTransferNavigationAndActions(t *testing.T) {
	f := sampleFileTransfer()
	f.LocalPathOptions = []TransferPathOption{{Label: "此电脑", Path: ""}, {Label: "下载目录", Path: "D:\\Downloads"}}
	f.RemotePathOptions = []TransferPathOption{{Label: "远程备份", Path: "/backup"}}
	var calls []string
	mark := func(s string) func() { return func() { calls = append(calls, s) } }
	f.OnLocalPath = func(p string) { calls = append(calls, "local:"+p) }
	f.OnRemotePath = func(p string) { calls = append(calls, "remote:"+p) }
	f.OnLocalBack, f.OnRemoteBack = mark("local back"), mark("remote back")
	f.OnRemoteUp, f.OnLocalRefresh, f.OnNewFolderRemote = mark("up"), mark("refresh"), mark("mkdir")
	f.OnPauseAll, f.OnStartAll, f.OnCancelAll, f.OnClearCompleted = mark("pause"), mark("start"), mark("cancel"), mark("clear")
	f.Window.Close, f.OnClose = mark("native close"), mark("close")
	f.SendReady, f.OnSend = true, mark("send prepared")
	w := newTestWindow(t, f.View, 960, 616)
	for _, label := range []string{
		"选择本地路径", "下载目录", "选择本地路径", "此电脑", "选择远程路径", "远程备份",
		"本地设备：打开 资料", "本地设备：后退", "远程设备：后退", "远程设备：上一级",
		"本地设备：刷新", "远程设备：新建文件夹", "从本地发送到远程",
		"全部暂停", "全部开始", "全部取消", "清除已完成", "关闭",
	} {
		if err := w.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, w.Texts())
		}
	}
	want := []string{
		"local:D:\\Downloads", "local:", "remote:/backup", "local:C:\\Work\\资料", "local back", "remote back", "up",
		"refresh", "mkdir", "send prepared", "pause", "start", "cancel", "clear", "close",
	}
	if !reflect.DeepEqual(calls, want) || f.LocalPath != "C:\\Work" || f.RemotePath != "/srv/share" {
		t.Fatalf("calls=%q, want %q; displayed paths=%q, %q", calls, want, f.LocalPath, f.RemotePath)
	}
}

func TestFileTransferEmpty(t *testing.T) {
	w := newTestWindow(t, new(FileTransfer).View, FileTransferMinWidth, FileTransferMinHeight)
	for _, label := range []string{"此目录为空", "请选择目录", "暂无传输任务", "就绪"} {
		if _, ok := w.Find(label); !ok {
			t.Errorf("missing %q, texts=%q", label, w.Texts())
		}
	}
}
