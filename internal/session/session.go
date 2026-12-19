package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alcxyz/DankSession/internal/hyprland"
)

const SchemaVersion = 1
const defaultCaptureInterval = 60

type Match struct {
	Class        string `json:"class,omitempty"`
	InitialClass string `json:"initialClass,omitempty"`
	Title        string `json:"title,omitempty"`
	Disabled     bool   `json:"disabled,omitempty"`
}

type Application struct {
	Terminal        bool     `json:"terminal,omitempty"`
	LaunchPerWindow bool     `json:"launchPerWindow,omitempty"`
	ID              string   `json:"id"`
	Command         []string `json:"command"`
	Match           Match    `json:"match"`
}

type Config struct {
	AutoCapture         bool          `json:"autoCapture"`
	AutoRestore         bool          `json:"autoRestore"`
	CaptureUnconfigured bool          `json:"captureUnconfigured"`
	CaptureTitles       bool          `json:"captureTitles"`
	DebounceMS          int           `json:"debounceMs"`
	CaptureInterval     int           `json:"captureIntervalSeconds"`
	RestoreTimeout      int           `json:"restoreTimeoutSeconds"`
	Applications        []Application `json:"applications"`
	Exclude             []Match       `json:"exclude"`
}

type Layout struct {
	Name        string  `json:"name"`
	Column      int     `json:"column"`
	Row         int     `json:"row"`
	ColumnWidth float64 `json:"columnWidth"`
	Centered    bool    `json:"centered,omitempty"`
	NativeOrder bool    `json:"nativeOrder,omitempty"`
}

type Window struct {
	Terminal         *Terminal             `json:"terminal,omitempty"`
	Slot             string                `json:"slot"`
	Application      string                `json:"application,omitempty"`
	Class            string                `json:"class"`
	InitialClass     string                `json:"initialClass"`
	Title            string                `json:"title,omitempty"`
	InitialTitle     string                `json:"initialTitle,omitempty"`
	Workspace        hyprland.WorkspaceRef `json:"workspace"`
	Monitor          string                `json:"monitor"`
	Floating         bool                  `json:"floating"`
	Pinned           bool                  `json:"pinned,omitempty"`
	Fullscreen       int                   `json:"fullscreen,omitempty"`
	FullscreenClient int                   `json:"fullscreenClient,omitempty"`
	At               hyprland.Point        `json:"at"`
	Size             hyprland.Point        `json:"size"`
	Layout           *Layout               `json:"layout,omitempty"`
	Focused          bool                  `json:"focused,omitempty"`
}

type Monitor struct {
	Name            string                `json:"name"`
	ActiveWorkspace hyprland.WorkspaceRef `json:"activeWorkspace"`
}

type Snapshot struct {
	Schema   int       `json:"schema"`
	SavedAt  time.Time `json:"savedAt"`
	Monitors []Monitor `json:"monitors"`
	Windows  []Window  `json:"windows"`
}

type Operation struct {
	Directory   string `json:"cwd,omitempty"`
	Kind        string `json:"kind"`
	Slot        string `json:"slot,omitempty"`
	Application string `json:"application,omitempty"`
	Detail      string `json:"detail"`
}

type RestoreResult struct {
	DryRun       bool        `json:"dryRun"`
	Matched      int         `json:"matched"`
	Missing      int         `json:"missing"`
	MissingSlots []string    `json:"missingSlots,omitempty"`
	Launched     int         `json:"launched"`
	Operations   []Operation `json:"operations"`
}

type Status struct {
	AutoCapture     bool                 `json:"autoCapture"`
	CaptureInterval int                  `json:"captureIntervalSeconds"`
	Saved           bool                 `json:"saved"`
	SavedAt         time.Time            `json:"savedAt,omitempty"`
	Windows         int                  `json:"windows"`
	Managed         int                  `json:"managed"`
	Workspaces      int                  `json:"workspaces"`
	AutoRestore     bool                 `json:"autoRestore"`
	DaemonRunning   bool                 `json:"daemonRunning"`
	StatePath       string               `json:"statePath"`
	SavedWindows    []SavedWindowSummary `json:"savedWindows"`
}

// SavedWindowSummary exposes the saved placement and current restore capability
// without copying private snapshot fields such as titles or monitor identities.
type SavedWindowSummary struct {
	Application string                `json:"application"`
	Workspace   hyprland.WorkspaceRef `json:"workspace"`
	Width       int                   `json:"width"`
	Height      int                   `json:"height"`
	Restore     string                `json:"restore"`
}

type Compositor interface {
	Desktop(context.Context) (hyprland.Desktop, error)
	Dispatch(context.Context, string, string) error
}

type Manager struct {
	Background bool
	Compositor Compositor
	StatePath  string
	ConfigPath string
}

func DefaultConfig() Config {
	return Config{
		AutoCapture:         true,
		CaptureUnconfigured: true,
		DebounceMS:          750,
		CaptureInterval:     defaultCaptureInterval,
		RestoreTimeout:      20,
	}
}

func DefaultPaths() (statePath, configPath string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		stateHome = filepath.Join(home, ".local", "state")
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	return filepath.Join(stateHome, "danksession", "last.json"), filepath.Join(configHome, "danksession", "config.json"), nil
}

