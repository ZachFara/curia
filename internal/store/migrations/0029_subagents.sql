-- S3: one row per sub-agent of a session. key is the agent_id when known, else the PreToolUse tool_use_id (or a generated one).
CREATE TABLE subagents (
  session_id  TEXT NOT NULL,
  key         TEXT NOT NULL,
  agent_type  TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  state       TEXT NOT NULL CHECK (state IN ('running', 'finished')),
  started_at  TEXT NOT NULL,
  ended_at    TEXT,
  PRIMARY KEY (session_id, key)
);
