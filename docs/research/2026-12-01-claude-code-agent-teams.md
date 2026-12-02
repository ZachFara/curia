# Claude Code Agent Teams

Researched 2026-12-01. A subagent read https://code.claude.com/docs/en/agent-teams.md through a summarizing fetch tool. The Curia side was checked against `main` at d60b756. No team was run for this note.

## What Agent Teams is

- **Status.** Experimental and off by default. Turn it on with `CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1` in the shell or under `env` in settings.json. It only works in interactive sessions; `-p` and Agent SDK runs don't spawn teammates.
- **Lead and teammates.** The session that makes the team is its lead for life. Teammates are separate Claude Code instances, each with its own context. They get the spawn prompt and the project context (CLAUDE.md, MCP, skills), but not the lead's history.
- **Shared task list.** Tasks are pending, in progress or completed, and can depend on each other. Teammates claim unblocked tasks themselves under a file lock, or the lead assigns them.
- **Messaging.** Each agent has a mailbox file under `~/.claude/teams/{team}/inboxes/`. Teammates message each other by name, and the user can message any teammate.
- **Display.** In-process by default, shown in an agent panel inside the lead. Split panes need tmux or iTerm2 and are set with `teammateMode` or `--teammate-mode`.
- **Hooks.** `TeammateIdle`, `TaskCreated` and `TaskCompleted`. Exit code 2 sends feedback and keeps the teammate working, or blocks the change.
- **Permissions.** Teammates run under the lead's mode and rules, and their prompts show in the lead. A mode can't be set per teammate at spawn.
- **Limits.** `/resume` and `/rewind` don't bring back in-process teammates. One team per session, and no nested teams. Shutdown can be slow, and task status can lag.
- **Missing.** There is no dashboard; the agent panel is the only overview. Human checkpoints are permission prompts and direct messages. The page doesn't mention Remote Control or cloud sessions.

## What Curia already does with teams

Built in Plan 3. See decision `docs/decisions/0019-teams-read-from-claude-codes-config.md` and Rulings 98 and 115 in `PROGRESS.md`.

- **Reads membership** from `~/.claude/teams/session-<8 hex>/config.json` (`internal/team`). The parser was built against a config captured on Claude Code 2.1.325 (`internal/team/testdata/config-captured.json`).
- **Matches teammates by tmux pane** (`team.Assign`). A match counts only when the teammate is in the lead's window and has no task or the lead's task.
- **The tmux dashboard groups a team** as one unit, ranked by its worst member (`fleet.Units`).
- **Only the lead may raise decision tickets** (`ask_lead`). Teammates take the lead's task. Routing, auto-continue, scheduled messages and restore all treat teammates differently.

## Gaps

1. **In-process teammates are invisible.** In-process is now the default, and those teammates have no pane, so `team.Assign` matches none of them. (The captured config already shows `backendType: "in-process"` on the lead.)
2. **The web app and Curia.app don't show teams.** The Overview floor and the sessions table list sessions only. Sub-agents get rows under their session, but teammates don't.
3. **The team's task list and mailboxes aren't read.** Curia doesn't see what each teammate claimed or the messages between them.
4. **The new hooks are unused.** `TeammateIdle`, `TaskCreated` and `TaskCompleted` could feed Curia's timeline and inbox, and `TaskCompleted` exit 2 could act as a review gate.
5. **Only the CLI can start a team.** `curia spawn --team` and `curia launch --team` set it up, but Curia.app's New session page has no such option.

Tickets (Cairn, Consideration): MIT-610 for gaps 1 and 3, MIT-611 for gaps 2 and 5, MIT-612 for gap 4.
