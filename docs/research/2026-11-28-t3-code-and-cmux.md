# T3 Code and cmux: what they have that Curia does not

Researched 2026-11-28 by two subagents reading public pages (READMEs, docs, changelogs, release notes). Pages were read through a summarizing fetch tool, not raw, and nothing here was checked by hand. The subagents compared against Curia as of Plan 5; the notes below correct that against `main` at 49e50ea (Plan 6).

## Curia, for reference

A tmux-based terminal tool in one Go binary: a dashboard and badge over many Claude Code sessions with needs-you ordering; decision tickets through an MCP server with precedent search; a task backlog with `curia spawn` into git worktrees; pause, resume and clean; a review queue with approve (merge or PR) and request changes; natural-language message routing (`curia say`); Agent Teams as one unit; cost, usage and forecast; ntfy push and `curia serve` for answering from a phone; `curia restore`; Obsidian and Agent Commons exports; read-only Linear import; Codex as a second agent. Plan 6 adds an inbox, agent detail, a timeline and decision log, activity time, layered settings, CPU and memory per agent, permission modes (`normal`, `edits`, `away`, `bypass`) and away, scheduled messages, auto-spawn, an agent `file_task` tool, and a small phone web page (decision 0036). Decision 0044 makes that page a full read-write web app.

## T3 Code

Open source (MIT), from Ping Labs, https://github.com/pingdotgg/t3code. A control surface over agents you already pay for. Clients: desktop (Electron), web (app.t3.codes), iOS and Android, and a `t3` CLI. The README calls it early stage. Version seen: nightly 0.1.14-nightly.20261128.5399, with no stable tag on the page.

### Has, and Curia lacks

| Feature | What it does | Source |
| --- | --- | --- |
| Desktop GUI, web app, native phone apps | Full chat UI. The phone approves steps, reviews PRs and steers threads. | README; docs/user/faq.md |
| Remote access (T3 Connect, LAN, Tailscale, NetBird) | `t3 up` on a host, then connect from anywhere. Overlaps Curia's planned web app. | docs/user/remote-access.md (linked, not fetched); faq.md |
| Many more agents | Cursor, OpenCode, Grok Build, Antigravity, Kiro, Pi, Muse Code, fx, any ACP agent. | README |
| Switch model mid-thread, agent-to-agent handoff | Claude can pass work to Codex inside one thread. | README |
| Permission modes per thread | Supervised, Auto-accept edits, Auto, Full access; admin policy can limit them. | docs/user/permission-modes.md |
| Git hook push approval | Asks before an agent push that would run local hooks. | permission-modes.md |
| One-button PR workflow | Commit, push and open a PR with AI-written commit and PR text. | docs/user/source-control.md |
| PR review UI | Diffs, comments, checks, reviewers; line comments stay local until submitted; saved filters and viewed marks. | source-control.md |
| PR review guides (beta) | An agent writes an ordered tour of a PR. | source-control.md |
| PR watch mode | Polls every 2 minutes and wakes the agent on checks, comments, conflicts or merge. | source-control.md |
| Auto-merge, stacked PRs | Merge or rebase stacks. | source-control.md |
| Many git hosts | GitHub, GitLab, Forgejo/Gitea, Bitbucket, Azure DevOps and others. | source-control.md |
| Read-write issue trackers | Browse, comment and transition issues in GitHub, GitLab, Azure DevOps, Forgejo, Linear and Jira Cloud, and link them to threads. | source-control.md; releases |
| Per-turn diffs, branch comparison, commits view | Diff of each agent turn and of all changes against base. | source-control.md |
| Project setup | Create, clone or publish a repo; multi-repo projects. | source-control.md |
| Outside agents over MCP and `t3 thread` CLI | Other agents launch, message and stop threads; webhooks for events. | docs/user/outside-agents.md |
| Custom provider instances, multiple accounts | API-key or OpenRouter endpoints; separate work and personal accounts; pooled limits via a CLIProxyAPI hub. | faq.md |
| Voice input | On-device speech on iOS, Android and macOS 26+. | faq.md |
| File and browser panels | Files panel and downloads; Browser panel with Basic Auth; previews. | releases (nightly 5345, 5359) |
| Composer extras | Draw on image attachments, attach a folder, plain-text mode. | releases (nightly 5385, 5399) |
| Snooze, task list view, machine warnings | Per-thread snooze; CPU, memory and disk warnings. | releases (nightly 5372, 5385) |
| Worktree auto-cleanup, rewind | Cleanup setting or "Delete now"; Codex rewind mentioned in release notes only. | faq.md; releases |
| Localization, spellcheck | UI languages. | releases |

### Both have

Many Claude Code and Codex sessions with a worktree per thread; phone approval (T3 native apps, Curia ntfy and `curia serve`); diff review then commit, push and PR; worktree cleanup; subagents shown inside the parent (Curia's Agent Teams unit is similar, not identical); a usage display (T3's is basic, with no cost forecast found); a Linear connection (T3 read-write, Curia read-only).

### Not verified

- `docs/user/remote-access.md` and `install.md` were not fetched.
- Only the first 100k of 170k characters of the releases page were read.
- Release items come from nightly builds and may not be in a stable release.
- Not seen in the pages read, which is not proof of absence: needs-you ordering, a decision-ticket equivalent, precedent search, a message router, cost forecast depth, Obsidian export.
- "Performance" is a marketing claim only. Auto-generated secondary sources (aitoolly.com) were not used.

## cmux

