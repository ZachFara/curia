-- MIT-596: the effort an app session runs with, kept so a resume after serve restarts passes it again ('' is claude's default).
ALTER TABLE sessions ADD COLUMN effort TEXT NOT NULL DEFAULT '';
