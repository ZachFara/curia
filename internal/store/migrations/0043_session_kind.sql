-- MIT-564 slice 2: how a session is driven. 'terminal' is a tmux pane; 'app' is a claude child that curia serve owns.
ALTER TABLE sessions ADD COLUMN kind TEXT NOT NULL DEFAULT 'terminal' CHECK (kind IN ('terminal','app'));
