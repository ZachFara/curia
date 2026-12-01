-- MIT-483: an agent's notes on a task (a log, apart from the body Cairn overwrites) and when an agent started a
-- task it filed (a backlog task with no session of its own shows as running).
ALTER TABLE tasks ADD COLUMN notes TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN started_at TEXT;
