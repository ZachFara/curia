-- MIT-438: a stored done status (Cairn Done). The status CHECK cannot be altered, so the table is rebuilt with the
-- same columns (points and cairn_status included) and indexes.
CREATE TABLE tasks_new (
  n              INTEGER PRIMARY KEY,
  id             TEXT NOT NULL UNIQUE,
  title          TEXT NOT NULL,
  body           TEXT NOT NULL DEFAULT '',
  repo           TEXT NOT NULL,
  base_branch    TEXT NOT NULL DEFAULT '',
  status         TEXT NOT NULL CHECK (status IN ('backlog','ready','done','dropped')),
  source         TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local','backlog_md','linear','cairn')),
  source_ref     TEXT NOT NULL DEFAULT '',
  tags           TEXT NOT NULL DEFAULT '',
  branch         TEXT NOT NULL DEFAULT '',
  worktree       TEXT NOT NULL DEFAULT '',
  team           INTEGER NOT NULL DEFAULT 0,
  agent_model    TEXT NOT NULL DEFAULT '',
  pane           TEXT NOT NULL DEFAULT '',
  resume_session TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL,
  launched_at    TEXT,
  paused_at      TEXT,
  cleaned_at     TEXT,
  priority INTEGER NOT NULL DEFAULT 2 CHECK (priority IN (1,2,3)),
  agent TEXT NOT NULL DEFAULT 'claude' CHECK (agent IN ('claude','codex')),
  pane_socket TEXT NOT NULL DEFAULT '',
  filed_by TEXT, filed_reason TEXT, filer_lineage TEXT,
  budget_usd REAL CHECK (budget_usd IS NULL OR budget_usd > 0),
  ready_hash TEXT, auto_spawned_at TEXT,
  needs TEXT NOT NULL DEFAULT '',
  cairn_status TEXT NOT NULL DEFAULT '',
  points REAL CHECK (points IS NULL OR points >= 0)
);
INSERT INTO tasks_new (n, id, title, body, repo, base_branch, status, source, source_ref, tags, branch, worktree,
  team, agent_model, pane, resume_session, created_at, updated_at, launched_at, paused_at, cleaned_at,
  priority, agent, pane_socket, filed_by, filed_reason, filer_lineage, budget_usd, ready_hash, auto_spawned_at, needs, cairn_status, points)
SELECT n, id, title, body, repo, base_branch, status, source, source_ref, tags, branch, worktree,
  team, agent_model, pane, resume_session, created_at, updated_at, launched_at, paused_at, cleaned_at,
  priority, agent, pane_socket, filed_by, filed_reason, filer_lineage, budget_usd, ready_hash, auto_spawned_at, needs, cairn_status, points
FROM tasks;
DROP TABLE tasks;
ALTER TABLE tasks_new RENAME TO tasks;
CREATE UNIQUE INDEX tasks_source_ref ON tasks(repo, source, source_ref) WHERE source != 'local';
CREATE INDEX tasks_created ON tasks(created_at);
CREATE INDEX tasks_filed ON tasks(filed_by, created_at) WHERE filed_by IS NOT NULL;
CREATE INDEX tasks_auto_spawned ON tasks(auto_spawned_at) WHERE auto_spawned_at IS NOT NULL;
