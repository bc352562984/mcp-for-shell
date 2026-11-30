CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE servers (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  name               TEXT NOT NULL UNIQUE,
  host               TEXT NOT NULL,
  port               INTEGER NOT NULL DEFAULT 22,
  username           TEXT NOT NULL,
  auth_type          TEXT NOT NULL CHECK (auth_type IN ('password', 'key')),
  secret_enc         TEXT,
  passphrase_enc     TEXT,
  sudo_password_enc  TEXT,
  host_fingerprint   TEXT,
  tags               TEXT NOT NULL DEFAULT '[]',
  description        TEXT NOT NULL DEFAULT '',
  default_cwd        TEXT,
  readonly           INTEGER NOT NULL DEFAULT 0,
  blocked_paths      TEXT NOT NULL DEFAULT '[]',
  enabled            INTEGER NOT NULL DEFAULT 1,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);

CREATE TABLE api_tokens (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  name          TEXT NOT NULL,
  token_hash    TEXT NOT NULL UNIQUE,
  prefix        TEXT NOT NULL,
  server_scope  TEXT,
  revoked       INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  last_used_at  INTEGER
);

CREATE TABLE audit_logs (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  ts            INTEGER NOT NULL,
  finished_at   INTEGER,
  source        TEXT NOT NULL,
  token_id      INTEGER,
  token_name    TEXT,
  server_id     INTEGER,
  server_name   TEXT,
  kind          TEXT NOT NULL,
  action        TEXT NOT NULL,
  command       TEXT,
  path          TEXT,
  status        TEXT NOT NULL,
  exit_code     INTEGER,
  duration_ms   INTEGER,
  stdout_bytes  INTEGER,
  stderr_bytes  INTEGER,
  summary       TEXT,
  error         TEXT,
  batch_id      TEXT,
  task_id       TEXT,
  used_sudo     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_audit_ts ON audit_logs (ts);
CREATE INDEX idx_audit_server ON audit_logs (server_id, ts);
CREATE INDEX idx_audit_status ON audit_logs (status, ts);
