-- MIT-588: how an app session answers permission prompts. 'ask' shows a card, 'edits' allows file edits
-- by itself, 'all' allows every call.
ALTER TABLE sessions ADD COLUMN perm_mode TEXT NOT NULL DEFAULT 'ask' CHECK (perm_mode IN ('ask','edits','all'));
