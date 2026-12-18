package desktopui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// testWindow retains the context of a single headless window. Frame alone
// advances time and paint, so input tests still exercise the view's handlers.
type testWindow struct {
	*ui.Tester
	ctx *ui.Context
}

func newTestWindow(t *testing.T, view func(), width, height int) *testWindow {
	t.Helper()
	w := &testWindow{}
	w.Tester = ui.NewTester(func() {
		w.ctx = ui.Current()
		mount()
		view()
	}, float32(width), float32(height))
	t.Cleanup(w.Close)
	return w
}

// A fragment normally runs inside its parent's reactive scope.
func newTestFragment(t *testing.T, view func(), width, height int) *testWindow {
	t.Helper()
	return newTestWindow(t, func() {
		ui.Dynamic(func() {
			revision()
			view()
		})
	}, width, height)
}

// refresh publishes a direct controller model change in the owning window.
func (w *testWindow) refresh() {
	w.ctx.Post(Refresh)
	w.Frame()
}

// Keep two windows alive to catch a Refresh accidentally sent to the last
// context mounted. A controller refresh must leave the editing position intact.
func TestRetainedWindowRefreshKeepsSelection(t *testing.T) {
	const partner, status = "伙伴的设备ID", "正在请求连接"
	a := &App{Nav: navRemote}
	w := newTestWindow(t, a.View, 920, 680)
	other := newTestFragment(t, func() { ui.Text(a.Account.Desktop.Outgoing) }, 400, 180)
	// The partner field shares its label with its caption.
	w.ClickAt(qualityNode(t, w, ui.RoleTextField, partner).Bounds.Center())
	w.Type("123456789")
	w.Key(0, ui.KeyLeft)
	w.Key(ui.Shift, ui.KeyLeft)
	a.Account.Desktop.Outgoing = status
	other.Frame()
	w.Frame()
	if other.HasText(status) || w.HasText(status) || a.RemotePartnerID != "123456789" {
		t.Fatal("paint published model changes or input failed to reach the model")
	}
	w.refresh()
	other.Frame()
	if !w.HasText(status) || other.HasText(status) || !w.Focused(partner) {
		t.Fatal("controller update changed another window or dropped focus")
	}
	w.Type("0")
	if a.RemotePartnerID != "123456709" {
		t.Fatalf("selection lost across controller refresh, got %q", a.RemotePartnerID)
	}
	a.RemotePartnerID = "987654321"
	w.refresh()
	if n := qualityNode(t, w, ui.RoleTextField, partner); n.Value != a.RemotePartnerID || !n.Focused {
		t.Fatalf("controller edit did not reach the focused field: %+v", n)
	}
	other.refresh()
	if !other.HasText(status) {
		t.Fatal("second window did not refresh")
	}
}

// Tester.Menu and ChooseMenuItem only operate on system menus in MyGo 1.
// OpenGV uses popovers, so use the actual accessible rows and hit targets.
func (w *testWindow) menuRows(depth int) []ui.AccessInfo {
	var rows []ui.AccessInfo
	level := -1
	for _, n := range w.AccessAll() {
		switch n.Role {
		case ui.RoleMenu:
			level++
		case ui.RoleMenuItem, ui.RoleMenuItemCheckBox, ui.RoleMenuItemRadio, ui.RoleSeparator:
			if level == depth {
				rows = append(rows, n)
			}
		}
	}
	return rows
}

func (w *testWindow) menuLabels() []string {
	var labels []string
	for _, row := range w.menuRows(0) {
		if row.Role == ui.RoleSeparator {
			labels = append(labels, "-")
		} else {
			labels = append(labels, row.Name)
		}
	}
	return labels
}

func (w *testWindow) chooseMenuItem(path ...string) error {
	for i, name := range path {
		rows := w.menuRows(i)
		j := slices.IndexFunc(rows, func(row ui.AccessInfo) bool { return row.Name == name })
		if j < 0 {
			return fmt.Errorf("no menu item %q among %q", name, w.menuLabels())
		}
		row := rows[j]
		if row.Disabled {
			return fmt.Errorf("menu item %q is disabled", name)
		}
		if row.Offscreen || row.Bounds.Empty() {
			return fmt.Errorf("menu item %q is offscreen", name)
		}
		w.ClickAt(row.Bounds.Center())
	}
	return nil
}

func TestRetainedPopoverMenu(t *testing.T) {
	chosen := 0
	w := newTestWindow(t, func() {
		ui.PopoverMenuButton("Open", func(m *ui.Menu) {
			m.Item("First").Disabled(true)
			m.Separator()
			m.Submenu("Second", func(m *ui.Menu) {
				m.Item("Blocked").Disabled(true)
				m.Item("Third").Radio(true).OnClick(func() { chosen++ })
			})
		})
	}, 520, 360)
	if err := w.Click("Open"); err != nil {
		t.Fatal(err)
	}
	if got := w.menuLabels(); !slices.Equal(got, []string{"First", "-", "Second"}) {
		t.Fatalf("popover rows %q", got)
	}
	if err := w.chooseMenuItem("Second", "Blocked"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled row: %v", err)
	}
	if err := w.chooseMenuItem("Second", "Third"); err != nil || chosen != 1 || len(w.menuLabels()) != 0 {
		t.Fatalf("second choice: %v, called %d, menu %q", err, chosen, w.menuLabels())
	}
}
