package session

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Terminal records only a local directory and a validated conversation identity.
// Neither raw argv nor commands from the snapshot are replayed.
type Terminal struct {
	Directory string `json:"cwd"`
	Agent     string `json:"agent,omitempty"`
	Session   string `json:"sessionId,omitempty"`
}

var resumeFlags = map[string]string{
	"omp": "--resume", "agy": "--conversation", "copilot": "--resume",
	"opencode": "--session", "claude": "--resume", "codex": "resume", "gemini": "--resume",
}
var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var openCodeID = regexp.MustCompile(`^ses_[A-Za-z0-9_-]{8,128}$`)

func validSession(agent, id string) bool {
	if agent == "opencode" {
		return openCodeID.MatchString(id)
	}
	return resumeFlags[agent] != "" && uuid.MatchString(id)
}

func procPath(pid int, name string) string {
	return filepath.Join("/proc", strconv.Itoa(pid), name)
}

type process struct {
	pid, parent, group, tty, foreground int
	start                               string
}

func readProcess(pid int) process {
	data, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		return process{}
	}
	// The process name in parentheses can itself contain spaces and parentheses.
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	if len(fields) < 20 {
		return process{}
	}
	number := func(index int) int {
		n, _ := strconv.Atoi(fields[index])
		return n
	}
	return process{
		pid: pid, parent: number(1), group: number(2),
		tty: number(4), foreground: number(5), start: fields[19],
	}
}

func children(pid int) []process {
	var result []process
	files, _ := filepath.Glob(procPath(pid, "task/*/children"))
	for _, file := range files {
		data, _ := os.ReadFile(file)
		for _, value := range strings.Fields(string(data)) {
			id, _ := strconv.Atoi(value)
			if p := readProcess(id); p.parent == pid {
				result = append(result, p)
			}
		}
	}
	return result
}

// Shared terminal servers and multiple tabs need a window-to-PTY mapping.
// Never pick an arbitrary shell when there is more than one candidate.
func detectTerminal(pid int) *Terminal {
	if pid <= 0 {
		return nil
	}
	var shell process
	for _, child := range children(pid) {
		if child.tty == 0 || child.foreground <= 0 {
			continue
		}
		if shell.pid != 0 {
			return nil
		}
		shell = child
	}
	if shell.pid == 0 {
		return nil
	}
	cwd, _ := os.Readlink(procPath(shell.pid, "cwd"))
	if !filepath.IsAbs(cwd) {
		return nil
	}
	state := &Terminal{Directory: cwd}
	front := readProcess(shell.foreground)
	if front.tty != shell.tty || front.group != shell.foreground {
		return state
	}
	agent, id := detectAgent(front)
	if agent == "" {
		return state
	}
	if dir, err := os.Readlink(procPath(front.pid, "cwd")); err == nil && filepath.IsAbs(dir) {
		state.Directory = dir
	}
	state.Agent, state.Session = agent, id
	return state
}

func detectAgent(p process) (string, string) {
	data, _ := os.ReadFile(procPath(p.pid, "cmdline"))
	argv := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	name := filepath.Base(argv[0])
	if (name == "node" || name == "bun" || name == "nodejs") && len(argv) > 1 {
		argv = argv[1:]
		name = strings.TrimSuffix(filepath.Base(argv[0]), ".js")
		if name == "npm-loader" && filepath.Base(filepath.Dir(argv[0])) == "copilot" {
			name = "copilot"
		}
	}
	if resumeFlags[name] == "" {
		exe, _ := os.Readlink(procPath(p.pid, "exe"))
		name = filepath.Base(exe)
	}
	if resumeFlags[name] == "" {
		return "", ""
	}
	if name == "omp" && slices.Contains(argv, "--no-session") {
		return name, ""
	}
	// Copilot's npm launcher spawns the native client in the same foreground job.
	processes := []process{p}
	if name == "copilot" || name == "codex" {
		for _, child := range children(p.pid) {
			if child.group == p.group {
				processes = append(processes, child)
			}
		}
	}
	ids := map[string]bool{}
	for _, client := range processes {
		if id := hookSession(client, name); id != "" {
			return name, id
		}
		entries, _ := os.ReadDir(procPath(client.pid, "fd"))
		for _, entry := range entries {
			path, _ := os.Readlink(procPath(client.pid, "fd/"+entry.Name()))
			if id := sessionFile(name, path); id != "" {
				ids[id] = true
			}
		}
	}
	if len(ids) > 1 {
		return name, ""
	}
	for id := range ids {
		return name, id
	}
	return name, explicitSession(name, argv[1:])
}

func sessionFile(agent, path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	base := filepath.Base(path)
	parent := filepath.Base(filepath.Dir(path))
	var id string
	switch agent {
	case "agy":
		if parent == "presence" && strings.HasSuffix(base, ".lock") {
			id = strings.TrimSuffix(base, ".lock")
		}
	case "copilot":
		if filepath.Base(filepath.Dir(filepath.Dir(path))) == "session-state" && strings.HasPrefix(base, "inuse.") && strings.HasSuffix(base, ".hold") {
			id = parent
		}
	case "omp", "codex", "claude", "gemini":
		if !strings.HasSuffix(base, ".jsonl") && !strings.HasSuffix(base, ".json") {
			return ""
		}
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if len(stem) >= 36 && (strings.Contains(path, "/sessions/") || strings.Contains(path, "/projects/") || strings.Contains(path, "/chats/")) {
			id = stem[len(stem)-36:]
		}
	}
	if validSession(agent, id) {
		return id
	}
	return ""
}

