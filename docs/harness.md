# Browser harness

A throwaway Curia that a person, or Claude in Chrome, can click through in a browser. It never reads or writes your real `~/.claude`, `~/.config/curia`, `~/.local/share/curia` or default tmux server: every child runs under `env -i` with its own `HOME`, `CURIA_DB` and `TMUX_TMPDIR`, and tmux is always `-L curia-harness`.

## Start and stop

```sh
export PATH=/opt/homebrew/opt/go@1.26/bin:$PATH   # the build needs Go 1.26
scripts/harness.sh start
scripts/harness.sh stop     # kills only the private tmux server and ttyd, removes /tmp/curia-harness
```

`start` builds curia, seeds the data below, runs `curia serve` (web page, writes on) and `ttyd` (a writable terminal attached to the private tmux), and prints:

```
Terminal (ttyd, writable): http://127.0.0.1:17681/   (prefix is C-b)
Web page:                  http://127.0.0.1:18787/
Device token:              <43 characters, new on every start>
```

Ports: `CURIA_HARNESS_TTYD_PORT` (17681), `CURIA_HARNESS_WEB_PORT` (18787); directory: `CURIA_HARNESS_DIR` (`/tmp/curia-harness`). `start` refuses to run twice. Everything listens on 127.0.0.1 only. The agents are not real Claude Code: panes show Claude Code's empty prompt (a stub `claude` for the two spawned tasks), so typed answers land there and nothing answers back.

## What is seeded

| Thing | State |
| --- | --- |
| Tasks | T-1 backlog, T-2 ready, T-3 running (agent in a worktree), T-4 in review (committed, `complete_task` called) |
| Sessions | `needs_decision` (docs, D-2), `waiting` on a permission prompt (infra, also D-3), `working` (billing), two idle task agents |
| Decisions | D-1 assume, already answered (shows in the log); D-2 blocking, costly; D-3 blocking, irreversible |
| Review | T-4, "Added request logging", tests reported passed |

## Checklist

Terminal page: click in the terminal first. Keys are tmux's prefix `Ctrl-b`, then the key. The popups are tmux popups: `Esc` or `q` closes them. Tick each box as it works.

**Dashboard and inbox**
- [ ] `Ctrl-b a` opens the popup on the inbox: 2 decisions, 1 permission prompt, 1 review. `Tab` goes to the session list, `Tab` again back.
- [ ] Session list: `j`/`k` and the arrows move; `/` filters (type `docs`, Esc); `b` sorts by burn; `i` opens detail for the row; Esc returns.
- [ ] Enter on a row jumps to that agent's pane; `Ctrl-b N` jumps to the one that needs you most; `Ctrl-b w` lists windows to go back.
- [ ] `q` or Esc closes the popup.

**Decide**
- [ ] `Ctrl-b A` opens the decision queue; D-2 shows question, options, recommendation. Pick an option, add a reason, confirm. D-3 is irreversible: it asks for a deliberate confirm (wait a moment before `y`).
- [ ] After answering, the `docs` window (`Ctrl-b n`/`p` to find it) shows the answer typed at the prompt.
- [ ] In the dashboard, `d` on a row opens that session's decisions.

**Board**
- [ ] `t` from the inbox or dashboard: columns backlog, ready, running, review. `j`/`k` move across columns.
- [ ] `r` toggles T-1 between backlog and ready. `D` shows or hides done tasks.
- [ ] `n` then (after a pause) `y` spawns the selected backlog or ready task (T-2): a new window `T-2` appears. Needs a few seconds.

**Review**
- [ ] `r` on the T-4 row (or the review line in the inbox): summary, the agent's test claim, diff stat, session count.
- [ ] `c` types a change request and sends it; `x` then `y` drops the task; `a` then `y` approves and merges (do this last; it merges into the throwaway repo).

**Timeline, decision log, settings**
- [ ] `T` timeline (events in order); `L` decision log (D-1 answered, reuse count); `S` settings (edit a value, see it change; `C!` in the badge if edited outside).

**Other keys**
- [ ] `Ctrl-b m` message popup: type "docs: please use JSON" and send; it asks which agent. `x` on a dashboard row kills a pane (asks first).
- [ ] The status bar badge on the bottom line shows counts and updates every 2 seconds.

**Web page** (`http://127.0.0.1:18787/`, token from `start`)
- [ ] Without a token, any page redirects or answers 401 "log in at /login"; a wrong token is refused.
- [ ] Log in with the token: the Board shows T-1 to T-4 in their columns and refreshes every 5 seconds.
- [ ] Timeline, Decisions (D-1 answered; open tickets show no ticket text), Usage, Settings (paths and commands show `(set)`).
- [ ] Write: on the Board, move T-1 to ready and to dropped, T-2 back to backlog; each needs the move form's button.
- [ ] Message (`/say`): send to a session or T-3; it is held and asks for a second tap to confirm within 10 minutes; after the confirm the message shows in `curia messages` / the pane.
- [ ] Log out or restart `curia serve`: the session is gone (sessions live in memory only).

## Command line (from a shell in the terminal page, `Ctrl-b c`)

`curia ls`, `curia inbox`, `curia show T-3`, `curia timeline`, `curia task ls`, `curia reviews ls`, `curia decisions log`, `curia time`, `curia config list`. The shell is already in the harness environment.

## Known limits

- Agents do not think: nothing replies to answers or messages, and `curia show` has no transcript tail.
- Resources columns show `?` until the monitor has sampled; Docker caps, Remote Control, push (ntfy) and Linear are not seeded.
- ttyd sends mouse and keys as a browser; tmux popups need a window at least about 100 columns wide.
