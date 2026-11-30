-- MIT-399: when each phase of a pull request began and ended (checks running, checks failed, conflicted,
-- ready to merge, merged, closed), written from the reads the PRs page already makes. One open row
-- (ended_at NULL) per pull request; rows older than the retention are deleted as new ones are written.
CREATE TABLE pr_phases (
  repo       TEXT NOT NULL,
  number     INTEGER NOT NULL,
  phase      TEXT NOT NULL,
  started_at TEXT NOT NULL,
  ended_at   TEXT,
  PRIMARY KEY (repo, number, started_at)
);
CREATE INDEX pr_phases_repo ON pr_phases(repo, started_at);
