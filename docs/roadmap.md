# Roadmap (2026-11-28)

From the owner's drawing (Obsidian, `6 - Other/6.10 - Excalidraw/Curia Features Drawing.md`), the T3 Code and cmux research (`docs/research/2026-11-28-t3-code-and-cmux.md`) and owner tickets D-17, D-18 and D-19. The tasks live in Cairn, project **Curia** (labels By AI and For AI), as MIT-362 to MIT-387, with start and due dates and a `blocks` relation for every dependency, so Cairn's Gantt shows the schedule. Cairn is the source of truth. Curia's own backlog has no task dependencies yet (task D1 adds them).

## Order

A task can start once everything in its Needs column has merged. Everything in one wave can run in parallel, except the tasks under "Same files" below.

| Wave | Key | Task | Needs |
| --- | --- | --- | --- |
| 1 | H1 | Chrome test harness: browser terminal and web page | none |
| 1 | D1 | Task dependencies: blocked-by between tasks | none |
| 1 | G1 | Agents run tasks: per-project settings over global defaults (D-19) | none |
| 1 | W1 | Web app: decision record and design | none |
| 1 | S1 | Dashboard: sort sessions by recency | none |
| 1 | S2 | Dashboard: agent state (idle, working, waiting) | none |
| 1 | S3 | Dashboard: expand a session into sub-agents | none |
| 1 | S4 | Inbox popup: not shown when nothing needs you | none |
| 1 | C1 | GitHub PR and CI status | none |
| 1 | K1 | CLI cost and time histograms | none |
| 1 | R1 | `curia say`: start a new session in a repository | none |
| 1 | E1 | Experiment: tickets without the skill | none |
| 1 | A1 | Auto-continue on retryable errors | none |
| 1 | X1 | Cursor as a third agent (stretch) | none |
| 1 | L1 | `make check-local`: the whole check, sharded, on this Mac | none |
| 1 | B1 | Web page: the move notice stays on every page | none |
| 2 | P1 | PR watch: wake the agent on CI failure or conflict | C1 |
| 2 | M1 | Dashboard rows: branch, PR status, task column | C1 |
| 2 | T1 | CLI today view (in progress, up next, done) | D1 |
| 2 | N1 | Cairn integration: sync For AI and By AI work | D1, and a decision ticket |
| 3 | W2 | Web: session list with state, sub-agents, recency | W1, S2, S3 |
| 3 | W3 | Web: zoom into one session | W1, G1 |
| 3 | W4 | Web: PR review before external review | W1, C1 |
| 3 | W5 | Web: cost and time histograms | W1, K1 |
| 3 | W6 | Web: timeline of agent work (audit trail) | W1, D1 |
| 4 | U1 | User guide | W2, W3, W4, G1, D1 |

```mermaid
flowchart LR
  H1[H1 harness]
  D1[D1 dependencies] --> T1[T1 today view]
  D1 --> N1[N1 Cairn sync]
  D1 --> W6
  C1[C1 PR and CI status] --> P1[P1 PR watch]
  C1 --> M1[M1 row metadata]
  C1 --> W4
  K1[K1 histograms CLI] --> W5
  S2[S2 agent state] --> W2
  S3[S3 sub-agents] --> W2
  G1[G1 agent settings] --> W3
  W1[W1 web design] --> W2[W2 web sessions]
  W1 --> W3[W3 web zoom]
  W1 --> W4[W4 web PR review]
  W1 --> W5[W5 web histograms]
  W1 --> W6[W6 web timeline]
  W2 --> U1[U1 guide]
  W3 --> U1
  W4 --> U1
  G1 --> U1
  D1 --> U1
```

The longest chain is W1, then W3 (which also waits for G1), then U1. Start W1, G1 and D1 first.

## Same files

These tasks edit the same code, so run them one after another, not in parallel (lesson from Plans 1 to 6: shared switch statements and lists caused repeated merge conflicts):

- The dashboard (`internal/ui`, `cmd/curia/ui.go`): S1, then S2, then S3, then M1.
- The web page (`cmd/curia/serve_web*.go`, `webtmpl/`): W2 to W6 after W1. They can overlap only if W1 gives each screen its own file and a registration point.
- Migrations: D1 and any other task that adds one take the next free name when they start.

## Testing

Each task runs its own tests and `make check` locally; nobody waits on GitHub CI to call a task done (owner, 2026-11-28). Once H1 is merged, each task is also clicked through in Claude in Chrome with the harness before it is called done.