func (m *Manager) LoadConfig() (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(m.ConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if cfg.DebounceMS < 100 {
		cfg.DebounceMS = 100
	}
	if cfg.CaptureInterval < 1 {
		cfg.CaptureInterval = defaultCaptureInterval
	}
	if cfg.RestoreTimeout < 1 {
		cfg.RestoreTimeout = 20
	}
	if err := validateConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validateConfig(cfg Config) error {
	ids := map[string]bool{}
	for _, app := range cfg.Applications {
		if app.ID == "" || len(app.Command) == 0 || strings.TrimSpace(app.Command[0]) == "" {
			return errors.New("every application requires an id and command")
		}
		if ids[app.ID] {
			return fmt.Errorf("duplicate application id %q", app.ID)
		}
		ids[app.ID] = true
		if err := validateMatch(app.Match); err != nil {
			return fmt.Errorf("application %q: %w", app.ID, err)
		}
	}
	for _, match := range cfg.Exclude {
		if err := validateMatch(match); err != nil {
			return fmt.Errorf("exclude: %w", err)
		}
	}
	return nil
}

func (m *Manager) SaveConfig(cfg Config) error {
	return writeJSONAtomic(m.ConfigPath, cfg)
}

func (m *Manager) Capture(ctx context.Context) (Snapshot, error) {
	unlock, err := m.LockOperation()
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()
	cfg, err := m.LoadConfig()
	if err != nil {
		return Snapshot{}, err
	}
	desktop, err := m.Compositor.Desktop(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if len(desktop.Monitors) == 0 {
		return Snapshot{}, errors.New("refusing to capture a desktop without active outputs")
	}
	snapshot := BuildSnapshot(desktop, cfg, time.Now().UTC())
	if err := writeJSONAtomic(m.StatePath, snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func BuildSnapshot(desktop hyprland.Desktop, cfg Config, now time.Time) Snapshot {
	layouts := map[int]string{}
	for _, workspace := range desktop.Workspaces {
		layouts[workspace.ID] = workspace.TiledLayout
	}
	monitorByID := make(map[int]hyprland.Monitor, len(desktop.Monitors))
	snapshot := Snapshot{Schema: SchemaVersion, SavedAt: now}
	for _, monitor := range desktop.Monitors {
		monitorByID[monitor.ID] = monitor
		snapshot.Monitors = append(snapshot.Monitors, Monitor{Name: monitor.Name, ActiveWorkspace: monitor.ActiveWorkspace})
	}

	type candidate struct {
		window hyprland.Window
		app    string
	}
	byWorkspace := map[int][]candidate{}
	for _, window := range desktop.Windows {
		if !window.Mapped || window.Hidden || specialWorkspace(window.Workspace) || excluded(window, cfg.Exclude) {
			continue
		}
		app := applicationFor(window, cfg.Applications)
		if app == "" && !cfg.CaptureUnconfigured {
			continue
		}
		byWorkspace[window.Workspace.ID] = append(byWorkspace[window.Workspace.ID], candidate{window: window, app: app})
	}

	ordinals := map[string]int{}
	workspaceIDs := make([]int, 0, len(byWorkspace))
	for id := range byWorkspace {
		workspaceIDs = append(workspaceIDs, id)
	}
	sort.Ints(workspaceIDs)
	for _, workspaceID := range workspaceIDs {
		candidates := byWorkspace[workspaceID]
		nativeOrder := layouts[workspaceID] == "scrolling"
		for _, item := range candidates {
			window := item.window
			if !window.Floating && (window.ColumnIndex == nil || window.RowIndex == nil) {
				nativeOrder = false
				break
			}
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			left, right := candidates[i].window, candidates[j].window
			if left.Floating != right.Floating {
				return !left.Floating
			}
			if nativeOrder && !left.Floating {
				if *left.ColumnIndex != *right.ColumnIndex {
					return *left.ColumnIndex < *right.ColumnIndex
				}
				return *left.RowIndex < *right.RowIndex
			}
			if left.At[0] != right.At[0] {
				return left.At[0] < right.At[0]
			}
			return left.At[1] < right.At[1]
		})

		column := -1
		columnPosition := math.MinInt
		row := 0
		for _, item := range candidates {
			window := item.window
			identity := item.app
			if identity == "" {
				identity = firstNonEmpty(window.InitialClass, window.Class, "window")
			}
			ordinals[identity]++
			saved := Window{
				Slot:             fmt.Sprintf("%s#%d", identity, ordinals[identity]),
				Application:      item.app,
				Class:            window.Class,
				InitialClass:     window.InitialClass,
				Workspace:        window.Workspace,
				Floating:         window.Floating,
				Pinned:           window.Pinned,
				Fullscreen:       window.Fullscreen,
				FullscreenClient: window.FullscreenClient,
				At:               window.At,
				Size:             window.Size,
				Focused:          window.Address != "" && window.Address == desktop.ActiveWindow.Address,
			}
			if app, ok := configuredApplication(item.app, cfg.Applications); ok && app.Terminal {
				saved.Terminal = detectTerminal(window.PID)
			}
			if cfg.CaptureTitles {
				saved.Title = window.Title
				saved.InitialTitle = window.InitialTitle
			}
			monitor, ok := monitorByID[window.Monitor]
			if ok {
				saved.Monitor = monitor.Name
			}
			if !window.Floating && ok && layouts[window.Workspace.ID] == "scrolling" {
				position := window.At[0]
				newColumn := columnPosition == math.MinInt || abs(position-columnPosition) > 16
				if nativeOrder {
					position = *window.ColumnIndex
					newColumn = position != columnPosition
				}
				if newColumn {
					column++
					columnPosition = position
					row = 0
				} else {
					row++
				}
				logicalWidth := monitor.LogicalWidth()
				width := window.ColumnWidth
				if width <= 0 {
					width = snapWidth(float64(window.Size[0]+8) / float64(logicalWidth))
				}
				centered := abs((window.At[0]+window.Size[0]/2)-(monitor.X+logicalWidth/2)) <= 16
				saved.Layout = &Layout{Name: "scrolling", Column: column, Row: row, ColumnWidth: width, Centered: centered, NativeOrder: nativeOrder}
			}
			snapshot.Windows = append(snapshot.Windows, saved)
		}
	}
	return snapshot
}

func (m *Manager) LoadSnapshot() (Snapshot, error) {
	return loadSnapshot(m.StatePath)
}

func loadSnapshot(path string) (Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, err
	}
	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("decode snapshot: %w", err)
	}
	if snapshot.Schema != SchemaVersion {
		return Snapshot{}, fmt.Errorf("unsupported snapshot schema %d", snapshot.Schema)
	}
	return snapshot, nil
}

func (m *Manager) Status() (Status, error) {
	cfg, err := m.LoadConfig()
	if err != nil {
		return Status{}, err
	}
	status := Status{AutoRestore: cfg.AutoRestore, AutoCapture: cfg.AutoCapture, CaptureInterval: cfg.CaptureInterval, StatePath: m.StatePath, SavedWindows: []SavedWindowSummary{}}
	status.DaemonRunning, err = m.DaemonRunning()
	if err != nil {
		return Status{}, err
	}
	snapshot, err := m.LoadSnapshot()
	if errors.Is(err, os.ErrNotExist) {
		return status, nil
	}
	if err != nil {
		return Status{}, err
	}
	status.Saved = true
	status.SavedAt = snapshot.SavedAt
	status.Windows = len(snapshot.Windows)
	workspaces := map[int]bool{}
	for _, window := range snapshot.Windows {
		workspaces[window.Workspace.ID] = true
		if window.Application != "" {
			status.Managed++
		}
	}
	status.Workspaces = len(workspaces)
	status.SavedWindows = summarizeSavedWindows(snapshot.Windows, cfg)
	return status, nil
}

func summarizeSavedWindows(windows []Window, cfg Config) []SavedWindowSummary {
	rows := make([]SavedWindowSummary, 0, len(windows))
	for _, saved := range windows {
		label := saved.Application
		if label == "" {
			label = saved.InitialClass
		}
		if label == "" {
			label = saved.Class
		}
		if label == "" {
			label = "Unknown application"
		}
		capability := "placement"
		if _, ok := configuredApplication(saved.Application, cfg.Applications); saved.Application != "" && ok {
			capability = "relaunch"
		}
		if specialWorkspace(saved.Workspace) || excludedSaved(saved, cfg.Exclude) || (saved.Application == "" && !cfg.CaptureUnconfigured) {
			capability = "excluded"
		}
		rows = append(rows, SavedWindowSummary{
			Application: label,
			Workspace:   saved.Workspace,
			Width:       saved.Size[0],
			Height:      saved.Size[1],
			Restore:     capability,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Workspace.ID != rows[j].Workspace.ID {
			return rows[i].Workspace.ID < rows[j].Workspace.ID
		}
		if rows[i].Workspace.Name != rows[j].Workspace.Name {
			return rows[i].Workspace.Name < rows[j].Workspace.Name
		}
		return rows[i].Application < rows[j].Application
	})
	return rows
}

func (m *Manager) Restore(ctx context.Context, dryRun, noLaunch bool) (result RestoreResult, restoreErr error) {
	return m.RestoreFrom(ctx, m.StatePath, dryRun, noLaunch)
}

// RestoreFrom shares the live capture lock even when reading a backup.
func (m *Manager) RestoreFrom(ctx context.Context, path string, dryRun, noLaunch bool) (result RestoreResult, restoreErr error) {
	unlock, err := m.LockOperation()
	if err != nil {
		return RestoreResult{}, err
	}
	defer unlock()
	snapshot, err := loadSnapshot(path)
	if err != nil {
		return RestoreResult{}, err
	}
	cfg, err := m.LoadConfig()
	if err != nil {
		return RestoreResult{}, err
	}
	// Apply today's exclusions to historical snapshots as well as live windows.
	eligible := snapshot.Windows[:0]
	for _, saved := range snapshot.Windows {
		if saved.Application == "" {
			saved.Application = applicationFor(hyprland.Window{Class: saved.Class, InitialClass: saved.InitialClass, Title: saved.Title}, cfg.Applications)
		}
		if specialWorkspace(saved.Workspace) || excludedSaved(saved, cfg.Exclude) || (saved.Application == "" && !cfg.CaptureUnconfigured) {
			continue
		}
		eligible = append(eligible, saved)
	}
	snapshot.Windows = eligible
	desktop, err := m.Compositor.Desktop(ctx)
	if err != nil {
		return RestoreResult{}, err
	}

	result = RestoreResult{DryRun: dryRun}
	// Recover staged windows even if a later dispatch fails or is cancelled.
	staged := map[string]Window{}
	defer func() {
		if dryRun || restoreErr == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for address, saved := range staged {
			if err := m.Compositor.Dispatch(cleanupCtx, "movetoworkspacesilent", workspaceSelector(saved.Workspace)+",address:"+address); err != nil {
				restoreErr = errors.Join(restoreErr, fmt.Errorf("recover staged window %s: %w", saved.Slot, err))
			}
		}
		if !m.Background && desktop.ActiveWindow.Address != "" {
			if err := m.Compositor.Dispatch(cleanupCtx, "focuswindow", "address:"+desktop.ActiveWindow.Address); err != nil {
				restoreErr = errors.Join(restoreErr, err)
			}
		}
	}()
	matches, missing := matchWindows(snapshot.Windows, desktop.Windows, cfg)
	result.Matched = len(matches)
	result.Missing = len(missing)

	launched := map[string]bool{}
	if !noLaunch {
		for _, saved := range missing {
			app, ok := configuredApplication(saved.Application, cfg.Applications)
			if !ok || (launched[app.ID] && !app.LaunchPerWindow && !app.Terminal) {
				continue
			}
			if excludedLiveMatch(saved, desktop.Windows, cfg) {
				result.Operations = append(result.Operations, Operation{Kind: "skip-launch", Slot: saved.Slot, Application: app.ID, Detail: "a matching open window is excluded"})
				continue
			}
			command, directory := terminalCommand(app, saved.Terminal)
			result.Operations = append(result.Operations, Operation{Kind: "launch", Application: app.ID, Slot: saved.Slot, Detail: strings.Join(command, " "), Directory: directory})
			launched[app.ID] = true
			if !dryRun {
				if m.Background {
					err = m.launchBackground(ctx, saved, command, directory)
				} else {
					err = launchIn(ctx, command, directory)
				}
				if err != nil {
					return result, fmt.Errorf("launch %s: %w", app.ID, err)
				}
				result.Launched++
			}
		}
	}

	// Only a submitted launch can justify waiting. An unconfigured or
	// excluded slot must not keep an otherwise finished restore open.
	start := time.Now()
	deadline := start.Add(time.Duration(cfg.RestoreTimeout) * time.Second)
	placed := map[string]string{}
	for !dryRun && time.Now().Before(deadline) {
		waiting := map[string]bool{}
		for _, w := range missing {
			if launched[w.Application] {
				waiting[w.Application] = true
			}
		}
		if len(waiting) == 0 {
			break
		}

		// Moving one of several similar windows can change its match
		// score. Already correctly placed siblings can resize safely.
		ready := map[string]hyprland.Window{}
		changed := map[int]bool{}
		for _, w := range snapshot.Windows {
			live, ok := matches[w.Slot]
			if !ok || (waiting[w.Application] && live.Workspace.ID != w.Workspace.ID) {
				delete(placed, w.Slot)
				continue
			}
			ready[w.Slot] = live
			if placed[w.Slot] != live.Address {
				placed[w.Slot] = live.Address
				changed[w.Workspace.ID] = true
			}
		}
		if len(changed) > 0 {
			// Recompute the affected workspace when a late window joins
			// it. Don't keep resizing unrelated workspaces on each poll.
			batch := Snapshot{}
			for _, w := range snapshot.Windows {
				if _, ok := ready[w.Slot]; ok && changed[w.Workspace.ID] {
					batch.Windows = append(batch.Windows, w)
				}
			}
			result, err = m.applyLayout(ctx, batch, desktop, ready, result, staged, true)
			if err != nil {
				return result, err
			}
		}

		interval := 100 * time.Millisecond
		if time.Since(start) > 2*time.Second {
			interval = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(min(interval, time.Until(deadline))):
		}
		desktop, err = m.Compositor.Desktop(ctx)
		if err != nil {
			return result, err
		}
		matches, missing = matchWindows(snapshot.Windows, desktop.Windows, cfg)
	}
	result.Matched, result.Missing = len(matches), len(missing)
	for _, saved := range missing {
		result.MissingSlots = append(result.MissingSlots, saved.Slot)
	}
	return m.applyLayout(ctx, snapshot, desktop, matches, result, staged, false)
}

func (m *Manager) applyLayout(ctx context.Context, snapshot Snapshot, desktop hyprland.Desktop, matches map[string]hyprland.Window, result RestoreResult, staged map[string]Window, partial bool) (RestoreResult, error) {
	dryRun := result.DryRun
	for _, saved := range snapshot.Windows {
		current, ok := matches[saved.Slot]
		if !ok {
			continue
		}
		if current.Workspace.ID != saved.Workspace.ID {
			detail := fmt.Sprintf("workspace %d -> %d", current.Workspace.ID, saved.Workspace.ID)
			result.Operations = append(result.Operations, Operation{Kind: "move-workspace", Slot: saved.Slot, Detail: detail})
			if !dryRun {
				arg := fmt.Sprintf("%s,address:%s", workspaceSelector(saved.Workspace), current.Address)
				if err := m.Compositor.Dispatch(ctx, "movetoworkspacesilent", arg); err != nil {
					return result, err
				}
			}
		}
	}
	if partial && !m.Background {
		return result, nil
	}

	for _, saved := range snapshot.Windows {
		current, ok := matches[saved.Slot]
		if !ok {
			continue
		}
		if saved.Floating != current.Floating {
			dispatcher := "setfloating"
			detail := "restore floating state"
			if !saved.Floating {
				dispatcher = "settiled"
				detail = "restore tiled state"
			}
			result.Operations = append(result.Operations, Operation{Kind: "float", Slot: saved.Slot, Detail: "restore floating state"})
			if !dryRun {
				if err := m.Compositor.Dispatch(ctx, dispatcher, "address:"+current.Address); err != nil {
					return result, err
				}
			}
			result.Operations[len(result.Operations)-1].Detail = detail
		}
		if saved.Floating && (!m.Background || current.Workspace.ID != saved.Workspace.ID || !current.Floating || saved.At != current.At || saved.Size != current.Size) {
			result.Operations = append(result.Operations, Operation{Kind: "geometry", Slot: saved.Slot, Detail: fmt.Sprintf("%dx%d at %d,%d", saved.Size[0], saved.Size[1], saved.At[0], saved.At[1])})
			if !dryRun {
				if err := m.Compositor.Dispatch(ctx, "resizewindowpixel", fmt.Sprintf("exact %d %d,address:%s", saved.Size[0], saved.Size[1], current.Address)); err != nil {
					return result, err
				}
				if err := m.Compositor.Dispatch(ctx, "movewindowpixel", fmt.Sprintf("exact %d %d,address:%s", saved.At[0], saved.At[1], current.Address)); err != nil {
					return result, err
				}
			}
		}
		if saved.Pinned != current.Pinned {
			dispatcher := "pin"
			detail := "restore pinned state"
			if !saved.Pinned {
				dispatcher = "unpin"
				detail = "restore unpinned state"
			}
			result.Operations = append(result.Operations, Operation{Kind: "pin", Slot: saved.Slot, Detail: detail})
			if !dryRun {
				if err := m.Compositor.Dispatch(ctx, dispatcher, "address:"+current.Address); err != nil {
					return result, err
				}
			}
		}
		if saved.Fullscreen != current.Fullscreen || saved.FullscreenClient != current.FullscreenClient {
			result.Operations = append(result.Operations, Operation{Kind: "fullscreen", Slot: saved.Slot, Detail: fmt.Sprintf("internal %d, client %d", saved.Fullscreen, saved.FullscreenClient)})
			if !dryRun {
				argument := fmt.Sprintf("%d,%d,address:%s", saved.Fullscreen, saved.FullscreenClient, current.Address)
				if err := m.Compositor.Dispatch(ctx, "fullscreenstate", argument); err != nil {
					return result, err
				}
			}
		}
	}

	availableMonitors := map[string]bool{}
	for _, monitor := range desktop.Monitors {
		availableMonitors[monitor.Name] = true
	}
	workspaceMonitor := map[int]string{}
	workspaceRefs := map[int]hyprland.WorkspaceRef{}
	for _, saved := range snapshot.Windows {
		workspaceRefs[saved.Workspace.ID] = saved.Workspace
		if _, matched := matches[saved.Slot]; matched && availableMonitors[saved.Monitor] {
			workspaceMonitor[saved.Workspace.ID] = saved.Monitor
		}
	}
	workspaceMonitorIDs := make([]int, 0, len(workspaceMonitor))
	for workspaceID := range workspaceMonitor {
		workspaceMonitorIDs = append(workspaceMonitorIDs, workspaceID)
	}
	sort.Ints(workspaceMonitorIDs)
	for _, workspaceID := range workspaceMonitorIDs {
		monitor := workspaceMonitor[workspaceID]
		if m.Background {
			if slices.ContainsFunc(desktop.Workspaces, func(ws hyprland.Workspace) bool { return ws.ID == workspaceID && ws.Monitor == monitor }) {
				continue
			}
			if slices.ContainsFunc(desktop.Monitors, func(mon hyprland.Monitor) bool { return mon.ActiveWorkspace.ID == workspaceID }) {
				result.Operations = append(result.Operations, Operation{Kind: "skip-monitor", Detail: fmt.Sprintf("workspace %d is visible", workspaceID)})
				continue
			}
		}
		result.Operations = append(result.Operations, Operation{Kind: "workspace-monitor", Detail: fmt.Sprintf("%d -> %s", workspaceID, monitor)})
		if !dryRun {
			if err := m.Compositor.Dispatch(ctx, "moveworkspacetomonitor", fmt.Sprintf("%s %s", workspaceSelector(workspaceRefs[workspaceID]), monitor)); err != nil {
				return result, err
			}
		}
	}

	var err error
	layoutDesktop := desktop
	if !dryRun {
		layoutDesktop, err = m.Compositor.Desktop(ctx)
		if err != nil {
			return result, err
		}
	}
	layouts := map[int]string{}
	for _, workspace := range layoutDesktop.Workspaces {
		layouts[workspace.ID] = workspace.TiledLayout
	}
	workspaceWindows := map[int][]Window{}
	for _, saved := range snapshot.Windows {
		if saved.Layout != nil && saved.Layout.Name == "scrolling" && !saved.Floating && layouts[saved.Workspace.ID] == "scrolling" {
			workspaceWindows[saved.Workspace.ID] = append(workspaceWindows[saved.Workspace.ID], saved)
		}
	}
	workspaceIDs := make([]int, 0, len(workspaceWindows))
	for workspaceID := range workspaceWindows {
		workspaceIDs = append(workspaceIDs, workspaceID)
	}
	sort.Ints(workspaceIDs)
	if m.Background {
		// Hyprland sometimes applies only part of a requested pixel delta.
		// Retry only improving widths, sharing one desktop read per pass.
		remaining := map[string]int{}
		for attempt := 0; attempt < 4; attempt++ {
			if attempt > 0 {
				layoutDesktop, err = m.Compositor.Desktop(ctx)
				if err != nil {
					return result, err
				}
			}
			before := len(result.Operations)
			for _, id := range workspaceIDs {
				if err := m.backgroundColumns(ctx, workspaceWindows[id], layoutDesktop.Windows, matches, &result, remaining, attempt > 0); err != nil {
					return result, err
				}
			}
			if dryRun || len(remaining) == 0 || len(result.Operations) == before {
				break
			}
		}
		return result, nil
	}
	for _, workspaceID := range workspaceIDs {
		savedWindows := workspaceWindows[workspaceID]
		complete := true
		for _, saved := range savedWindows {
			if _, ok := matches[saved.Slot]; !ok {
				complete = false
				break
			}
		}
		// Only stage windows when every tiled window is accounted for.
		for _, current := range layoutDesktop.Windows {
			if current.Workspace.ID != workspaceID || !current.Mapped || current.Floating {
				continue
			}
			known := false
			for _, saved := range savedWindows {
				if matched, ok := matches[saved.Slot]; ok && matched.Address == current.Address {
					known = true
				}
			}
			if !known {
				complete = false
			}
		}
		if !complete {
			moves, ok := partialColumnMoves(savedWindows, layoutDesktop.Windows, matches)
			if !ok {
				result.Operations = append(result.Operations, Operation{Kind: "skip-order", Detail: fmt.Sprintf("workspace %d has incomplete matches and no safe single-column order", workspaceID)})
			}
			for _, move := range moves {
				result.Operations = append(result.Operations, Operation{Kind: "swap-column", Slot: move.slot, Detail: fmt.Sprintf("%s %d", move.direction, move.count)})
				if dryRun {
					continue
				}
				if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+matches[move.slot].Address); err != nil {
					return result, err
				}
				for range move.count {
					if err := m.Compositor.Dispatch(ctx, "layoutmsg", "swapcol "+move.direction); err != nil {
						return result, err
					}
				}
			}
			continue
		}
		if !needsTopologyRestore(savedWindows) {
			continue
		}
		nativeOrder := true
		for _, saved := range savedWindows {
			if !saved.Layout.NativeOrder {
				nativeOrder = false
				break
			}
		}
		if nativeOrder && scrollingTopologyMatches(savedWindows, layoutDesktop.Windows, matches) {
			continue
		}
		sort.SliceStable(savedWindows, func(i, j int) bool {
			if savedWindows[i].Layout.Column != savedWindows[j].Layout.Column {
				return savedWindows[i].Layout.Column < savedWindows[j].Layout.Column
			}
			return savedWindows[i].Layout.Row < savedWindows[j].Layout.Row
		})
		for _, saved := range savedWindows {
			current := matches[saved.Slot]
			result.Operations = append(result.Operations, Operation{Kind: "stage", Slot: saved.Slot, Detail: "special:danksession-staging"})
			if !dryRun {
				staged[current.Address] = saved
				if err := m.Compositor.Dispatch(ctx, "movetoworkspacesilent", "special:danksession-staging,address:"+current.Address); err != nil {
					return result, err
				}
			}
		}
		for _, saved := range savedWindows {
			current := matches[saved.Slot]
			result.Operations = append(result.Operations, Operation{Kind: "place-column", Slot: saved.Slot, Detail: fmt.Sprintf("workspace %d column %d row %d", workspaceID, saved.Layout.Column, saved.Layout.Row)})
			if dryRun {
				continue
			}
			if err := m.Compositor.Dispatch(ctx, "movetoworkspacesilent", fmt.Sprintf("%s,address:%s", workspaceSelector(saved.Workspace), current.Address)); err != nil {
				return result, err
			}
			delete(staged, current.Address)
			if !nativeOrder && saved.Layout.Row > 0 {
				if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+current.Address); err != nil {
					return result, err
				}
				if err := m.Compositor.Dispatch(ctx, "layoutmsg", "consume_or_expel prev"); err != nil {
					return result, err
				}
			}
		}
		if nativeOrder && !dryRun {
			placed, err := m.Compositor.Desktop(ctx)
			if err != nil {
				return result, err
			}
			if err := m.restoreNativeScrollingOrder(ctx, savedWindows, placed.Windows, matches); err != nil {
				return result, fmt.Errorf("restore scrolling order on workspace %d: %w", workspaceID, err)
			}
		}
	}

	// A tiled pixel resize adjusts the preceding row's bottom boundary for
	// every non-first row. Work upward so later resizes do not disturb rows
	// already restored; the first row receives the remaining height. Do this
	// before column widths because Hyprland can clamp width during resizing.
	var heightWindows []Window
	for _, saved := range snapshot.Windows {
		_, ok := matches[saved.Slot]
		if !ok || saved.Layout == nil || saved.Layout.Name != "scrolling" || saved.Layout.Row == 0 || saved.Floating || saved.Fullscreen != 0 || layouts[saved.Workspace.ID] != "scrolling" {
			continue
		}
		hasPreviousRow := false
		for _, sibling := range workspaceWindows[saved.Workspace.ID] {
			if sibling.Layout.Column == saved.Layout.Column && sibling.Layout.Row < saved.Layout.Row {
				_, hasPreviousRow = matches[sibling.Slot]
				if hasPreviousRow {
					break
				}
			}
		}
		if hasPreviousRow {
			heightWindows = append(heightWindows, saved)
		}
	}
	sort.SliceStable(heightWindows, func(i, j int) bool {
		if heightWindows[i].Workspace.ID != heightWindows[j].Workspace.ID {
			return heightWindows[i].Workspace.ID < heightWindows[j].Workspace.ID
		}
		if heightWindows[i].Layout.Column != heightWindows[j].Layout.Column {
			return heightWindows[i].Layout.Column < heightWindows[j].Layout.Column
		}
		return heightWindows[i].Layout.Row > heightWindows[j].Layout.Row
	})
	for _, saved := range heightWindows {
		current := matches[saved.Slot]
		result.Operations = append(result.Operations, Operation{Kind: "row-height", Slot: saved.Slot, Detail: strconv.Itoa(saved.Size[1])})
		if !dryRun {
			if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+current.Address); err != nil {
				return result, err
			}
			if err := m.Compositor.Dispatch(ctx, "resizewindowpixel", fmt.Sprintf("exact %d %d,address:%s", saved.Size[0], saved.Size[1], current.Address)); err != nil {
				return result, err
			}
		}
	}

	for _, saved := range snapshot.Windows {
		current, ok := matches[saved.Slot]
		if !ok || saved.Layout == nil || saved.Layout.Name != "scrolling" || saved.Floating || layouts[saved.Workspace.ID] != "scrolling" {
			continue
		}
		result.Operations = append(result.Operations, Operation{Kind: "column-width", Slot: saved.Slot, Detail: strconv.FormatFloat(saved.Layout.ColumnWidth, 'f', 3, 64)})
		if !dryRun && saved.Layout.Row == 0 {
			if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+current.Address); err != nil {
				return result, err
			}
			if err := m.Compositor.Dispatch(ctx, "layoutmsg", fmt.Sprintf("colresize %.6f", saved.Layout.ColumnWidth)); err != nil {
				return result, err
			}
			if saved.Layout.Centered {
				if err := m.Compositor.Dispatch(ctx, "layoutmsg", "center"); err != nil {
					return result, err
				}
			}
		}
	}

	for _, monitor := range snapshot.Monitors {
		if len(matches) == 0 || !availableMonitors[monitor.Name] || specialWorkspace(monitor.ActiveWorkspace) || monitor.ActiveWorkspace.ID == 0 {
			continue
		}
		result.Operations = append(result.Operations, Operation{Kind: "active-workspace", Detail: fmt.Sprintf("%s -> %d", monitor.Name, monitor.ActiveWorkspace.ID)})
		if !dryRun {
			if err := m.Compositor.Dispatch(ctx, "focusmonitor", monitor.Name); err != nil {
				return result, err
			}
			if err := m.Compositor.Dispatch(ctx, "workspace", workspaceSelector(monitor.ActiveWorkspace)); err != nil {
				return result, err
			}
		}
	}

	for _, saved := range snapshot.Windows {
		if !saved.Focused {
			continue
		}
		if current, ok := matches[saved.Slot]; ok && !dryRun {
			if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+current.Address); err != nil {
				return result, err
			}
		}
		break
	}
	return result, nil
}

