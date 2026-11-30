#!/usr/bin/env bash
# Browser harness (docs/harness.md): `harness.sh start` builds curia, seeds a
# throwaway Curia on a private tmux server and serves it to a browser (ttyd for
# the dashboard, `curia serve` for the web page); `harness.sh stop` removes it.
# Nothing here reads or writes the real HOME, config, database or tmux server.
set -euo pipefail

W=${CURIA_HARNESS_DIR:-/tmp/curia-harness} # short: a unix socket path holds ~100 bytes
SOCK=curia-harness
TTYD=${TTYD:-/opt/homebrew/bin/ttyd}
TTYD_PORT=${CURIA_HARNESS_TTYD_PORT:-17681}
WEB_PORT=${CURIA_HARNESS_WEB_PORT:-18787}
ROOT=$(cd "$(dirname "$0")/.." && pwd)

# Every child gets exactly this environment, never the caller's.
E=(env -i PATH="$W/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin" HOME="$W/home" CURIA_DB="$W/c.db"
	TMUX_TMPDIR="$W/tmux" LANG=en_US.UTF-8 TERM=xterm-256color
	GIT_CONFIG_NOSYSTEM=1 GIT_AUTHOR_NAME=h GIT_AUTHOR_EMAIL=h@h GIT_COMMITTER_NAME=h GIT_COMMITTER_EMAIL=h@h)
tmx() { "${E[@]}" tmux -L "$SOCK" -f /dev/null "$@"; }

# reap kills the monitor (and any other process) the harness started: only
# those whose executable is the harness's own $W/bin/curia, never an installed curia.
reap() { pkill -f -- "^$W/bin/curia " 2>/dev/null || true; }

stop() {
	reap
	if [[ -f $W/ttyd.pid ]]; then kill "$(cat "$W/ttyd.pid")" 2>/dev/null || true; fi
	if [[ -d $W/tmux ]]; then tmx kill-server 2>/dev/null || true; fi # also ends curia serve
	rm -rf "$W"
	echo "harness stopped"
}

# term runs a user-only command in a window of the private server (a tmux
# window counts as the user's terminal) and prints its output; fails if it does.
term() {
	rm -f "$W/rc" "$W/out"
	tmx new-window -d -t h -c "$W/repos" -- "$W/bin/term.sh" "$@"
	local i
	for ((i = 0; i < 300; i++)); do [[ -f $W/rc ]] && break; sleep 0.1; done
	[[ -f $W/rc ]] || { echo "timed out: $*" >&2; return 1; }
	cat "$W/out"
	[[ $(cat "$W/rc") == 0 ]] || { echo "failed: $*" >&2; return 1; }
}

# hook sends one Claude Code hook event for the session in a pane.
hook() { # pane event json-fields (after session_id and cwd)
	local pane=$1 ev=$2 sid=$3 cwd=$4 extra=${5:-}
	printf '{"session_id":"%s","cwd":"%s","hook_event_name":"%s"%s}' "$sid" "$cwd" "$ev" "$extra" |
		"${E[@]}" TMUX="$TMUXV" TMUX_PANE="$pane" curia hook "$ev"
}

# mcp calls one tool of `curia mcp` as the agent in a pane.
mcp() { # pane cwd tool json-arguments
	printf '%s\n' \
		'{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.329"}}}' \
		'{"jsonrpc":"2.0","method":"notifications/initialized"}' \
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"$3\",\"arguments\":$4}}" |
		(cd "$2" && "${E[@]}" TMUX="$TMUXV" TMUX_PANE="$1" curia mcp) >/dev/null
}

# agent opens a window running Claude Code's empty prompt and returns its pane.
agent() { # name cwd [screen-file]
	tmx new-window -d -P -F '#{pane_id}' -t h -n "$1" -c "$2" -- "$W/bin/pane.sh" ${3:+"$3"}
}

