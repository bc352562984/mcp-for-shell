import { db, now } from '../db.ts';
import { decryptOptional, encryptOptional } from '../crypto.ts';

export type AuthType = 'password' | 'key';

/** Server record with credentials decrypted. Never send this to clients. */
export interface ServerRecord {
  id: number;
  name: string;
  host: string;
  port: number;
  username: string;
  authType: AuthType;
  /** Password or private key (PEM), depending on authType. */
  secret: string | null;
  passphrase: string | null;
  sudoPassword: string | null;
  hostFingerprint: string | null;
  tags: string[];
  description: string;
  defaultCwd: string | null;
  readonly: boolean;
  blockedPaths: string[];
  enabled: boolean;
  createdAt: number;
  updatedAt: number;
}

/** Safe view for the panel and for AI clients. */
export interface ServerPublic {
  id: number;
  name: string;
  host: string;
  port: number;
  username: string;
  authType: AuthType;
  hasSecret: boolean;
  hasPassphrase: boolean;
  hasSudoPassword: boolean;
  hostFingerprint: string | null;
  tags: string[];
  description: string;
  defaultCwd: string | null;
  readonly: boolean;
  blockedPaths: string[];
  enabled: boolean;
  createdAt: number;
  updatedAt: number;
}

interface Row {
  id: number;
  name: string;
  host: string;
  port: number;
  username: string;
  auth_type: AuthType;
  secret_enc: string | null;
  passphrase_enc: string | null;
  sudo_password_enc: string | null;
  host_fingerprint: string | null;
  tags: string;
  description: string;
  default_cwd: string | null;
  readonly: number;
  blocked_paths: string;
  enabled: number;
  created_at: number;
  updated_at: number;
}

function toRecord(r: Row): ServerRecord {
  return {
    id: r.id,
    name: r.name,
    host: r.host,
    port: r.port,
    username: r.username,
    authType: r.auth_type,
    secret: decryptOptional(r.secret_enc),
    passphrase: decryptOptional(r.passphrase_enc),
    sudoPassword: decryptOptional(r.sudo_password_enc),
    hostFingerprint: r.host_fingerprint,
    tags: JSON.parse(r.tags),
    description: r.description,
    defaultCwd: r.default_cwd,
    readonly: !!r.readonly,
    blockedPaths: JSON.parse(r.blocked_paths),
    enabled: !!r.enabled,
    createdAt: r.created_at,
    updatedAt: r.updated_at,
  };
}

function toPublic(r: Row): ServerPublic {
  return {
    id: r.id,
    name: r.name,
    host: r.host,
    port: r.port,
    username: r.username,
    authType: r.auth_type,
    hasSecret: !!r.secret_enc,
    hasPassphrase: !!r.passphrase_enc,
    hasSudoPassword: !!r.sudo_password_enc,
    hostFingerprint: r.host_fingerprint,
    tags: JSON.parse(r.tags),
    description: r.description,
    defaultCwd: r.default_cwd,
    readonly: !!r.readonly,
    blockedPaths: JSON.parse(r.blocked_paths),
    enabled: !!r.enabled,
    createdAt: r.created_at,
    updatedAt: r.updated_at,
  };
}

export interface ServerInput {
  name: string;
  host: string;
  port: number;
  username: string;
  authType: AuthType;
  /** undefined = keep existing, null/'' = clear */
  secret?: string | null;
  passphrase?: string | null;
  sudoPassword?: string | null;
  tags: string[];
  description: string;
  defaultCwd: string | null;
  readonly: boolean;
  blockedPaths: string[];
  enabled: boolean;
}

export const serversRepo = {
  listPublic(): ServerPublic[] {
    return (db.prepare('SELECT * FROM servers ORDER BY name').all() as unknown as Row[]).map(toPublic);
  },
  getPublic(id: number): ServerPublic | undefined {
    const r = db.prepare('SELECT * FROM servers WHERE id = ?').get(id) as Row | undefined;
    return r && toPublic(r);
  },
  get(id: number): ServerRecord | undefined {
    const r = db.prepare('SELECT * FROM servers WHERE id = ?').get(id) as Row | undefined;
    return r && toRecord(r);
  },
  getByName(name: string): ServerRecord | undefined {
    const r = db.prepare('SELECT * FROM servers WHERE name = ?').get(name) as Row | undefined;
    return r && toRecord(r);
  },
  create(input: ServerInput): ServerPublic {
    const ts = now();
    const res = db
      .prepare(
        `INSERT INTO servers (name, host, port, username, auth_type, secret_enc, passphrase_enc, sudo_password_enc,
          tags, description, default_cwd, readonly, blocked_paths, enabled, created_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      )
      .run(
        input.name,
        input.host,
        input.port,
        input.username,
        input.authType,
        encryptOptional(input.secret),
        encryptOptional(input.passphrase),
        encryptOptional(input.sudoPassword),
        JSON.stringify(input.tags),
        input.description,
        input.defaultCwd,
        input.readonly ? 1 : 0,
        JSON.stringify(input.blockedPaths),
        input.enabled ? 1 : 0,
        ts,
        ts,
      );
    return this.getPublic(Number(res.lastInsertRowid))!;
  },
  update(id: number, input: ServerInput): ServerPublic | undefined {
    const existing = db.prepare('SELECT * FROM servers WHERE id = ?').get(id) as Row | undefined;
    if (!existing) return undefined;
    const pick = (value: string | null | undefined, current: string | null) =>
      value === undefined ? current : encryptOptional(value);
    // Changing the endpoint invalidates the trusted host key.
    const endpointChanged = existing.host !== input.host || existing.port !== input.port;
    db.prepare(
      `UPDATE servers SET name = ?, host = ?, port = ?, username = ?, auth_type = ?, secret_enc = ?, passphrase_enc = ?,
        sudo_password_enc = ?, host_fingerprint = ?, tags = ?, description = ?, default_cwd = ?, readonly = ?,
        blocked_paths = ?, enabled = ?, updated_at = ? WHERE id = ?`,
    ).run(
      input.name,
      input.host,
      input.port,
      input.username,
      input.authType,
      pick(input.secret, existing.secret_enc),
      pick(input.passphrase, existing.passphrase_enc),
      pick(input.sudoPassword, existing.sudo_password_enc),
      endpointChanged ? null : existing.host_fingerprint,
      JSON.stringify(input.tags),
      input.description,
      input.defaultCwd,
      input.readonly ? 1 : 0,
      JSON.stringify(input.blockedPaths),
      input.enabled ? 1 : 0,
      now(),
      id,
    );
    return this.getPublic(id);
  },
  setFingerprint(id: number, fingerprint: string | null) {
    db.prepare('UPDATE servers SET host_fingerprint = ?, updated_at = ? WHERE id = ?').run(fingerprint, now(), id);
  },
  remove(id: number): boolean {
    return db.prepare('DELETE FROM servers WHERE id = ?').run(id).changes > 0;
  },
};