type columnMove struct {
	slot, direction string
	count           int
}

// Exchange adjacent matched columns in native order. Across a gap, move the
// displaced column back over the intervening windows so their indices stay
// unchanged. Never focus an unmatched window or split a stack.
func partialColumnMoves(saved []Window, current []hyprland.Window, matches map[string]hyprland.Window) ([]columnMove, bool) {
	ordered, positions, ok := matchedColumns(saved, current, matches)
	if !ok {
		return nil, false
	}
	var moves []columnMove
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && ordered[j].Layout.Column < ordered[j-1].Layout.Column; j-- {
			distance := positions[j] - positions[j-1]
			moves = append(moves, columnMove{ordered[j].Slot, "l", distance})
			if distance > 1 {
				moves = append(moves, columnMove{ordered[j-1].Slot, "r", distance - 1})
			}
			ordered[j-1], ordered[j] = ordered[j], ordered[j-1]
		}
	}
	return moves, true
}

func needsTopologyRestore(windows []Window) bool {
	if len(windows) > 1 {
		return true
	}
	return len(windows) == 1 && windows[0].Layout != nil && windows[0].Layout.Row > 0
}

func scrollingTopologyMatches(saved []Window, current []hyprland.Window, matches map[string]hyprland.Window) bool {
	byAddress := make(map[string]hyprland.Window, len(current))
	for _, window := range current {
		byAddress[window.Address] = window
	}
	for _, window := range saved {
		live := byAddress[matches[window.Slot].Address]
		if live.Workspace.ID != window.Workspace.ID || live.ColumnIndex == nil || live.RowIndex == nil ||
			*live.ColumnIndex != window.Layout.Column || *live.RowIndex != window.Layout.Row {
			return false
		}
	}
	return true
}