start() {
	[[ ! -e $W ]] || { echo "already started ($W exists); run: $0 stop" >&2; exit 1; }
	reap # a monitor a crashed run left behind (W is gone, so nothing live is hit)
	for t in tmux git "$TTYD" curl; do command -v "$t" >/dev/null || { echo "missing: $t" >&2; exit 1; }; done
	mkdir -p "$W"/{bin,home,tmux,repos}
	trap 'echo "start failed; cleaning up" >&2; stop' ERR
	(cd "$ROOT" && go build -buildvcs=false -o "$W/bin/curia" ./cmd/curia)
	cp "$ROOT/testdata/tasks/claude-stub.sh" "$W/bin/claude"
	cp "$ROOT/testdata/tasks/router-envelope.json" "$W/bin/"
	cp "$ROOT/testdata/transcripts/code-demo.jsonl" "$W/code-demo.jsonl" # the conversation /code shows for session billing
	mkdir -p "$W/subagents" # beside it: the transcript of billing's sub-agent aharness1
	cp "$ROOT/testdata/transcripts/code-demo-subagent.jsonl" "$W/subagents/agent-aharness1.jsonl"
	chmod +x "$W/bin/claude"
	# pane.sh draws the empty prompt and waits; term.sh runs a command and records its output and exit code.
	cat >"$W/bin/pane.sh" <<'SH'
#!/bin/sh
cat "${1:-$(dirname "$0")/screen.txt}"
exec sleep 100000
SH
	cat >"$W/bin/term.sh" <<'SH'
#!/bin/sh
unset TMUX_PANE
w=$(dirname "$0")/..
"$@" >"$w/out" 2>&1
echo $? >"$w/rc"
SH
	chmod +x "$W/bin/pane.sh" "$W/bin/term.sh"
	# Claude Code's empty prompt, the screen Curia types answers into.
	# A permission dialog, as Claude Code draws it (internal/deliver/testdata/prompt/lc2-dialog-permission.txt).
	printf ' Create file\n hello.txt\n Do you want to create hello.txt?\n ❯ 1. Yes\n   2. Yes, and switch to accept edits (auto-approve file edits and common file commands) for this session (shift+tab)\n   3. No\n\n Esc to cancel · Tab to amend\n' >"$W/bin/dialog.txt"
	printf '✻ Cooked for 7s\n\n%s\n❯ \n%s\n  ⏵⏵ auto mode on (shift+tab to cycle)\n' \
		"$(printf '─%.0s' {1..80})" "$(printf '─%.0s' {1..80})" >"$W/bin/screen.txt"
	mkdir -p "$W/home/.config/curia"
	cat >"$W/home/.config/curia/config.toml" <<TOML
[serve]
public_url = "http://127.0.0.1:$WEB_PORT"
web = true
web_write = true
TOML
	for r in api-server web-app; do
		"${E[@]}" git init -q -b main "$W/repos/$r"
		"${E[@]}" git -C "$W/repos/$r" commit -q --allow-empty -m "initial commit"
	done

	# The private server: session h (windows are agents), session svc (serve).
	tmx new-session -d -s h -n shell -x 200 -y 50 -c "$W/repos" -- "$W/bin/pane.sh"
	TMUXV=$(tmx display-message -p -t h '#{socket_path},#{pid},0')
	term curia install >/dev/null
	tmx source-file "$W/home/.tmux.conf"

	# Tasks in several statuses: backlog, ready, running (T-3), review (T-4), dropped later from the web page.
	local api=$W/repos/api-server web=$W/repos/web-app
	echo "Limit login to 5 tries a minute." >"$W/body.txt"
	term curia task add "Add a rate limiter to login" --repo "$api" --body "$W/body.txt" >/dev/null
	term curia task add "Document the webhook format" --repo "$web" >/dev/null
	term curia task add "Fix the auth refresh" --repo "$api" --budget 5 >/dev/null
	term curia task add "Add request logging" --repo "$web" --priority P1 >/dev/null
	term curia task ready T-2 >/dev/null
	term curia task ready T-3 >/dev/null
	term curia task ready T-4 >/dev/null
	term curia spawn T-3 >/dev/null
	term curia spawn T-4 >/dev/null
	local p4
	p4=$(tmx list-panes -a -F '#{pane_id} #{window_name}' | awk '/T-4/{print $1}')
	# T-4 finishes: a commit, then complete_task opens a review.
	local wt4
	wt4=$(find "$W/repos/.curia-worktrees" -maxdepth 1 -name "*T-4*")
	echo "request logging" >"$wt4/logging.txt"
	"${E[@]}" git -C "$wt4" add logging.txt
	"${E[@]}" git -C "$wt4" commit -q -m "Add request logging"
	mcp "$p4" "$wt4" complete_task '{"summary":"Added request logging to every route.","tests_status":"passed"}'

	# Plain sessions in each state, and decision tickets.
	local pa pb pc
	pa=$(agent billing "$api"); pb=$(agent docs "$web"); pc=$(agent infra "$api" "$W/bin/dialog.txt")
	hook "$pa" SessionStart 11111111-1111-4111-8111-111111111111 "$api" ',"source":"startup","transcript_path":"'"$W"'/code-demo.jsonl"'
	hook "$pb" SessionStart 22222222-2222-4222-8222-222222222222 "$web" ',"source":"startup"'
	hook "$pc" SessionStart 33333333-3333-4333-8333-333333333333 "$api" ',"source":"startup"'
	hook "$pa" PreToolUse 11111111-1111-4111-8111-111111111111 "$api" ',"permission_mode":"default","tool_name":"Task","tool_use_id":"aharness1","tool_input":{"subagent_type":"general-purpose","description":"Review the limiter for races","prompt":"Check limiter.go"}'
	hook "$pa" PreToolUse 11111111-1111-4111-8111-111111111111 "$api" ',"permission_mode":"default","tool_name":"Edit","tool_input":{"file_path":"x.go","old_string":"a","new_string":"b"}'
	mcp "$pa" "$api" request_decision '{"question":"Which log format should the worker use?","options":[{"key":"A","label":"JSON lines"},{"key":"B","label":"logfmt"}],"recommendation":"A","rationale":"Easier to parse.","reversibility":"cheap","mode":"assume","assumption":"The worker writes JSON lines."}'
	term curia decide D-1 --option A --reason "Seeded answer, for the decision log" >/dev/null
	mcp "$pb" "$web" request_decision '{"question":"Store webhook events in Postgres or Redis?","context":"Each delivery must be kept so a failed one can be replayed.","options":[{"key":"A","label":"Postgres table","tradeoffs":"Durable and queryable"},{"key":"B","label":"Redis stream","tradeoffs":"Fast, but needs a second store"}],"recommendation":"A","rationale":"We already run Postgres.","reversibility":"costly","mode":"blocking"}'
	hook "$pb" Stop 22222222-2222-4222-8222-222222222222 "$web" ',"permission_mode":"default","stop_hook_active":false,"last_assistant_message":"I raised a decision and will wait."'
	mcp "$pc" "$api" request_decision '{"question":"Drop the legacy billing tables now?","options":[{"key":"A","label":"Drop now"},{"key":"B","label":"Keep one release"}],"recommendation":"B","rationale":"Dropping cannot be undone.","reversibility":"irreversible","mode":"blocking"}'
	hook "$pc" Stop 33333333-3333-4333-8333-333333333333 "$api" ',"permission_mode":"default","stop_hook_active":false,"last_assistant_message":"Waiting on the billing decision."'
	local pd
	pd=$(agent idle "$web")
	hook "$pd" SessionStart 44444444-4444-4444-8444-444444444444 "$web" ',"source":"startup"'
	hook "$pd" Stop 44444444-4444-4444-8444-444444444444 "$web" ',"permission_mode":"default","stop_hook_active":false,"last_assistant_message":"All done."'
	hook "$pc" Notification 33333333-3333-4333-8333-333333333333 "$api" ',"notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"'

	# Web page: a device token and the server, both inside the private tmux.
	local tok
	tok=$(term curia serve token harness | grep -Eo '[A-Za-z0-9_-]{20,}' | head -1)
	tmx new-session -d -s svc -c "$W" -- curia serve --listen "127.0.0.1:$WEB_PORT"
	# ttyd: a writable terminal attached to the private server.
	"${E[@]}" nohup "$TTYD" -W -i 127.0.0.1 -p "$TTYD_PORT" tmux -L "$SOCK" attach -t h >"$W/ttyd.log" 2>&1 &
	echo $! >"$W/ttyd.pid"
	local i
	for ((i = 0; i < 100; i++)); do
		curl -fs -o /dev/null "http://127.0.0.1:$TTYD_PORT/" && curl -fs -o /dev/null "http://127.0.0.1:$WEB_PORT/" && break
		sleep 0.1
	done
	trap - ERR
	cat <<OUT
Terminal (ttyd, writable): http://127.0.0.1:$TTYD_PORT/   (prefix is C-b)
Web page:                  http://127.0.0.1:$WEB_PORT/
Device token:              $tok
Stop with:                 $0 stop
OUT
}

case ${1:-} in
start) start ;;
stop) stop ;;
*) echo "usage: $0 start|stop" >&2; exit 2 ;;
esac
