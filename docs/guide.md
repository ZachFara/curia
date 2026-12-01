# Curia user guide

What Curia does, organised by the job you are doing. Each section gives the keys or commands and one example. The README has the full reference and the safety limits; this guide tells you where to start.

Keys below are the defaults, pressed after your tmux prefix (`prefix` is `C-b` unless you changed it). Inside the dashboard, the keys act on the row you have selected.

## Watch your agents

Open the dashboard with `prefix a` (`curia ui`). Sessions that need you are listed first, then every other session newest activity first. `b` sorts by burn rate and back.

| Key | Does |
| --- | --- |
| `j` / `k` or arrows | move |
| Enter or click | jump to the session's pane and close the popup |
| `Space` | expand or collapse a team or a session's sub-agents |
| `i` | read-only detail of the session (`curia show`) |
| `d` | that session's decisions |
| `r` | the review waiting for its task |
| `t` | the task board (`n` spawns, `D` shows done) |
| `T` / `L` | timeline / decision log |
| `S` | settings |
| `y` | Today: running, in progress, up next, done |
| `C` | charts: cost, time and model split |
| `N` | plan: list plans, start one (`curia plan ls`, `curia plan start`) |
| `p` | pull requests with tests and review state |
| `K` | skills: list and run (`curia skill ls`, `curia skill run`) |
| `m` | held messages |
| `/` | filter by repository, branch, last update or member name |
| `q` or Esc | quit |

State glyphs (the same in the dashboard, `curia ls` and the web app):

| Glyph | Word | Meaning |
| --- | --- | --- |
| `◆` | needs decision | a session has a blocking ticket |
| `●` | waiting | a permission prompt or your input is needed |
| `◐` | working | the agent is busy |
| `○` | idle | nothing to do |
| `✓` | review ready | the task's work is waiting for review |
| `×` | stale | the tmux pane is gone |
| `-` | ended | the session has ended |
| `?` | unknown | no data yet |

The PR column shows each task's pull request and CI state when `gh` is logged in.

From the shell:

```sh
curia ls            # sessions, the one that needs you most first
curia ls --json
curia next          # jump to it (bound to prefix N)
curia show T-42     # what one agent is doing, without jumping to its pane
```

**Inbox.** The `a` popup opens on the inbox: blocking decisions, sessions waiting at a permission prompt, reviews and assumptions to confirm, oldest first. `Tab` goes to the session list. When the inbox is empty, the popup opens on the session list instead.

```sh
curia inbox --json
```

**Sidebar.** `curia sidebar` is the dashboard with narrow columns, for a pane you keep open beside your work.

## Decide

Agents raise decision tickets instead of guessing. A **blocking** ticket stops that agent until you answer; an **assumption** lets it carry on with its recommendation, and you can override it later. Agents search earlier decisions first, so a settled question is not asked twice.

Answer from the decision queue (`prefix A`, or `d` in the dashboard), one ticket at a time, with the option key, the recommendation or free text.

```sh
curia decide                              # the queue
curia decide D-12 --accept                # take the recommendation
curia decide D-12 --option b --scope repo
curia decide D-12 --text "use the cache, not a new table"
```

`--scope` is `task`, `repo` or `global`. A repo or global answer becomes a standing rule for later agents. An answer reaches the agent by typing into its idle prompt, or at its next stop, or when it checks.

Review what was decided:

```sh
curia decisions ls
curia decisions log "cache"    # search history, with how often each was reused
curia decisions edit D-12 --supersede --superseded-by D-30
```

## Plan and run tasks

A task is a backlog item with a title, a brief and a repository. You set only `backlog`, `ready` or `dropped`; running and review states come from the sessions.

```sh
curia task add "Add rate limit to the export API" --repo . --body brief.md --priority P1
curia task add "Ship the cache" --needs T-3 --needs T-5   # waits for those tasks
curia task ls
curia task ready T-7          # spawnable; auto-spawn and agents need this
curia task edit T-7 --needs ''  # clear its waits
curia task today              # in progress, up next, and done since yesterday
```