// After staging and reinsertion, each window starts in its own column. The
// compositor controls where it inserts that column. Read the resulting order
// and use native tape swaps to build the saved prefix one window at a time.
func (m *Manager) restoreNativeScrollingOrder(ctx context.Context, saved []Window, current []hyprland.Window, matches map[string]hyprland.Window) error {
	workspaceID := saved[0].Workspace.ID
	order := make([]string, len(saved))
	for _, window := range current {
		if window.Workspace.ID != workspaceID || !window.Mapped || window.Floating {
			continue
		}
		if window.ColumnIndex == nil || window.RowIndex == nil || *window.RowIndex != 0 ||
			*window.ColumnIndex < 0 || *window.ColumnIndex >= len(order) || order[*window.ColumnIndex] != "" {
			return errors.New("expected a separate scrolling column for each reinserted window")
		}
		order[*window.ColumnIndex] = window.Address
	}
	// Confirm the workspace still contains precisely the planned windows
	// before using focus-dependent layout commands.
	for _, window := range saved {
		if !slices.Contains(order, matches[window.Slot].Address) {
			return fmt.Errorf("reinserted window %s is missing from the scrolling tape", window.Slot)
		}
	}

	placedColumns := 0
	for i, window := range saved {
		address := matches[window.Slot].Address
		index := slices.Index(order, address)
		stack := i > 0 && saved[i-1].Layout.Column == window.Layout.Column
		if index != placedColumns || stack {
			if err := m.Compositor.Dispatch(ctx, "focuswindow", "address:"+address); err != nil {
				return err
			}
		}
		for index > placedColumns {
			if err := m.Compositor.Dispatch(ctx, "layoutmsg", "swapcol l"); err != nil {
				return err
			}
			order[index], order[index-1] = order[index-1], order[index]
			index--
		}
		if stack {
			if err := m.Compositor.Dispatch(ctx, "layoutmsg", "consume_or_expel prev"); err != nil {
				return err
			}
			order = slices.Delete(order, index, index+1)
		} else {
			placedColumns++
		}
	}
	return nil
}

