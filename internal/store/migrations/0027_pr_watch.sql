-- P1 PR watch: one row per event already sent to a task's agent (a failed check run, a review
-- comment, a conflict), so a monitor restart does not send it again.
CREATE TABLE pr_watch_seen (
  task_id TEXT NOT NULL,
  key     TEXT NOT NULL,
  at      TEXT NOT NULL,
  PRIMARY KEY (task_id, key)
);
