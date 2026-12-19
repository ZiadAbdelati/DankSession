# DankSession

DankSession saves and restores application windows across Hyprland outputs
and workspaces. The Go command-line tool works on its own and also powers the
optional [DankMaterialShell](https://github.com/AvengeMedia/DankMaterialShell)
widget.

## What this fork changes

This fork of [alcxyz/DankSession](https://github.com/alcxyz/DankSession) adds
support for sessions that use left-to-right scrolling on one output and
right-to-left scrolling on another. It was motivated by a setup where DP-1
scrolls right-to-left with
[hypr-scrolling-rtl](https://github.com/ZiadAbdelati/hypr-scrolling-rtl)
and DP-2 scrolls left-to-right.

Capture records Hyprland's native column order and the window order inside
each column. Sorting by screen coordinates reversed the saved order on DP-1.
Restore checks where Hyprland inserted each window and reorders columns.
The optional foreground mode also rebuilds stacks in their saved order. The restore
uses the direction already configured on each workspace.

If you used upstream DankSession, capture a new snapshot from your arranged
desktop to record native scrolling order for right-to-left workspaces. The
fork can still read existing snapshots.

This fork can also [restore terminal directories and agent sessions](docs/configuration.md#terminal-sessions).
Two terminals in the same project may be working on different conversations.
With `"terminal": true` on a launch rule, DankSession records the working
directory and looks for a conversation ID tied to each foreground process.
It can reopen an identified session without sending a prompt. With Fish as your
default shell, restored agents inherit your terminal theme and return to
a shell prompt on exit. Capture once after enabling the rule to save this metadata.

The fork builds on upstream's window matching, application relaunch, floating
geometry, and scrolling size restoration. It covers regular workspaces, with
tiled window sizes supported on the scrolling layout. Saved viewport
information is limited to a centered-column hint.

Background restore moves, orders and sizes ready windows while slower
apps are starting. It checks again when new windows arrive and retries
partial resizes while they are getting closer to the saved width. Similar
windows from the same app may wait for their siblings before moving to
avoid mixing them up. Missing apps without a submitted launch no longer
keep the command waiting.

When a window fails to reopen, restore lists its slot in `missingSlots`.
On scrolling workspaces with one window per column and native order data,
restore still sorts the matched windows in place. Extra windows keep their
column positions. For example, if you run `danksession restore --previous`
from a new tiled terminal in column zero, that terminal stays there. The
first saved window goes immediately after it and becomes leftmost when you
close the launcher. Earlier builds skipped ordering the whole workspace
whenever that extra terminal was present.

Incomplete layouts with stacks or unavailable column data
report `skip-order` to avoid breaking up a stack.

Chrome manages its own tabs. For automatic recovery after an unclean exit,
a Chrome launch rule can use
`["google-chrome-stable", "--restore-last-session", "--hide-crash-restore-bubble"]`.
This skips Chrome's crash recovery prompt, so a tab that caused a crash
could reopen. The flags apply when starting a fresh browser process.
DankSession does not record URLs.

![DankSession showing saved windows, workspaces, and restore actions](assets/screenshot.png)

## What you get

- **A saved snapshot of your desktop**, captured on window events and on a
  timer by a service that survives DMS restarts.
- **Preview before you act.** The CLI and widget show what a restore would launch,
  move, or skip without touching the desktop.
- **Restore on demand or after login.** Configured applications relaunch in
  their own systemd user services; already-running windows are placed back.
- **Scrolling-layout aware.** Native column widths and stacked window order
  are captured from Hyprland. Stacked heights are restored with tiled resize.
- **Explicit and private.** Launch rules select apps and opt terminals into
  supported agent resume commands. Snapshots stay in local state with
  owner-only permissions.

Automatic saving is on by default; automatic restoration is opt-in.
Applications remain responsible for restoring their own documents and tabs.
The similarly named
[DMS Sessionizer](https://github.com/leonardofranco01/dms-sessionizer) handles
tmux project switching instead of desktop windows.

## Requirements

Hyprland with Lua IPC, `hyprctl`, and the `danksession` binary. The native
scrolling metadata used by this fork is available in Hyprland 0.57.2.
Relaunching applications needs systemd 254 or newer. The widget requires
DankMaterialShell.

## Install

### Manual recovery after login

The daemon keeps the incoming snapshot in `last.json.previous` before it
starts saving the new desktop. Plain `restore` reads the current autosave,
which may contain only the terminal you just opened. To recover the session
from before a reboot, use:

```sh
danksession restore --previous --dry-run
danksession restore --previous
```

Configure [launch rules](docs/configuration.md#application-rules) for the
apps you want to reopen. This fork also applies new rules to previously
unconfigured windows and supports `"launchPerWindow": true` for terminals.

### Background restore

Background mode is the default for manual and automatic restore.
Use `danksession restore --previous` after login. The existing
`--background` flag still works.

Hyprland launches apps in systemd user scopes with initial focus disabled
and silent placement on numbered workspaces. DankSession uses targeted
moves, swaps and pixel resizes without cycling focus, centering columns or
returning to the previously active workspaces. The command still waits
for apps to open. Add `--no-launch` to arrange only existing windows.

Background mode handles native scrolling layouts with one window per
column. It skips rebuilding stacks and relocating visible workspaces to
other monitors. Hyprland may clamp offscreen widths. Windows opening on
a visible workspace can still shift its contents, and apps that reuse
an existing process may request focus independently. Use
`danksession restore --previous --background=false` for stacks, saved
column fractions and saved focus. That mode can switch workspaces.

### Command line

Build from the fork with Go 1.24 or newer.

```sh
git clone https://github.com/ZiadAbdelati/DankSession.git
cd DankSession
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/danksession" ./cmd/danksession
```

With `~/.local/bin` in your `PATH`, save and preview your current session.

```sh
danksession capture
danksession restore --dry-run
danksession restore --no-launch
```

The final command restores already-running windows. To relaunch missing
applications, add their launch rules in `~/.config/danksession/config.json`
and run `danksession restore`. See the [application rules](docs/configuration.md#application-rules)
and [CLI reference](docs/cli.md).

### Automatic capture with systemd

Create `~/.config/systemd/user/danksession.service`:

```ini
[Unit]
Description=Capture and restore the DankSession desktop state
PartOf=graphical-session.target

[Service]
ExecStart=%h/.local/bin/danksession daemon
Restart=on-failure
RestartSec=2

[Install]
WantedBy=graphical-session.target
```

Then run `systemctl --user daemon-reload` and
`systemctl --user enable --now danksession.service`. Your graphical session
must activate `graphical-session.target` and provide Hyprland's environment
to the systemd user manager. The daemon saves every 60 seconds by default
and also saves after relevant desktop events.

### Optional DMS widget with Nix / Home Manager

```nix
inputs.danksession.url = "github:ZiadAbdelati/DankSession";
```

```nix
{ inputs, pkgs, ... }: {
  imports = [ inputs.danksession.homeManagerModules.default ];

  services.dankSession = {
    enable = true;
    package = inputs.danksession.packages.${pkgs.stdenv.hostPlatform.system}.default;
    autoStart = true;
  };

  # Use the plugin files staged beside the same helper build.
  programs.dank-material-shell.plugins.dankSession = {
    enable = true;
    src = "${inputs.danksession.packages.${pkgs.stdenv.hostPlatform.system}.default}/share/dms-plugins/DankSession";
  };
}
```

The service starts with the next graphical session. `autoStart` defaults to
`false` so installing the module does not silently enable restoration.

### Optional DMS widget with manual packaging

Package the backend and widget together (Go 1.24 or newer and Python 3):

```sh
git clone https://github.com/ZiadAbdelati/DankSession.git
cd DankSession
python3 scripts/package.py --output dist/dev
install -Dm755 dist/dev/bin/danksession "$HOME/.local/bin/danksession"
mkdir -p "$HOME/.config/DankMaterialShell/plugins/DankSession"
cp -R dist/dev/share/dms-plugins/DankSession/. \
  "$HOME/.config/DankMaterialShell/plugins/DankSession/"
```

Start the [same user service](#automatic-capture-with-systemd) for the backend.
Ensure `~/.local/bin` is in DMS's `PATH`.

## First run with the DMS widget

1. Enable DankSession in DMS plugin settings and add it to your bar.
2. Check `danksession status` reports `daemonRunning: true`.
3. List the applications you want relaunched in
   `~/.config/danksession/config.json`
   (see [Application rules](docs/configuration.md#application-rules)).
4. Click **Preview** in the widget and confirm it launches and places what
   you expect.
5. Only then enable **Restore after login** in plugin settings, and test a
   full logout/login on your compositor.

## Learn more

| Topic | Read |
|---|---|
| Bar icon, popout, settings, application exclusions, reloading after updates | [docs/widget.md](docs/widget.md) |
| Application rules, state files, how restoration works, restore limitations | [docs/configuration.md](docs/configuration.md) |
| Command-line reference | [docs/cli.md](docs/cli.md) |
| Design decisions | [docs/adr/README.md](docs/adr/README.md) |
| Development, versioning, and QA checks | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Changes per version | [CHANGELOG.md](CHANGELOG.md) |

## License

[MIT](LICENSE)

## Build identity

The tracked `plugin.json` remains a release version. Development packages stamp
`X.Y.Z-dev.<commit>` (plus `.dirty` for local changes) into both the helper and
the installed manifest. Build them with:

```sh
python3 scripts/package.py --output dist/dev
```

Install `dist/dev/bin/danksession` and use
`dist/dev/share/dms-plugins/DankSession` as the DMS plugin directory. In Nix,
use `packages.<system>.default` and its `share/dms-plugins/DankSession`
subdirectory, passing the source revision when using `callPackage`.

Release packages use the stable version: manual `--release` requires a clean
checkout at the manifest's `vX.Y.Z` tag; use `#release` with a published tag for
Nix release builds. Source-only Nix imports use a public-source fingerprint;
manual archives without Git metadata are labelled `dev.unknown`. Direct
`go build` identifies the helper's commit but does not stage a DMS manifest.
