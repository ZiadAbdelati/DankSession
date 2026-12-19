package session

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/alcxyz/DankSession/internal/hyprland"
)

func TestBuildSnapshotCapturesNativeScrollingOrder(t *testing.T) {
	workspace := hyprland.WorkspaceRef{ID: 6, Name: "6"}
	tile := func(class string, x, y, column, row int) hyprland.Window {
		return hyprland.Window{
			Class: class, InitialClass: class, Mapped: true, Workspace: workspace, Monitor: 1,
			At: hyprland.Point{x, y}, Size: hyprland.Point{450, 480},
			ColumnWidth: 0.4567890123456789, ColumnIndex: &column, RowIndex: &row,
		}
	}
	desktop := hyprland.Desktop{
		Monitors:   []hyprland.Monitor{{ID: 1, Name: "DP-1", Width: 1500}},
		Workspaces: []hyprland.Workspace{{ID: workspace.ID, TiledLayout: "scrolling"}},
		Windows: []hyprland.Window{
			tile("bottom-right", 940, 0, 0, 1),
			tile("left", 450, 0, 1, 0),
			tile("top-right", 970, 480, 0, 0),
		},
	}
	snapshot := BuildSnapshot(desktop, DefaultConfig(), time.Now())
	want := []struct {
		class       string
		column, row int
	}{{"top-right", 0, 0}, {"bottom-right", 0, 1}, {"left", 1, 0}}
	if len(snapshot.Windows) != len(want) {
		t.Fatalf("captured %d windows, want %d", len(snapshot.Windows), len(want))
	}
	for i, expected := range want {
		window := snapshot.Windows[i]
		if window.Class != expected.class || window.Monitor != "DP-1" || window.Layout == nil ||
			!window.Layout.NativeOrder || window.Layout.Column != expected.column || window.Layout.Row != expected.row ||
			window.Layout.ColumnWidth != 0.4567890123456789 {
			t.Fatalf("window %d = %s on %s with layout %+v, want %+v", i, window.Class, window.Monitor, window.Layout, expected)
		}
	}
}

func TestRestoreNativeScrollingOrderAfterRTLPrepending(t *testing.T) {
	workspace := hyprland.WorkspaceRef{ID: 6, Name: "6"}
	saved := []Window{
		{Slot: "a", Workspace: workspace, Layout: &Layout{Column: 0, Row: 0}},
		{Slot: "b", Workspace: workspace, Layout: &Layout{Column: 0, Row: 1}},
		{Slot: "c", Workspace: workspace, Layout: &Layout{Column: 1, Row: 0}},
		{Slot: "d", Workspace: workspace, Layout: &Layout{Column: 2, Row: 0}},
	}
	matches := map[string]hyprland.Window{}
	var current []hyprland.Window
	var settled []hyprland.Window
	for i, window := range saved {
		column, row := len(saved)-1-i, 0
		live := hyprland.Window{
			Address: window.Slot, Workspace: workspace, Mapped: true, ColumnIndex: &column, RowIndex: &row,
		}
		matches[window.Slot] = live
		current = append(current, live)
		live.ColumnIndex = &window.Layout.Column
		live.RowIndex = &window.Layout.Row
		settled = append(settled, live)
	}

	if scrollingTopologyMatches(saved, current, matches) {
		t.Fatal("accepted the newly inserted order as the saved topology")
	}
	if !scrollingTopologyMatches(saved, settled, matches) {
		t.Fatal("the saved topology did not match the same native columns and rows")
	}
	wrongRow := 0
	settled[1].RowIndex = &wrongRow
	if scrollingTopologyMatches(saved, settled, matches) {
		t.Fatal("accepted the correct column with the wrong saved row")
	}

	compositor := &fakeCompositor{}
	manager := Manager{Compositor: compositor}
	if err := manager.restoreNativeScrollingOrder(context.Background(), saved, current, matches); err != nil {
		t.Fatal(err)
	}
	want := [][2]string{
		{"focuswindow", "address:a"},
		{"layoutmsg", "swapcol l"},
		{"layoutmsg", "swapcol l"},
		{"layoutmsg", "swapcol l"},
		{"focuswindow", "address:b"},
		{"layoutmsg", "swapcol l"},
		{"layoutmsg", "swapcol l"},
		{"layoutmsg", "consume_or_expel prev"},
		{"focuswindow", "address:c"},
		{"layoutmsg", "swapcol l"},
	}
	if !slices.Equal(compositor.dispatches, want) {
		t.Fatalf("got dispatches %v, want %v", compositor.dispatches, want)
	}
}

func TestPartialColumnMoves(t *testing.T) {
	ws := hyprland.WorkspaceRef{ID: 1}
	var saved []Window
	for i, slot := range []string{"chrome", "terminal", "missing", "paseo"} {
		saved = append(saved, Window{Slot: slot, Workspace: ws, Layout: &Layout{Column: i, NativeOrder: true}})
	}
	var live []hyprland.Window
	matches := map[string]hyprland.Window{}
	for i, slot := range []string{"terminal", "extra", "paseo", "chrome"} {
		row := 0
		w := hyprland.Window{Address: slot, Workspace: ws, Mapped: true, ColumnIndex: &i, RowIndex: &row}
		live = append(live, w)
		if slot != "extra" {
			matches[slot] = w
		}
	}
	want := []columnMove{{"chrome", "l", 1}, {"chrome", "l", 2}, {"terminal", "r", 1}}
	if got, ok := partialColumnMoves(saved, live, matches); !ok || !slices.Equal(got, want) {
		t.Fatalf("moves %v, safe %v", got, ok)
	}
	*live[1].RowIndex = 1
	if _, ok := partialColumnMoves(saved, live, matches); ok {
		t.Fatal("unsafe swap across stack")
	}
}