The board (`t` in the dashboard) shows backlog, ready and dropped. A task that waits on an unfinished `--needs` is marked blocked there.

Start, pause and finish work:

```sh
curia spawn T-7              # worktree, tmux window, agent with the brief
curia spawn T-7 --model opus --team
curia pause T-7              # commits WIP, removes the worktree, keeps the branch
curia resume T-7             # brings it back with the conversation
curia clean T-7              # removes worktree and merged branch; marks dropped
```

Pause, resume and clean are for you at a terminal; agents cannot run them unless you switch the action on (see "Let agents do more").

**Auto-spawn** starts ready tasks by itself, within caps (three live agents, five a day):

```sh
curia auto-spawn on
curia auto-spawn status      # why each ready task still waits
```

It is off by default, and it waits for a task's `--needs` and budget and the repository's setup script.

**Import tasks** from elsewhere (read-only on the other side, except Cairn status write-back):

```sh
curia task import --backlog-md ./backlog          # Backlog.md task files
curia task import --linear --team ENG             # your Linear backlog issues, at most 200
curia task import --cairn --project curia         # For AI issues of a Cairn project
```

For Cairn, set `cairn.cli` to the absolute path of the `taskapp` binary. With `cairn.write_status = true` the monitor writes a task's status back to Cairn. Linear needs `CURIA_LINEAR_API_KEY` in the environment.

## Talk to agents

`curia say` sends a message down to an agent. Type it once; Curia works out the target. Addresses at the start pick it with no model call: `T-42:` (a task), `@<name>` (an alias, repository or branch), `rule:` (a standing rule) or `task:` (new work to file).

```sh
curia say "T-42: the export test needs the fixture from main"
curia say "rule: always run gofumpt before committing"   # a standing rule
curia say "task: add a CSV export to the reports screen"  # a backlog task
curia say "make a new window in curia and start a review of the cache branch"  # session kind
```

The last form opens a new agent window in a repository and starts an agent there with the message as its first prompt. It is chosen from the suggestion, so you confirm it with Enter (or change it with Tab). With no text, `prefix m` opens the say view.

Lower-level commands for scripts:

```sh
curia send %12 "stop after this file"        # one pane
curia send @curia/* "run the tests"          # every session of one repository (typed y)
curia read %12 --lines 80                    # the last lines of a pane
curia messages ls
curia messages cancel <id>   # the id from messages ls
```

**Schedules** send a message later or repeatedly. They fire only while `curia monitor` runs.

```sh
curia schedule "check CI and summarise" --daily 09:00 --all --if-idle
curia schedule "resume the export" --at +2h --task T-42
curia schedule ls
```

**Broadcasts** (`@all`) send to every live session of this tmux server, after a count and a typed `y`.

## Review and ship

When an agent finishes, it calls `complete_task` and the task waits in the review queue. The `r` key or `curia review` opens it: the agent's summary, its test claim (labelled as its own report), the diff stat, decisions made on the task and the cost.

```sh
curia review                         # the queue
curia review T-7                     # one review
curia review T-7 --request-changes --note "cover the empty-list case"
curia review T-7 --drop
curia review R-3 --approve           # prints the head; then approve with --head
curia review R-3 --approve --head <full commit id>
curia review R-3 --approve --pr      # push and open a pull request with gh
```

Approving merges the approved commit into the base branch in your checkout (`--merge` is the default) and refuses if the branch moved since you looked. `--pr` opens a pull request instead; nothing is pushed or merged without you.

CI checks:

```sh
curia ci                  # every task with a pull request
curia ci T-7 --json
```

**PR watch.** With `pr_watch.enabled = true` the monitor checks each task's pull request every `pr_watch.interval` (2 minutes by default) and messages the agent when CI fails or a conflict appears. It is off by default.

