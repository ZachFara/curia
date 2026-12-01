-- MIT-508: a project is a repository with a short description the owner and agents keep, and an optional
-- tracker link (Cairn or Linear project) that tasks filed in a plan session go to.
CREATE TABLE projects (
  repo        TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  tracker     TEXT NOT NULL DEFAULT 'none' CHECK (tracker IN ('cairn', 'linear', 'none')),
  tracker_key TEXT NOT NULL DEFAULT '',
  updated_at  TEXT NOT NULL
);
-- MIT-507: sessions started from the Plan tab; only they may call file_tasks. Keyed by id alone, so the mark
-- can be written before the session's first hook creates its row.
CREATE TABLE plan_sessions (
  session_id TEXT PRIMARY KEY,
  created_at TEXT NOT NULL
);
