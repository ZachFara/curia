-- D1 task dependencies. needs: the ids of the tasks this one waits for, space separated (like tags).
ALTER TABLE tasks ADD COLUMN needs TEXT NOT NULL DEFAULT '';