Open source (GPL-3.0), manaflow-ai, https://github.com/manaflow-ai/cmux. A native Swift/AppKit macOS terminal built on Ghostty, for running many coding agents. Version verified: 0.65.2.2 (2026-10-27), per https://cmux.com/docs/changelog.md. The GitHub Releases page showed only nightlies. There is a paid cmux Pro tier (cloud VMs, iOS app, "cmux AI"). Most of its features are terminal-app features; whether Curia should have them is a separate call, because Curia is tmux-based and not a terminal emulator.

### Has, and Curia lacks

| Feature | What it does | Source |
| --- | --- | --- |
| Notification rings and panel | Blue ring on a pane and lit tab when an agent needs input; panel of pending alerts; jump to latest unread. | README |
| Alerts from OSC 9/99/777, `cmux notify`, hooks | Any program can raise an alert. | README |
| Sidebar metadata per workspace | Git branch, PR status, cwd, listening ports and latest notification text. | README |
| Program status protocol (OSC 7501), `cmux-events` stream | Programs report idle, working, blocked, done or error; published as `program_status.changed` events. | changelog 0.65.1 |
| Scriptable built-in browser | Browser split beside the terminal; snapshots, element refs, click, fill, eval, console, devtools. | README |
| Browser import | Cookies, history and sessions from Chrome, Firefox, Arc and 20+ others. | README |
| Click by Hint (beta) | Keyboard labels for sidebar rows and browser elements. | changelog 0.65.1 |
| Splits, auto-layout pane, drag tabs, floating panes | Native pane management. | README; changelog 0.65.0 |
| Agents over SSH | `cmux ssh` workspaces; sidebar shows Running, Needs input or Idle for remote agents. | changelog 0.65.0 |
| `cmux session move` | Moves a stopped Claude session (transcript, memory, git tree) between your Mac and an SSH host. | changelog 0.65.0 |
| Remote tmux and zellij | `ssh-tmux`, `mosh-tmux`, `local-tmux`, `local-zellij`, EternalTerminal (beta). | README; changelog 0.65.1 |
| Predictive local echo | Typed characters appear at once over slow links. | changelog 0.65.0 |
| Cloud VMs (beta), My Devices | Cloud workspaces; opt-in discovery of your other Macs, opened as mirrors. | changelog 0.65.0 |
| iOS app (beta) | Agent feed with replies, E2E-encrypted push, direct SSH, pairing. | README; changelog 0.65.0 |
| Agent hibernate and wake, `cmux agent message` inbox | Per-agent control and a message inbox. Partly overlaps `curia say` and pause/resume. | changelog 0.65.0 |
| Auto-continue on retryable errors | Agents stopped by capacity or dropped connections resume on their own (toggle). | changelog 0.65.0 |
| Prompt markers, scrollback search | A scrollbar mark per submitted prompt; global search across scrollback and open Claude and Codex sessions. | changelog 0.65.0, 0.65.1 |
| Conversations sidebar (beta) | Lists live and past agent sessions across providers. | changelog 0.65.0 |
| Hooks setup for many agents | `cmux hooks setup`; resume for Claude, Codex, Gemini, OpenCode, Cursor CLI, Copilot and others. | search excerpt; README |
| Custom commands and sidebars | Project actions in `cmux.json`; sidebar template gallery. | README; changelog 0.65.0 |
| Config and terminal import | iTerm2, Alacritty, Kitty, WezTerm and Warp import; theme picker; `config doctor`. | changelog 0.65.0 |
| Agent skills | A cmux-skills repository. | README |
| Terminal conveniences | Markdown viewer for paths, password-lock badge, paste-last-screenshot, drag-and-drop image upload over scp. | changelogs; README |
| Packaging | Shell completions (zsh, bash, fish), Sparkle auto-update, Homebrew cask. | README |
| `cmux pr`, `cmux current` | Attach a PR link to a workspace; list workspaces, agents and PRs. | changelog 0.65.0 |

### Both have, or close

Many agents in one view with a needs-input state and jump to the waiting one; Claude Code Teams (`cmux claude-teams`; Curia shows Agent Teams as a unit); crash restore through Claude resume (`cmux session restore`, `curia restore`); a CLI agents can drive (Curia's MCP decision tickets are richer than anything found in cmux); phone push and a phone client; Codex support; tmux integration.

### Not verified

- Worktrees: no cmux worktree feature appeared in any page read, but the docs site was not fetched.
- Cost or usage tracking, a review or diff queue, decision tickets, a task backlog, Obsidian or Linear export: none appeared in the pages read. That is absence in what was read, not proof.
- "cmux AI" and "cmux NEXT" (chat renderer, agent chat panes) are mentioned only in release notes and Pro marketing; what they do is unclear.
- The changelog fetch covered only the first 100k of 520k characters, so versions older than 0.65.0 were not read. The 0.65.0 note was cut off partway through its Fixed section.
- Windows and Linux "computer use" appeared only as a PR title, without context.

## Candidates for Curia

Ordered by how much they fit what Curia already is. None is decided.

1. **PR watch mode and one-button PR creation** (T3). Curia has `--pr`, and the review queue already tracks tasks.
2. ~~Per-thread permission modes~~ (T3). Plan 6 already has per-session modes (`curia mode`); not a roadmap task.
3. **Auto-continue on retryable errors** (cmux). Small, and Curia already sees hook events.
4. **Sidebar metadata** (cmux): branch, PR status and ports per row, in the dashboard and in the web app (decision 0044).
5. **More agents** (both). Wide surface; later.
