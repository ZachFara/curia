-- MIT-627: every permission prompt Claude Code showed in a terminal session (the PermissionRequest hook), with the
-- tool and a short summary of the command or path. The hook cannot see the answer, so outcome is inferred:
-- '' while open, 'allowed' when the call's PostToolUse arrives, 'denied' when the turn ends without it.
-- Kept 90 days (PruneHistory).
CREATE TABLE permission_prompts (
  id          INTEGER PRIMARY KEY,
  session_id  TEXT NOT NULL,
  at          TEXT NOT NULL,
  tool        TEXT NOT NULL,
  summary     TEXT NOT NULL,
  tool_use_id TEXT NOT NULL DEFAULT '',
  outcome     TEXT NOT NULL DEFAULT '' CHECK (outcome IN ('', 'allowed', 'denied')),
  outcome_at  TEXT
);
CREATE INDEX permission_prompts_open ON permission_prompts(session_id) WHERE outcome = '';
CREATE INDEX permission_prompts_at ON permission_prompts(at);
