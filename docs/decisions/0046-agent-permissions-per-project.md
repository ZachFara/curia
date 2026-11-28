# 0046. Agent permissions: global defaults, per-project overrides in the user file

Status: accepted (2026-11-28, Cairn MIT-376 / roadmap G1, answer to D-19; curia ticket D-23 assumed, still open: the defaults above stand). Wired at runtime by MIT-392 / G2: eight MCP tools, the `userOnly` guards of `task ready`, `pause`, `resume`, `clean` and `review --approve`, and the Ruling 141 spawn refusal consult the resolved switches.

## Context

The owner wants agents to create and run tasks, with every dangerous action switchable off, as "per-project settings along with some global standards that get inherited". Decision 0039 lets a repository's `.curia/config.toml` only tighten, because an agent can edit files in its repository.

## Decision

- **Actions.** Ten switches under `[agent]`, each a bool, resolved per repository:

  | Key | Default | Meaning |
  | --- | --- | --- |
  | `create_task` | on | file a task (today's `file_task`, still capped by `tasks.agent_filed`) |
  | `edit_task` | on | edit a task's title or body |
  | `mark_ready` | off | move a task to ready |
  | `spawn` | off | start an agent on a ready task |
  | `pause` | off | pause a session |
  | `resume` | off | resume a session |
  | `clean` | off | remove a finished session's worktree and branch |
  | `approve_merge` | off | approve a review and run the merge |
  | `push` | off | push a branch |
  | `answer_ticket` | off | answer a decision ticket |

  Dangerous or cost-bearing actions (`clean`, `approve_merge`, `push`, `answer_ticket`, and `spawn`, `pause`, `resume`, `mark_ready`) are off until the owner turns them on. `create_task` and `edit_task` only change the backlog, which the owner still readies.
- **Overrides.** The user file may hold `[agent.repos."/abs/repo/root"]` with any of the switches above. Resolution order: default, user `[agent]`, the user's table for the repository, the repository file (tighten only, `PolicyFalse`, so it can turn an action off but never on), flags. `agent.repos` itself is `PolicyNone`: a repository file cannot touch it. `curia config list` shows the layer: `default`, `user`, `project`, `repo` or `flag`.
- **Why the user file.** A loosening must not be writable by the agent; the user file is guarded by 0033 and 0039 (user-only `config set`, revisions, rollback). The table is keyed by the repository root as `FindRepoRoot` returns it, an absolute clean path; a repository reached through a symlink needs its own entry. Keys and action names are validated, an unknown action is an error.
- **Reverses D-7.** Owner decision D-7 and Ruling 141 ("an agent never spawns a task it filed") are replaced: when `spawn` is on for the repository, an agent may spawn tasks, including ones it filed. The agent-filed record (`filed_by`, reason, lineage) stays for audit, and `tasks.agent_filed.level` and `max_per_day` still bound filing. With `spawn` off (the default) D-7 holds as before. Rulings 141, DESIGN.md F5 and README "Agents file tasks" are updated when the runtime is wired.

## Consequences

- "Only the user decides" in AGENTS.md becomes "only the user decides unless the user has switched an action on for that repository"; the guard (`userOnly`) is still the single test and an agent's allowed action is checked against the resolved switch.
- The follow-up task wires the switches: new MCP tools and their `toolRules` and `curiaTools` entries, the hook and `userOnly` guards that today deny these actions, the Ruling 141 spawn refusal, the `tasks.agent_filed.level` interplay (`create_task` off means off whatever the level), the settings view, README and DESIGN text.
- Open and not clear-cut (assumed in D-23): whether `spawn`, `pause` and `resume` should default on; `approve_merge` is one switch for approve and merge together.
