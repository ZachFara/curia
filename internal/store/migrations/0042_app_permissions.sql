-- MIT-564 slice 3: permission prompts of app sessions (Claude Code asks through the MCP permission_prompt
-- tool; the owner answers in the app). One row per prompt; status leaves 'pending' exactly once.
CREATE TABLE app_permissions (
  id            INTEGER PRIMARY KEY,
  session_id    TEXT NOT NULL,
  tool_name     TEXT NOT NULL,
  input         TEXT NOT NULL,
  tool_use_id   TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','allow','deny','timeout')),
  message       TEXT NOT NULL DEFAULT '',
  updated_input TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL,
  answered_at   TEXT
);
CREATE INDEX app_permissions_pending ON app_permissions(session_id) WHERE status = 'pending';
