-- Charts history past the 8 days cost_samples keep: what the session spent that day (USD). Measured from the
-- cost samples while they exist, else the session's total shared over its transcript days (curia rollup-backfill).
ALTER TABLE day_rollups ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0;
