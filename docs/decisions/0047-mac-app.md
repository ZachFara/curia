# 0047. Curia.app: a WebKit window around the web UI

Status: proposed (Cairn MIT-413, owner: "make it its own app too ... re-use as much as possible"). Builds on 0044 and 0045 (the web app). Needs `curia web --url-only` (MIT-412) on main before the app can start a real server.

## Decision

- **One window, no second UI.** `macos/Curia.swift` (AppKit and WebKit, one file, no dependencies, no Xcode project, macOS 13+) loads the login URL that `curia web --url-only` prints in a `WKWebView`. Every screen is the web app's own; the app implements none.
- **The contract.** `curia web --url-only` starts `curia serve` if it is not running, prints exactly one line (a one-time login URL), and exits 0. On failure it exits non-zero and writes the reason to stderr; the app shows that text in the window.
- **Launch.** The command runs through `/bin/zsh -lc` so PATH has curia, tmux and git. `CURIA_BIN`, when set, names the binary to run (tests).
- **Links.** Same scheme, host and port stay in the window; any other web link opens in the default browser. `target=_blank` follows the same rule.
- **Quitting** leaves `curia serve` running (a `shortcut:` comment in the source says when to change it).
- **Build.** `scripts/mac-app.sh` runs `swiftc -O`, copies `macos/Info.plist`, signs ad hoc (`codesign -s -`) and installs to `~/Applications/Curia.app`. `INSTALL=0` skips the install. `make mac-app` runs it.

## Why

- **WebKit over Tauri.** Tauri would add a Rust workspace and a node toolchain to a Go repository, for the same window.
- **Ad-hoc signing.** There is no signing identity on the owner's Mac. The first open shows Gatekeeper's warning; the owner allows it once in System Settings.

## Consequences

- `macos` is an allowed top-level directory in `scripts/check-layout.sh`.
- The app holds no state of its own; the frame is remembered by AppKit (`setFrameAutosaveName`).

## Amendment (2026-11-28): the app and the user guard

`curia web` is user-only, and the guard requires a controlling terminal, which an app opened from Finder never has, so the first build could not log in. Owner's choice: `curia web --url-only` whose parent chain (up to three processes) includes `.../Curia.app/Contents/MacOS/Curia` skips only the terminal check; the agent-environment and ancestry checks still run (`userOnlyNoTerminal`, shared with the detached serve). An agent that launches the app gets nothing, since the link is loaded in the app's own window. The app is recognised by path, which a same-user process could imitate; that is within the guard's stated limit (README, "What the user guard does and does not do"). The app also appends `${GOBIN:-${GOPATH:-$HOME/go}/bin}` to the login shell's PATH, because a login shell skips `~/.zshrc`.