func matchWindows(saved []Window, current []hyprland.Window, cfg Config) (map[string]hyprland.Window, []Window) {
	terminals := map[int]*Terminal{}
	matches := map[string]hyprland.Window{}
	used := map[string]bool{}
	var missing []Window
	for _, slot := range saved {
		bestIndex, bestScore := -1, -1
		for i, candidate := range current {
			if candidate.Address == "" || used[candidate.Address] || !candidate.Mapped || candidate.Hidden || specialWorkspace(candidate.Workspace) || excluded(candidate, cfg.Exclude) {
				continue
			}
			score := matchScore(slot, candidate, cfg)
			if score >= 50 && slot.Terminal != nil {
				if app, ok := configuredApplication(slot.Application, cfg.Applications); ok && app.Terminal {
					live, seen := terminals[candidate.PID]
					if !seen {
						live = detectTerminal(candidate.PID)
						terminals[candidate.PID] = live
					}
					if !terminalMatches(app, slot.Terminal, live) {
						continue
					}
				}
			}
			if score > bestScore {
				bestIndex, bestScore = i, score
			}
		}
		if bestIndex < 0 || bestScore < 50 {
			missing = append(missing, slot)
			continue
		}
		matches[slot.Slot] = current[bestIndex]
		used[current[bestIndex].Address] = true
	}
	return matches, missing
}

