import { DatabaseSync } from 'node:sqlite';
import { config } from './config.ts';

export const db = new DatabaseSync(config.dbFile);
db.exec('PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;');

const migrations: string[] = [
  `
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
  `,
  /* migration 2: per-token tool allow-list */
  `ALTER TABLE api_tokens ADD COLUMN tool_scope TEXT;`,
];

function migrate() {
  db.exec('CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)');
  const row = db.prepare('SELECT version FROM schema_version').get() as { version: number } | undefined;
  let version = row?.version ?? 0;
  if (!row) db.prepare('INSERT INTO schema_version (version) VALUES (0)').run();
  while (version < migrations.length) {
    db.exec('BEGIN');
    try {
      db.exec(migrations[version]!);
      version += 1;
      db.prepare('UPDATE schema_version SET version = ?').run(version);
      db.exec('COMMIT');
    } catch (err) {
      db.exec('ROLLBACK');
      throw err;
    }
  }
}

migrate();

export function getSetting<T>(key: string, fallback: T): T {
  const row = db.prepare('SELECT value FROM settings WHERE key = ?').get(key) as { value: string } | undefined;
  return row ? (JSON.parse(row.value) as T) : fallback;
}

export function setSetting(key: string, value: unknown) {
  db.prepare('INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value').run(
    key,
    JSON.stringify(value),
  );
}

export function now() {
  return Date.now();
}
