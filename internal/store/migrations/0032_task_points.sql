-- Story points (Cairn MIT-426): a nullable estimate; NULL means none. Cairn allows one decimal.
ALTER TABLE tasks ADD COLUMN points REAL CHECK (points IS NULL OR points >= 0);