// A terminal running "restore --previous" may be open in addition to
// every saved window. Chrome can map last even when launched first.
func TestRestoreChromeLastWithExtraLauncherAndNoMissingWindows(t *testing.T) {
	m, f := savedManager(t)
	tile := func(class string, column int) hyprland.Window {
		row := 0
		return hyprland.Window{
			Address: "0x" + class, Class: class, InitialClass: class,
			Workspace: hyprland.WorkspaceRef{ID: 5, Name: "5"}, Monitor: 1,
			Mapped: true, ColumnIndex: &column, RowIndex: &row, ColumnWidth: 0.333,
		}
	}
	f.desktop.Windows = []hyprland.Window{
		tile("google-chrome", 0), tile("term1", 1), tile("term2", 2), tile("term3", 3), tile("Paseo", 4),
	}
	if _, err := m.Capture(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.desktop.Windows = []hyprland.Window{
		tile("launcher", 0), tile("term1", 1), tile("term2", 2), tile("term3", 3), tile("Paseo", 4), tile("google-chrome", 5),
	}
	f.desktop.ActiveWindow = f.desktop.Windows[0]
	result, err := m.Restore(context.Background(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 5 || result.Missing != 0 {
		t.Fatalf("unexpected matches: %+v", result)
	}
	var focused string
	swaps := 0
	for _, call := range f.dispatches {
		switch call[0] {
		case "focuswindow":
			focused = call[1]
		case "movetoworkspacesilent":
			t.Fatalf("unexpected staging: %v", call)
		case "layoutmsg":
			if call[1] == "swapcol l" {
				if focused != "address:0xgoogle-chrome" {
					t.Fatalf("swapped %s", focused)
				}
				swaps++
			}
		}
	}
	if swaps != 4 {
		t.Fatalf("expected Chrome to move from column 5 to 1, got %d swaps", swaps)
	}
}

func TestBackgroundRestoreUsesAddressedSwapsWithoutFocus(t *testing.T) {
	m, f := savedManager(t)
	m.Background = true
	ws := f.desktop.Windows[0].Workspace
	f.desktop.Workspaces[0].Monitor = "DP-1"
	for i := range f.desktop.Windows {
		row := 0
		w := &f.desktop.Windows[i]
		w.ColumnIndex = &i
		w.RowIndex = &row
	}
	if _, err := m.Capture(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.desktop.Windows[0].ColumnIndex, f.desktop.Windows[1].ColumnIndex = f.desktop.Windows[1].ColumnIndex, f.desktop.Windows[0].ColumnIndex
	r, err := m.Restore(context.Background(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	swapped := false
	for _, call := range f.dispatches {
		switch call[0] {
		case "swap-windows":
			swapped = true
		case "resizewindowpixel":
		default:
			t.Fatalf("unexpected background command %v", call)
		}
	}
	if !swapped || r.Matched != 2 {
		t.Fatalf("workspace %d: %+v %v", ws.ID, r, f.dispatches)
	}
}

// The delayed window appears on the next desktop read after a resize.
// A restore that waits for all launches before resizing will time out.
type lateWindowCompositor struct {
	*fakeCompositor
	late  hyprland.Window
	reads int
}

func (c *lateWindowCompositor) Desktop(ctx context.Context) (hyprland.Desktop, error) {
	c.reads++
	if c.reads > 10 {
		return hyprland.Desktop{}, context.DeadlineExceeded
	}
	return c.fakeCompositor.Desktop(ctx)
}

func (c *lateWindowCompositor) Dispatch(ctx context.Context, name, arg string) error {
	if name == "resizewindowpixel" {
		w := &c.desktop.Windows[0]
		if w.Size[0] == 300 {
			w.Size[0] = 260
		} else {
			w.Size[0] = 242
			c.desktop.Windows = append(c.desktop.Windows, c.late)
		}
	}
	return c.fakeCompositor.Dispatch(ctx, name, arg)
}

func TestBackgroundResizeConvergesBeforeLateLaunch(t *testing.T) {
	m, f := savedManager(t)
	m.Background = true
	f.desktop.Workspaces[0].Monitor = "DP-1"
	for i := range f.desktop.Windows {
		row := 0
		f.desktop.Windows[i].ColumnIndex = &i
		f.desktop.Windows[i].RowIndex = &row
	}
	late := f.desktop.Windows[0]
	late.Address, late.Class, late.InitialClass = "0x4", "late", "late"
	col := 2
	late.ColumnIndex = &col
	f.desktop.Windows = append(f.desktop.Windows, late)
	cfg := DefaultConfig()
	cfg.Applications = []Application{{ID: "late", Match: Match{InitialClass: "^late$"}, Command: []string{"/bin/true"}}}
	if err := m.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.desktop.Windows = f.desktop.Windows[:2]
	f.desktop.Windows[0].Size[0] = 300
	m.Compositor = &lateWindowCompositor{fakeCompositor: f, late: late}
	r, err := m.Restore(context.Background(), false, false)
	if err != nil || r.Matched != 3 || len(f.dispatches) != 3 || f.dispatches[0][0] != "launch-background" || f.dispatches[1][0] != "resizewindowpixel" || f.dispatches[2][0] != "resizewindowpixel" {
		t.Fatalf("restore %v, %+v, %v", err, r, f.dispatches)
	}
}
