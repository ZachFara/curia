-- MIT-433: what a sub-agent's own transcript says when it stops (counts and names only), and how it ended: '' running, 'done', 'failed' (its last tool call errored) or 'ended' (no SubagentStop seen).
ALTER TABLE subagents ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE subagents ADD COLUMN tokens_in INTEGER NOT NULL DEFAULT 0;
ALTER TABLE subagents ADD COLUMN tokens_out INTEGER NOT NULL DEFAULT 0;
ALTER TABLE subagents ADD COLUMN tool_calls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE subagents ADD COLUMN last_tool TEXT NOT NULL DEFAULT '';
ALTER TABLE subagents ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
