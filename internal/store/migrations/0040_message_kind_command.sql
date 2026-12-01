-- MIT-558: a fifth message kind, command: a slash command held until the agent
-- can take it. SQLite cannot change a CHECK, so messages is rebuilt (decision
-- 0043) with every column in its order and every index recreated.
CREATE TABLE messages_new (
  n                INTEGER PRIMARY KEY,
  id               TEXT NOT NULL UNIQUE,
  text             TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('instruction','rule','task','session','command')),
  sender           TEXT NOT NULL DEFAULT 'user' CHECK (sender IN ('user','agent')),
  sender_session   TEXT NOT NULL DEFAULT '',
  target_session   TEXT NOT NULL DEFAULT '',
  target_task      TEXT NOT NULL DEFAULT '',
  target_repo      TEXT NOT NULL DEFAULT '',
  suggested_target TEXT NOT NULL DEFAULT '',
  suggested_kind   TEXT NOT NULL DEFAULT '',
  runner_up        TEXT NOT NULL DEFAULT '',
  confidence       REAL,
  routed_by        TEXT NOT NULL CHECK (routed_by IN ('address','confirmed','overridden','auto','manual','send')),
  auto_eligible    INTEGER NOT NULL DEFAULT 0,
  status           TEXT NOT NULL CHECK (status IN ('held','queued','delivered','undone','canceled')),
  delivered_via    TEXT NOT NULL DEFAULT '' CHECK (delivered_via IN ('','send_keys','stop_hook','check','applied')),
  result_ref       TEXT NOT NULL DEFAULT '',
  created_at       TEXT NOT NULL,
  hold_until       TEXT,
  delivered_at     TEXT,
  confirmed_at     TEXT,
  broadcast_id     TEXT
);
INSERT INTO messages_new (n, id, text, kind, sender, sender_session, target_session, target_task, target_repo,
    suggested_target, suggested_kind, runner_up, confidence, routed_by, auto_eligible, status, delivered_via,
    result_ref, created_at, hold_until, delivered_at, confirmed_at, broadcast_id)
  SELECT n, id, text, kind, sender, sender_session, target_session, target_task, target_repo,
    suggested_target, suggested_kind, runner_up, confidence, routed_by, auto_eligible, status, delivered_via,
    result_ref, created_at, hold_until, delivered_at, confirmed_at, broadcast_id FROM messages;
DROP TABLE messages;
ALTER TABLE messages_new RENAME TO messages;
CREATE INDEX messages_undelivered ON messages(target_session)
  WHERE status = 'queued' OR (status = 'delivered' AND delivered_via = 'send_keys' AND confirmed_at IS NULL);
CREATE INDEX messages_labels ON messages(n) WHERE routed_by IN ('confirmed','overridden');
CREATE INDEX messages_agent_sends ON messages(sender_session, created_at) WHERE routed_by = 'send' AND sender = 'agent';
CREATE INDEX messages_delivered ON messages(delivered_at) WHERE delivered_at IS NOT NULL;
CREATE INDEX messages_broadcast ON messages(broadcast_id) WHERE broadcast_id IS NOT NULL;