func explicitSession(agent string, args []string) string {
	for i, arg := range args {
		if arg == "--" {
			break
		}
		flag, value, equals := strings.Cut(arg, "=")
		if flag != resumeFlags[agent] && !(flag == "-s" && agent == "opencode") && !(flag == "-r" && agent != "opencode" && agent != "codex") {
			continue
		}
		if !equals && i+1 < len(args) {
			value = args[i+1]
		}
		if validSession(agent, value) {
			return value
		}
	}
	return ""
}

// User services often have a shorter PATH than the interactive shell.
func agentExecutable(agent string) string {
	if resumeFlags[agent] == "" {
		return ""
	}
	if path, err := exec.LookPath(agent); err == nil && filepath.IsAbs(path) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, dir := range []string{".local/bin", ".opencode/bin", ".bun/bin"} {
		if path, err := exec.LookPath(filepath.Join(home, dir, agent)); err == nil {
			return path
		}
	}
	return ""
}

func terminalCommand(app Application, state *Terminal) ([]string, string) {
	if !app.Terminal || state == nil {
		return app.Command, ""
	}
	dir := state.Directory
	if info, err := os.Stat(dir); !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
		return app.Command, ""
	}
	if !validSession(state.Agent, state.Session) {
		return app.Command, dir
	}
	// Copilot holds an ID even before the first message. Resuming an empty
	// conversation makes the CLI exit immediately, closing the terminal.
	if state.Agent == "copilot" {
		root := os.Getenv("COPILOT_HOME")
		if root == "" {
			home, _ := os.UserHomeDir()
			root = filepath.Join(home, ".copilot")
		}
		events := filepath.Join(root, "session-state", state.Session, "events.jsonl")
		if info, err := os.Stat(events); err != nil || info.Size() == 0 {
			return app.Command, dir
		}
	}
	executable := agentExecutable(state.Agent)
	if executable == "" {
		return app.Command, dir
	}
	command := slices.Clone(app.Command)
	switch filepath.Base(command[0]) {
	case "foot", "footclient", "kitty":
	case "alacritty", "ghostty", "xterm", "konsole":
		command = append(command, "-e")
	case "wezterm":
		command = append(command, "start", "--")
	default:
		return app.Command, dir
	}
	// Fish normally runs startup commands in its own process group. Give
	// the agent the foreground PTY so job control and recapture both work.
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) && filepath.Base(shell) == "fish" {
		if _, err := exec.LookPath(shell); err == nil {
			// Only the executable needs escaping inside Fish single quotes.
			// The flag is fixed and the session ID is strictly validated above.
			path := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(executable)
			init := fmt.Sprintf("status job-control full; command '%s' %s %s; status job-control interactive", path, resumeFlags[state.Agent], state.Session)
			return append(command, shell, "-i", "-C", init), dir
		}
	}
	return append(command, executable, resumeFlags[state.Agent], state.Session), dir
}

// SessionStart hooks bind the reported ID to the agent process lifetime.
// Include the kernel start time to protect against PID reuse.
func hookPath(p process) string {
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "danksession", fmt.Sprintf("%d-%s.json", p.pid, p.start))
}

func hookSession(p process, agent string) string {
	if !filepath.IsAbs(os.Getenv("XDG_RUNTIME_DIR")) {
		return ""
	}
	data, err := os.ReadFile(hookPath(p))
	var state Terminal
	if err == nil && json.Unmarshal(data, &state) == nil && state.Agent == agent && validSession(agent, state.Session) {
		return state.Session
	}
	return ""
}

func RegisterSession(agent, id string) error {
	if !validSession(agent, id) || !filepath.IsAbs(os.Getenv("XDG_RUNTIME_DIR")) {
		return fmt.Errorf("invalid agent, session ID or runtime directory")
	}
	for p := readProcess(os.Getppid()); p.pid > 1; p = readProcess(p.parent) {
		exe, _ := os.Readlink(procPath(p.pid, "exe"))
		data, _ := os.ReadFile(procPath(p.pid, "cmdline"))
		args := strings.Split(string(data), "\x00")
		if filepath.Base(exe) == agent || filepath.Base(args[0]) == agent || (len(args) > 1 && strings.TrimSuffix(filepath.Base(args[1]), ".js") == agent) {
			return writeJSONAtomic(hookPath(p), Terminal{Agent: agent, Session: id})
		}
	}
	return fmt.Errorf("no parent %s process", agent)
}

func terminalMatches(app Application, saved, live *Terminal) bool {
	if live == nil {
		return false
	}
	if validSession(saved.Agent, saved.Session) && saved.Agent == live.Agent && saved.Session == live.Session {
		return true
	}
	command, dir := terminalCommand(app, saved)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if live.Directory != dir {
		return false
	}
	if saved.Agent == live.Agent && saved.Session == live.Session {
		return true
	}
	return live.Agent == "" && len(command) == len(app.Command)
}
