# Configuration and restore behavior

## Application rules

DankSession uses configured launch commands. Applications opt into relaunching through
`~/.config/danksession/config.json`:

```json
{
  "autoCapture": true,
  "autoRestore": false,
  "captureUnconfigured": true,
  "captureTitles": false,
  "debounceMs": 750,
  "captureIntervalSeconds": 60,
  "restoreTimeoutSeconds": 20,
  "applications": [
    {
      "id": "browser",
      "command": ["my-browser"],
      "match": {"initialClass": "^my-browser$"}
    },
    {
      "id": "mail",
      "command": ["my-mail-client"],
      "match": {"initialClass": "^my-mail-client$"}
    }
  ],
  "exclude": [
    {"class": "^(pinentry|polkit-.*)$"}
  ]
}
```

For windows saved before a rule existed, restore matches current rules
against saved class and title metadata. By default, DankSession launches each
app once even if several windows are missing. Set `"launchPerWindow": true`
on a rule to launch once per missing window, for example with `foot`.

Unconfigured windows may have their running instance repositioned, but
DankSession cannot relaunch them. Scratchpad-tagged and special-workspace
windows are excluded automatically. Exclusions can also be managed from the
widget; see [Application exclusions](widget.md#application-exclusions).

Relaunched applications run in independent systemd user services so stopping
DMS or the capture daemon does not terminate them. This requires `systemd-run`
(systemd 254 or newer); the Nix package supplies it. Launch arguments are
passed literally, and only explicitly configured application commands are
started. See [ADR-003](adr/ADR-003-explicit-launch-rules.md).

## Terminal sessions

Add a rule like this to the `applications` array and run `danksession capture`.

```json
{
  "id": "foot",
  "command": ["foot"],
  "match": {"initialClass": "^foot$"},
  "terminal": true
}
```

This enables one launch per missing window. On Linux, DankSession follows
the terminal PID to its shell and foreground process group via `/proc`.
The private snapshot includes the directory, recognized agent name and
available session ID. It omits prompts, shell commands, transcripts and
scrollback. Shell history remains in the shell's own history file.

The configured terminal starts in the saved directory through systemd.
When `$SHELL` points to Fish, supported terminals run the agent through
interactive Fish after its startup files load. This applies shell-provided
colors and leaves a prompt in the saved directory when the agent exits.
Other shells retain direct agent launch.

The rule should launch a fresh terminal with no child command. Foot and
Kitty accept the agent directly. Alacritty, Ghostty, XTerm and Konsole
use `-e`, and WezTerm uses `start --`. Other commands receive only the
directory. Shared terminal servers, tabs, remote shells and multiplexers
can prevent a unique window-to-shell mapping. Use a single shell per
terminal process for reliable capture.

| Agent | How DankSession identifies a conversation |
|---|---|
| OMP | Open session JSONL file or explicit resume UUID |
| AGY | Active presence lock or explicit conversation UUID |
| GitHub Copilot CLI | Active session hold file, including under the npm launcher. Empty sessions without saved events reopen as shells. |
| OpenCode | Explicit `opencode --session ses_…` or `-s` argument. The shared service does not identify the active tab. Switching tabs can leave the launch ID stale. |
| Codex, Claude Code, Gemini CLI | Experimental. SessionStart hook, recognizable open session file or explicit resume UUID |

For a CLI with a SessionStart command hook that passes JSON containing
`session_id` on standard input, set its command to `danksession session-hook codex`,
`danksession session-hook claude` or `danksession session-hook gemini`.
The hook records the agent PID and process start time in the runtime
directory so concurrent sessions in the same project stay distinct.

The launcher uses fixed resume arguments and validates the ID. It never
replays arbitrary command lines, permission flags or unfinished requests.
Without a usable ID or installed agent, it opens a shell. If the directory
has disappeared it uses the terminal's default directory. Agents can still
reject expired or deleted conversations. Use `danksession restore --previous
--dry-run` after login to see the planned launches. `--no-launch` only
repositions matching terminals.

## State files

The default state path is `~/.local/state/danksession/last.json`. Files are
written atomically with mode `0600`. Window titles are excluded unless
explicitly enabled.

At the first daemon start in each compositor session, the incoming snapshot is
retained as `last.json.previous`. Automatic restoration is attempted only once
per compositor session; restarting the daemon does not repeat it. Shutdown
retains the last completed capture. Capture and restore commands are mutually
exclusive, including commands started by the widget while the daemon is
running. See [ADR-004](adr/ADR-004-private-versioned-state.md).

## How restoration works

Restoration applies current exclusions to older snapshots, skips disconnected
outputs, and uses scrolling layout commands only on scrolling workspaces.
Background mode uses addressed swaps and pixel resizes as windows appear.
Use `--background=false` for foreground restoration with staging. A failed
staging operation attempts to return every staged window and restores the
prior focus; recovery failures are reported.

## Restore limitations

Scrolling column widths are read directly from Hyprland's Lua layout state,
including custom mouse-resized widths. Geometry-based width estimation remains
a fallback when a window has no available layout state; centering is still
inferred from visible geometry. In foreground mode, stacked row heights are restored through
Hyprland's tiled resize API, subject to application minimum sizes and
available output space.

- Workspaces containing unsaved tiled windows are not reconstructed.
- Non-scrolling tiled layouts do not yet support size restoration.
- Multi-window matching uses application identity and optional titles; the
  application is responsible for reopening its own documents and tabs.
- Other compositors are not supported yet.

A successful unit test suite is not a substitute for testing a complete
logout/login restore on the target compositor. Keep automatic restoration
disabled until that test passes.
