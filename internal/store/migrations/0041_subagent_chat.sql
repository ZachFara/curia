-- MIT-567: the finished sub-agent transcript (tail, capped), kept past Claude Code's cleanup.
ALTER TABLE subagents ADD COLUMN chat TEXT NOT NULL DEFAULT '';