```sh
curia config set pr_watch.enabled true
```

## Cost and time

```sh
curia usage                     # usage windows, the limit forecast, the sessions that burn most
curia usage --histogram --by task --since 48h
curia time                      # agent time by class and the share spent waiting on you
curia time --by task --since 7d
curia time --histogram --over day
```

**Budgets.** Set a dollar budget per task. Marks show in `task ls`, the board and `curia usage`. The hard stop is off; it refuses further tool calls of a task over budget.

```sh
curia task add "Refactor the parser" --budget 5
curia config set cost.budget_hard_stop true
```

Under a limit warning, `curia spawn` starts on the cheaper model (`usage.cheaper_model`, `sonnet` by default). The dashboard suggests pausing the lowest-priority task (`P`, then `y`); it never pauses by itself.

## Let agents do more

By default agents may file tasks and edit tasks, and nothing else. Every other action is a switch under `[agent]`, off until you turn it on:

| Switch | Default | Lets an agent |
| --- | --- | --- |
| `create_task`, `edit_task` | on | file a backlog task, edit a task's title or brief |
| `submit_review` | on | put the session's own branch in the review queue before a pull request (`submit_review`) |
| `mark_ready` | off | move a task to ready |
| `spawn`, `pause`, `resume`, `clean` | off | start, pause, resume or clean a task's worktree |
| `approve_merge` | off | approve a review and run the merge |
| `push` | off | push a branch |
| `answer_ticket` | off | answer a decision ticket (never one it raised itself) |

```sh
curia config set agent.spawn true                       # for every repository
```

Turn an action on for one repository only, in your user file (not the repository's):

```toml
# ~/.config/curia/config.toml
[agent.repos."/Users/you/code/api"]
spawn = true
```

A repository's own `.curia/config.toml` can only turn switches off. `curia config list` shows which layer each value came from.

**Agent retry.** When an agent stops on a retryable API error, Curia can resume it after a wait:

```sh
curia config set agent_retry.enabled true   # off by default
```

`agent_retry.max_per_session` (3) and `agent_retry.backoff` (1 minute) bound it.

## The web app

The web app is a phone-sized view of the same data, with the same writes. It is off until you turn it on.

```sh
curia config set serve.web true              # read pages
curia config set serve.web_write true        # allow writes (held, then confirmed)
curia serve token my-phone                   # shows the device token once
curia serve                                  # listens on 127.0.0.1:8787
curia serve devices
curia serve revoke my-phone
```

Put `tailscale serve` in front of the loopback address and never use Funnel. Open the page, log in with the device token, and use it.

| Screen | Path | Shows |
| --- | --- | --- |
| Today | `/` | what needs you now: tickets, waiting sessions, reviews |
| Board | `/board` | backlog, ready and dropped tasks |
| Sessions | `/sessions` | every session, with sub-agents |
| Session | `/session/{id}` | one session: tasks, decisions, recent transcript |
| Review | `/review` and `/review/{id}` | the review queue, and one review with its CI checks and diff |
| Charts | `/charts` | cost and time histograms (`/usage` redirects here) |
| Timeline | `/timeline` | lanes of working, waiting and idle time |
| Decisions | `/decisions` | the decision log and open tickets |
| Settings | `/settings` | values; paths and commands show `(set)` |

**Writes are held, then confirmed.** Answering a ticket, assigning a task, sending a message, moving a task or approving a review first shows exactly what will happen, for 10 minutes. A second tap runs it.

**Never on the web:** merge, clean, restore, install, token and device management, and the `serve.*` settings. Those need a person at a terminal. Transcript and diff text appear only on the session and review screens, never in lists.

## Test it safely

To click through every feature without touching your real Curia, start the browser harness. It uses a private database, config and tmux server:

```sh
scripts/harness.sh start     # builds curia, seeds data, prints the terminal and web URLs
scripts/harness.sh stop
```

See `docs/harness.md` for what it seeds and what it cannot test.
