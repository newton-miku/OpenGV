package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAnnouncementInboxReadEditAndExpiry(t *testing.T) {
	now := time.Now()
	a := &App{}
	a.Inbox.Items = []AnnouncementItem{
		{ID: "fixture", Version: 1, Title: "维护公告", Body: "<b>纯文本</b>", PublishedAt: now, Deadline: now.Add(time.Hour)},
		{ID: "expired", Version: 1, Title: "过期公告", PublishedAt: now, Deadline: now.Add(-time.Hour)},
	}
	refreshes, reads := 0, 0
	a.Inbox.OnRefresh = func() { refreshes++ }
	a.Inbox.OnRead = func(id string, version uint64) {
		reads++
		if id != "fixture" || version != uint64(reads) {
			t.Fatalf("unexpected opened version: %q, %d", id, version)
		}
		a.Inbox.Read = map[string]uint64{id: version}
	}
	w := ui.NewTester(a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("消息中心")
	if refreshes != 1 || reads != 0 || !w.HasText("公告 · 1 条未读") || w.HasText("过期公告") {
		t.Fatal("opening the bell read an item or displayed an expired entry")
	}
	click("维护公告")
	if reads != 1 || !w.HasText("<b>纯文本</b>") {
		t.Fatal("opening a detail did not mark its plain-text version")
	}
	click("返回列表")
	if !w.HasText("公告 · 0 条未读") {
		t.Fatal("read badge did not clear")
	}
	click("维护公告")
	if reads != 1 {
		t.Fatal("a read version wrote a second receipt")
	}
	a.Inbox.Items[0].Version = 2
	a.Inbox.Items[0].Body = "更新后的内容"
	w.Frame()
	if w.HasText("<b>纯文本</b>") || !w.HasText("公告 · 1 条未读") {
		t.Fatal("an edited announcement did not return to the unread list")
	}
	click("维护公告")
	if reads != 2 || !w.HasText("更新后的内容") {
		t.Fatal("updated detail was not read independently")
	}
	a.Inbox.Items[0].Deadline = now.Add(-time.Second)
	w.Frame()
	if !w.HasText("暂无公告") || w.HasText("更新后的内容") {
		t.Fatal("local expiry did not remove the open detail")
	}
}
