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
