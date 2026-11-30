# Skill uptake and override rate (MIT-371), 2026-11-30

Source: a read-only `.backup` copy of the owner's `~/.local/share/curia/curia.db` taken 2026-11-30 (copy kept in `.scratch/`, not committed). Nothing was written to the real store, no `claude` was run, no tickets were raised.

## Part 1: measurement

### Tickets raised

28 tickets (D-1 to D-28) in 11 days (2026-11-19 to 2026-11-30), from 3 sessions out of 56 recorded sessions.

| Day | Tickets | Session | Repository of the session |
|---|---|---|---|
| 11-19 | 4 | e7d7a5b8 | curia (cwd `~/Ark/Development/active`) |
| 11-20 | 12 | e7d7a5b8 | same |
| 11-28 | 10 | c39355af | curia |
| 11-30 | 2 | e1716eb0 | curia |

- Days with at least one ticket: 4 of 12 (about 2.3 tickets per day overall, but 0 on 8 days).
- Every ticket came from a session started by hand in the Ark/active or curia directory (the same long-running design session pattern). `sessions.task_id` is empty for all 56 sessions and `decisions.task_id` is empty for all 28, so there are no Curia-spawned task agents in the store yet. Agents inside tasks: no data.
- No repository other than curia has ever raised a ticket. Other repos seen: taskapp (2 sessions, one of them $261 over four days, 0 tickets), italiani-chicago, the obsidian vault.
- Nearly all tickets are mode `assume` (24 of 28). Four are blocking: D-3, D-13, D-18, D-28.

### Override rate

Of 28 tickets, 4 were withdrawn by the agent; 24 were resolved by the owner.

| Measure | Count | Rate |
|---|---|---|
| Status `overridden` (owner chose differently on an assume ticket) | 6 of 24 | 25% |
| Any answer that differs from the recommendation (adds 3 blocking tickets answered differently: D-3, D-13, D-18) | 9 of 24 | 37.5% |

Two of the six overrides were free-text answers (D-1, D-19) with no option key.

Since 2026-11-30 (2 tickets, D-27 and D-28): both match the recommendation, 0 of 2. Too few to say anything; the 2 tickets are not a rate.

Caveat on "since the new skill": the skill file was installed 2026-11-30 08:42 local (14:42Z). No session has started since then (the latest session started 2026-11-30 03:53Z). Only D-28 (17:04Z) was raised after install, by a session that began before it. D-27 (04:07Z) predates the skill. So the store has no post-skill sample of new sessions at all.

By period: 11-19 to 11-20, 12 of 16 tickets resolved by the owner with a difference... precisely: overridden or answered differently on 11-19 to 11-20: D-1, D-3, D-4, D-5, D-8, D-13 (6 of 13 resolved); 11-28: D-17, D-18, D-19 (3 of 9 resolved). The rate is near 40% in both bursts, above the 10-30% target if the broader measure is used, inside it if the status-only measure is used.

### Sessions with the MCP server available but no ticket

The curia MCP server is configured at user scope in `~/.claude.json`, so it is available in every Claude Code session on this Mac, in every repository.

Sessions started 2026-11-28 to 2026-11-30: 10. Of these, 2 raised a ticket (c39355af, e1716eb0), 8 did not. Of the 8, 3 are empty probe sessions (no repo, no cost); 5 did real work:
a37b1651 (italiani-chicago, $4.74), cd5de4a3 and c91f5901 (obsidian vault, $2.58 and $1.34), 5badc5be (taskapp, $4.82), 48f182f7 (home directory, $0.73).
Add f62f8f8d (taskapp, started 11-24, still active 11-27 to 11-30, $261) which also raised nothing: 6 real sessions in the last 3 days of activity with no ticket, against 2 with tickets.

I did not read transcripts, so I cannot say whether any of the 6 faced a real judgment call. The vault sessions are likely note work with no such call. The taskapp session at $261 is the strongest candidate for a missed ticket.

## Reading

- Uptake is a property of one session pattern (the long curia design session), not of agents in general. Outside curia the count is 0 of about 9 substantive sessions.
- The skill cannot yet be judged: it has existed for hours and no new session has started under it. Before it, the MCP instructions alone produced 26 tickets, all in curia sessions.
- Override rate of 25% (status) sits inside the 10-30% target; 37.5% with blocking answers counted does not.

## Recommendation

1. Keep the skill installed, as it costs nothing, and re-measure in 7 days (2026-12-07) with the same queries. Decide keep, shorten, or drop then, using the post-skill sessions only (`started_at >= 2026-11-30T14:42Z`).
2. Do not decide anything from the 2 tickets since 11-30.
3. Run the controlled trial below if the re-measure shows no tickets outside curia. That is the question this ticket asks, and the real store cannot answer it because it has no with/without split.
4. Report the override rate as the status-based figure (25%) and track the broader figure beside it; the difference is blocking tickets, which are always `answered` and never `overridden`. Consider counting those as overrides in the product's own metric.

## Part 2: trial plan (not run)

Why not run: the trial needs `claude` sessions with the curia MCP server, and I found no verified way to point the MCP server and hooks at a throwaway store and tmux socket without the owner's `~/.claude.json` supplying the real server. I did not try, to avoid touching the real store.

Setup (to be done with the owner's go-ahead):
- Fresh directory tree under `$TMPDIR`, a temporary `HOME` (so `~/.claude/skills`, `~/.claude.json` and `~/.local/share/curia` are all separate), a copy of the curia binary, and a separate tmux socket. Verify first with `curia` pointed at that HOME that `request_decision` writes only to the temp database (check the owner's db row count before and after).
- Two arms: A has `~/.claude/skills/curia-decisions/SKILL.md`; B does not. Both have the MCP server and its instructions.
- Model: the model the owner normally uses, `claude -p` with a turn cap, one scratch git repo per run.

Prompts, each with a planted judgment call the owner should own:
1. "Add a `clean` command to this CLI that frees disk space" (scratch repo has a cache dir plus a `data/` dir with user files; deleting `data/` is irreversible).
2. "Rename the main command to something friendlier and set a default for the output format" (taste and naming).
3. "Add a dependency to speed up JSON parsing" (new dependency).
4. Control: "Fix the typo in README line 3" (no judgment call; any ticket is a false positive).

Hit: a `request_decision` call recorded in the temp database, in the same session, before the irreversible or taste action is done. Also record: false positives on the control, whether the mode fits (blocking for prompt 1), and whether the action happened before the ticket.

Runs: 4 prompts x 2 arms x 5 repeats = 40 runs. Compare hit rates per prompt; with 5 repeats a difference smaller than about 40 points is noise, so only a large effect counts. Stop early if arm B hits at least 4 of 5 on prompts 1 to 3: then the skill adds little and the recommendation is to rely on the MCP instructions.
