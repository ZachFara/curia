-- F27 waiting on a task and sub-agent lanes: the agent_id the sub-agent's own hook events carry (its SubagentStop, or a Stop's background task id), '' until seen.
ALTER TABLE subagents ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';
