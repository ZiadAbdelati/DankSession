package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const testSessionID = "12345678-1234-1234-1234-123456789abc"

func TestAgentIdentity(t *testing.T) {
	for _, tc := range []struct{ agent, path string }{
		{"agy", "/home/test/.gemini/antigravity-cli/presence/" + testSessionID + ".lock"},
		{"omp", "/home/test/.omp/agent/sessions/-tmp/date_" + testSessionID + ".jsonl"},
		{"copilot", "/home/test/.copilot/session-state/" + testSessionID + "/inuse.123.hold"},
		{"claude", "/home/test/.claude/projects/foo/" + testSessionID + ".jsonl"},
		{"codex", "/home/test/.codex/sessions/2026/rollout-date-" + testSessionID + ".jsonl"},
	} {
		if sessionFile(tc.agent, tc.path) != testSessionID || sessionFile(tc.agent, tc.path+" (deleted)") != "" {
			t.Errorf("unexpected detection for %s", tc.agent)
		}
	}
	if sessionFile("agy", "/crashes/"+testSessionID+".lock") != "" {
		t.Fatal("matched unrelated lock")
	}
	if explicitSession("opencode", []string{"--session=ses_12345678"}) != "ses_12345678" {
		t.Fatal("missing explicit ID")
	}
	if explicitSession("omp", []string{"--resume", "../../other"}) != "" {
		t.Fatal("accepted arbitrary path")
	}
}

func TestTerminalCommandsAndMatching(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("COPILOT_HOME", dir)
	for agent := range resumeFlags {
		if err := os.Symlink("/bin/true", filepath.Join(dir, agent)); err != nil {
			t.Fatal(err)
		}
	}
	app := Application{ID: "term", Command: []string{"foot"}, Terminal: true}
	saved := &Terminal{Directory: dir, Agent: "omp", Session: testSessionID}
	plain := &Terminal{Directory: dir}
	if terminalMatches(app, saved, plain) || terminalMatches(app, plain, saved) || !terminalMatches(app, saved, saved) {
		t.Fatal("shell and agent in one directory must remain distinct")
	}
	for _, tc := range []struct {
		term   string
		prefix []string
	}{
		{"foot", nil}, {"kitty", nil}, {"alacritty", []string{"-e"}}, {"wezterm", []string{"start", "--"}},
	} {
		app.Command = []string{tc.term}
		cmd, cwd := terminalCommand(app, saved)
		want := append([]string{tc.term}, tc.prefix...)
		want = append(want, filepath.Join(dir, "omp"), "--resume", testSessionID)
		if cwd != dir || !slices.Equal(cmd, want) {
			t.Fatalf("got %v in %s", cmd, cwd)
		}
	}
	app.Command = []string{"foot"}
	for _, state := range []*Terminal{plain, {Directory: dir, Agent: "copilot", Session: testSessionID}, {Directory: dir, Agent: "sh", Session: testSessionID}, {Directory: dir, Agent: "omp", Session: "--help"}} {
		cmd, cwd := terminalCommand(app, state)
		if cwd != dir || !slices.Equal(cmd, app.Command) {
			t.Fatalf("unsafe fallback: %v", cmd)
		}
	}
	if _, cwd := terminalCommand(app, &Terminal{Directory: filepath.Join(dir, "gone")}); cwd != "" {
		t.Fatal("missing directory passed to systemd")
	}
	app.Terminal = false
	if cmd, cwd := terminalCommand(app, saved); cwd != "" || !slices.Equal(cmd, app.Command) {
		t.Fatal("disabled terminal rule replayed metadata")
	}
}

func TestHookBoundToProcessLifetime(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	p := process{pid: 123, start: "100"}
	if err := writeJSONAtomic(hookPath(p), Terminal{Agent: "claude", Session: testSessionID}); err != nil {
		t.Fatal(err)
	}
	if hookSession(p, "claude") != testSessionID || hookSession(p, "codex") != "" {
		t.Fatal("wrong hook identity")
	}
	p.start = "101"
	if hookSession(p, "claude") != "" {
		t.Fatal("stale PID matched")
	}
}

func TestFishResume(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "agent's bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "fish"), filepath.Join(bin, "agy")} {
		if err := os.Symlink("/bin/true", path); err != nil {
			t.Fatal(err)
		}
	}
	shell := filepath.Join(dir, "fish")
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", bin)
	app := Application{Command: []string{"foot"}, Terminal: true}
	state := &Terminal{Directory: dir, Agent: "agy", Session: testSessionID}
	cmd, cwd := terminalCommand(app, state)
	want := []string{"foot", shell, "-i", "-C", "status job-control full; command '" + dir + "/agent\\'s bin/agy' --conversation " + testSessionID + "; status job-control interactive"}
	if cwd != dir || !slices.Equal(cmd, want) {
		t.Fatalf("got %q in %s", cmd, cwd)
	}
	state.Session += "; exit"
	if cmd, _ := terminalCommand(app, state); !slices.Equal(cmd, app.Command) {
		t.Fatal("invalid ID reached Fish")
	}
}
