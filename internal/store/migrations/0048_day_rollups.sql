-- Charts history: one row per (UTC day, session) of what the Charts section reads from hook events, which are
-- pruned after 7 days. seconds is a JSON object of agent seconds by activity class (usage.ActivityClasses names).
CREATE TABLE day_rollups (
  day                TEXT NOT NULL,
  session_id         TEXT NOT NULL,
  repo               TEXT NOT NULL DEFAULT '',
  model              TEXT NOT NULL DEFAULT '',
  task_id            TEXT NOT NULL DEFAULT '',
  kind               TEXT NOT NULL DEFAULT '',
  seconds            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(seconds)),
  wait_permission_s  INTEGER NOT NULL DEFAULT 0,
  tool_calls         INTEGER NOT NULL DEFAULT 0,
  failed_calls       INTEGER NOT NULL DEFAULT 0,
  failing_commands   INTEGER NOT NULL DEFAULT 0,
  interrupts         INTEGER NOT NULL DEFAULT 0,
  owner_prompts      INTEGER NOT NULL DEFAULT 0,
  permission_prompts INTEGER NOT NULL DEFAULT 0,
  idle_prompts       INTEGER NOT NULL DEFAULT 0,
  subagents_started  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day, session_id)
) WITHOUT ROWID;