func matchScore(saved Window, current hyprland.Window, cfg Config) int {
	score := 0
	if saved.Application != "" {
		app, ok := configuredApplication(saved.Application, cfg.Applications)
		if !ok || !matches(app.Match, current) {
			return -1
		}
		score += 100
	}
	if saved.InitialClass != "" && saved.InitialClass == current.InitialClass {
		score += 60
	}
	if saved.Class != "" && saved.Class == current.Class {
		score += 40
	}
	if saved.InitialTitle != "" && saved.InitialTitle == current.InitialTitle {
		score += 15
	}
	if saved.Title != "" && saved.Title == current.Title {
		score += 10
	}
	if saved.Workspace.ID == current.Workspace.ID {
		score += 5
	}
	return score
}

func applicationFor(window hyprland.Window, applications []Application) string {
	for _, app := range applications {
		if matches(app.Match, window) {
			return app.ID
		}
	}
	return ""
}

func configuredApplication(id string, applications []Application) (Application, bool) {
	for _, app := range applications {
		if app.ID == id {
			return app, true
		}
	}
	return Application{}, false
}

func excluded(window hyprland.Window, exclusions []Match) bool {
	for _, tag := range window.Tags {
		if strings.Contains(tag, "scratchpad") {
			return true
		}
	}
	for _, exclusion := range exclusions {
		if !exclusion.Disabled && matches(exclusion, window) {
			return true
		}
	}
	return false
}

