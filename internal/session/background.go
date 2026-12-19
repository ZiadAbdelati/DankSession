package session

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/alcxyz/DankSession/internal/hyprland"
)

// Exec rules follow the launched PID. A systemd scope keeps the application
// in the compositor's process tree, unlike a separately spawned user service.
func (m *Manager) launchBackground(ctx context.Context, w Window, command []string, directory string) error {
	exe, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	rules := "no_initial_focus 1"
	if w.Workspace.ID > 0 {
		rules += fmt.Sprintf("; workspace %d silent", w.Workspace.ID)
	}
	if l := w.Layout; l != nil && l.Name == "scrolling" && l.ColumnWidth > 0 && l.ColumnWidth <= 1 {
		rules += fmt.Sprintf("; scrolling_width %.7f", l.ColumnWidth)
	}
	args := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect"}
	if directory != "" {
		args = append(args, "--working-directory="+directory)
	}
	args = append(args, "--", exe)
	args = append(args, command[1:]...)
	for i, arg := range args {
		args[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return m.Compositor.Dispatch(ctx, "launch-background", "["+rules+"] "+strings.Join(args, " "))
}

// Addressed swaps preserve unmatched slots. Column widths belong to the
// destination columns, so resize after swapping, using the saved pixels.
func (m *Manager) backgroundColumns(ctx context.Context, saved []Window, current []hyprland.Window, matches map[string]hyprland.Window, result *RestoreResult, remaining map[string]int, retry bool) error {
	order, positions, ok := matchedColumns(saved, current, matches)
	if !ok {
		if retry {
			return nil
		}
		result.Operations = append(result.Operations, Operation{Kind: "skip-order", Detail: fmt.Sprintf("workspace %d needs stacks or lacks native column data", saved[0].Workspace.ID)})
		return nil
	}
	widths := map[int]int{}
	for _, w := range current {
		if w.Workspace.ID == saved[0].Workspace.ID && w.Mapped && !w.Floating && w.ColumnIndex != nil {
			widths[*w.ColumnIndex] = w.Size[0]
		}
	}
	for i := range order {
		j := i
		for k := i + 1; k < len(order); k++ {
			if order[k].Layout.Column < order[j].Layout.Column {
				j = k
			}
		}
		if i == j {
			continue
		}
		if retry {
			return nil
		} // The layout changed during the resize.
		a, b := order[i].Slot, order[j].Slot
		result.Operations = append(result.Operations, Operation{Kind: "swap-windows", Slot: a, Detail: b})
		if !result.DryRun {
			if err := m.Compositor.Dispatch(ctx, "swap-windows", "address:"+matches[a].Address+",address:"+matches[b].Address); err != nil {
				return err
			}
		}
		order[i], order[j] = order[j], order[i]
	}
	// Free space before growing columns. Work from the end of the tape
	// so growth doesn't push a later resize past the viewport edge.
	for _, grow := range []bool{false, true} {
		for i := len(order) - 1; i >= 0; i-- {
			w := order[i]
			if (w.Size[0] > widths[positions[i]]) != grow {
				continue
			}
			win := matches[w.Slot]
			delta := abs(widths[positions[i]] - w.Size[0])
			if len(widths) < 2 || delta <= 1 || w.Fullscreen != 0 || w.Size[0] <= 0 || w.Size[1] <= 0 {
				continue
			}
			if retry && delta >= remaining[w.Slot] {
				continue
			}
			remaining[w.Slot] = delta
			result.Operations = append(result.Operations, Operation{Kind: "column-pixels", Slot: w.Slot, Detail: fmt.Sprint(w.Size[0])})
			if !result.DryRun {
				if err := m.Compositor.Dispatch(ctx, "resizewindowpixel", fmt.Sprintf("exact %d %d,address:%s", w.Size[0], w.Size[1], win.Address)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
