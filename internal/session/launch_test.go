package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The helper is invoked as systemd-run, without contacting a real user manager.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "systemd-run" {
		data, _ := json.Marshal(os.Args[1:])
		if err := os.WriteFile(os.Getenv("DANKSESSION_TEST_ARGS"), data, 0o600); err != nil {
			os.Exit(2)
		}
		if os.Getenv("DANKSESSION_TEST_FAIL") == "1" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLaunchUsesIndependentServiceAndPreservesLiteralArguments(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "systemd-run")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DANKSESSION_TEST_ARGS", filepath.Join(dir, "args.json"))
	t.Setenv("DANKSESSION_TEST_SECRET", "private-value")
	t.Setenv("NOTIFY_SOCKET", "/must-not-inherit")
	if err := launch(context.Background(), []string{executable, "$HOME", "one argument"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "args.json"))
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"--user", "--collect", "--service-type=exec", "--expand-environment=no", "--setenv=DANKSESSION_TEST_SECRET"} {
		if !slices.Contains(args, arg) {
			t.Fatalf("missing %s: %v", arg, args)
		}
	}
	if strings.Contains(string(data), "private-value") || slices.Contains(args, "--setenv=NOTIFY_SOCKET") {
		t.Fatal("launch argv leaks environment values or inherits daemon notification socket")
	}
	if !slices.Equal(args[len(args)-4:], []string{"--", executable, "$HOME", "one argument"}) {
		t.Fatalf("arguments changed: %v", args)
	}
	t.Setenv("DANKSESSION_TEST_FAIL", "1")
	if err := launch(context.Background(), []string{executable}); err == nil {
		t.Fatal("failed systemd launch reported success")
	}
}

// End the test as soon as the first workspace move occurs. The second
// application never maps, so waiting for all matches would hit the deadline.
type cancelOnMove struct {
	*fakeCompositor
	cancel context.CancelFunc
}

func (c cancelOnMove) Dispatch(ctx context.Context, dispatcher, arg string) error {
	if dispatcher == "movetoworkspacesilent" {
		c.cancel()
	}
	return c.fakeCompositor.Dispatch(ctx, dispatcher, arg)
}

func TestReadyWindowMovesBeforeLaunchTimeout(t *testing.T) {
	m, f := savedManager(t)
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "systemd-run")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DANKSESSION_TEST_ARGS", filepath.Join(dir, "args.json"))
	cfg := DefaultConfig()
	cfg.Applications = []Application{{ID: "mail", Match: Match{InitialClass: "^thunderbird$"}, Command: []string{executable}}}
	if err := m.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	f.desktop.Windows = f.desktop.Windows[1:]
	f.desktop.Windows[0].Workspace.ID = 1
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.Compositor = cancelOnMove{f, cancel}
	_, err = m.Restore(ctx, false, false)
	if err != context.Canceled || !slices.Contains(f.dispatches, [2]string{"movetoworkspacesilent", "5,address:0x1"}) {
		t.Fatalf("expected early move while mail pending, got %v, %v", err, f.dispatches)
	}
}

func TestBackgroundExecRuleQuotesArguments(t *testing.T) {
	f := &fakeCompositor{}
	m := Manager{Compositor: f, Background: true}
	w := Window{Layout: &Layout{Name: "scrolling", ColumnWidth: 0.33}}
	w.Workspace.ID = 6
	if err := m.launchBackground(context.Background(), w, []string{"/bin/true", "a'b; $HOME"}, "/tmp/a b"); err != nil {
		t.Fatal(err)
	}
	cmd := f.dispatches[0]
	if cmd[0] != "launch-background" || !strings.HasPrefix(cmd[1], "[no_initial_focus 1; workspace 6 silent; scrolling_width 0.3300000]") || !strings.HasSuffix(cmd[1], `'--working-directory=/tmp/a b' '--' '/bin/true' 'a'\''b; $HOME'`) {
		t.Fatal(cmd)
	}
}