func matches(match Match, window hyprland.Window) bool {
	if match.Class == "" && match.InitialClass == "" && match.Title == "" {
		return false
	}
	return regexpMatches(match.Class, window.Class) && regexpMatches(match.InitialClass, window.InitialClass) && regexpMatches(match.Title, window.Title)
}

func regexpMatches(pattern, value string) bool {
	if pattern == "" {
		return true
	}
	matched, err := regexp.MatchString(pattern, value)
	return err == nil && matched
}

func validateMatch(match Match) error {
	if match.Class == "" && match.InitialClass == "" && match.Title == "" {
		return errors.New("match must include class, initialClass, or title")
	}
	for _, pattern := range []string{match.Class, match.InitialClass, match.Title} {
		if pattern == "" {
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("invalid regular expression %q: %w", pattern, err)
		}
	}
	return nil
}

func writeJSONAtomic(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".last-*.json")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(data, '\n')); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func launch(ctx context.Context, command []string) error {
	return launchIn(ctx, command, "")
}

func launchIn(ctx context.Context, command []string, directory string) error {
	executable, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	args := []string{"--user", "--collect", "--quiet", "--service-type=exec", "--expand-environment=no"}
	if directory != "" {
		args = append(args, "--working-directory="+directory)
	}
	// Inherit values by name so environment secrets do not appear in argv.
	// Each application gets its own cgroup, independent of DMS and this daemon.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "NOTIFY_SOCKET", "INVOCATION_ID", "JOURNAL_STREAM", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "WATCHDOG_PID", "WATCHDOG_USEC":
			continue
		}
		args = append(args, "--setenv="+name)
	}
	args = append(args, "--", executable)
	args = append(args, command[1:]...)
	launchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(launchCtx, "systemd-run", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("start application service: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func snapWidth(value float64) float64 {
	for _, preset := range []float64{0.25, 0.333, 0.5, 0.666, 1} {
		if math.Abs(value-preset) <= 0.02 {
			return preset
		}
	}
	return math.Round(value*1000) / 1000
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func specialWorkspace(workspace hyprland.WorkspaceRef) bool {
	return workspace.ID == -99 || strings.HasPrefix(workspace.Name, "special:") || workspace.Name == "special"
}

func workspaceSelector(workspace hyprland.WorkspaceRef) string {
	if workspace.ID < 0 && workspace.Name != "" {
		return "name:" + workspace.Name
	}
	return strconv.Itoa(workspace.ID)
}

func matchedColumns(saved []Window, current []hyprland.Window, matches map[string]hyprland.Window) ([]Window, []int, bool) {
	workspace := saved[0].Workspace.ID
	byAddress := map[string]Window{}
	for _, w := range saved {
		if live, ok := matches[w.Slot]; ok {
			if !w.Layout.NativeOrder || w.Layout.Row != 0 {
				return nil, nil, false
			}
			byAddress[live.Address] = w
		}
	}
	columns := make(map[int]Window)
	for _, live := range current {
		if live.Workspace.ID != workspace || !live.Mapped || live.Floating {
			continue
		}
		if live.ColumnIndex == nil || live.RowIndex == nil || *live.RowIndex != 0 {
			return nil, nil, false
		}
		if _, exists := columns[*live.ColumnIndex]; exists {
			return nil, nil, false
		}
		columns[*live.ColumnIndex] = byAddress[live.Address]
	}
	var positions []int
	var ordered []Window
	for i := range len(columns) {
		w, ok := columns[i]
		if !ok {
			return nil, nil, false
		}
		if w.Layout != nil {
			positions = append(positions, i)
			ordered = append(ordered, w)
		}
	}
	if len(ordered) != len(byAddress) {
		return nil, nil, false
	}
	return ordered, positions, true
}
