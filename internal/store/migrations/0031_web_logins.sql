-- One-time login links of `curia web`: only the SHA-256 of the link's token is
-- stored, valid until expires_at and spent once (used_at).
CREATE TABLE web_logins (
  token_sha256 TEXT PRIMARY KEY, device TEXT NOT NULL, expires_at TEXT NOT NULL, used_at TEXT
);
