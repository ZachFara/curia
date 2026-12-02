# 0050. Agents keep Curia tasks current

Status: accepted (owner request 2026-12-01, MIT-641 and MIT-642)

## Context

The owner wants task state to stay true without anyone tending it: "when you update or move your tasks it happens automatically and ... doesn't go stale so it actually becomes useful for you." On 2026-12-01 the board showed 44 tasks Running whose Cairn tickets were Done, because the owner merges to local main without a PR (so `complete_task` never runs), Cairn status was never read back, and `update_task` refused work the agent did but had not filed.

## Decision

- **Cairn to Curia.** The Cairn sync (monitor job and `task import --cairn`) takes Cairn's status: Done to done, Canceled, Duplicate and archived to dropped, Someday, Consideration, Backlog and Inbox to backlog, Next and Todo to ready, In Progress sets `started_at` (shown as running). A started task with no live agent is closed when Cairn closes it; one with a live agent is left alone until the agent ends. For ready and backlog the latest change wins (Cairn's `updated_at` against the task's); each move is written as a note on the task. Curia to Cairn (`cairn.write_status`) is unchanged.
- **Done on merge.** A monitor job reads the new commits of each repository's base branch (the last head read is kept in `repo_heads`; the first sight only records it) and marks done the open tasks whose T-id or Cairn key appears in a commit message. Only keys are read from the text; the rest stays untrusted data.
- **update_task.** An agent may set `running`, `done` or a note on any task of its repository that it names, by T-id or Cairn key, and `dropped` on a task it filed. The note records the session. A status the tool does not apply is an error, never a silent no-op. `file_task` keeps its daily cap; its reply allows starting a task when the owner asked for it in chat.

## Boundary

Agents may report progress on their own work. They still cannot mark a task ready, start an agent on it, approve a review, merge or answer a ticket (decision 0046, AGENTS.md "Only the user decides"). Marking done is a report, not an approval: `submit_review` and the review gate are untouched. Naming a task in `update_task` is the session's claim that the owner assigned it; nothing proves it, so the record (session id in the notes) is the check.
