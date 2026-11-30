import { db, now } from '../db.ts';
import { randomToken, sha256 } from '../crypto.ts';

export interface ApiToken {
  id: number;
  name: string;
  prefix: string;
  /** null = all servers; otherwise server names allowed */
  serverScope: string[] | null;
  /** null = all tools; otherwise tool names (or group keys like "manage_servers") allowed */
  toolScope: string[] | null;
  revoked: boolean;
  createdAt: number;
  lastUsedAt: number | null;
}

interface Row {
  id: number;
  name: string;
  token_hash: string;
  prefix: string;
  server_scope: string | null;
  tool_scope: string | null;
  revoked: number;
  created_at: number;
  last_used_at: number | null;
}

function toToken(r: Row): ApiToken {
  return {
    id: r.id,
    name: r.name,
    prefix: r.prefix,
    serverScope: r.server_scope ? JSON.parse(r.server_scope) : null,
    toolScope: r.tool_scope ? JSON.parse(r.tool_scope) : null,
    revoked: !!r.revoked,
    createdAt: r.created_at,
    lastUsedAt: r.last_used_at,
  };
}

const TOKEN_PREFIX = 'mcps_';

export const tokensRepo = {
  list(): ApiToken[] {
    return (db.prepare('SELECT * FROM api_tokens ORDER BY created_at DESC').all() as unknown as Row[]).map(toToken);
  },
  /** Returns the plaintext token exactly once. */
  create(name: string, serverScope: string[] | null, toolScope: string[] | null = null): { token: string; record: ApiToken } {
    const token = TOKEN_PREFIX + randomToken(32);
    const res = db
      .prepare('INSERT INTO api_tokens (name, token_hash, prefix, server_scope, tool_scope, created_at) VALUES (?, ?, ?, ?, ?, ?)')
      .run(
        name,
        sha256(token),
        token.slice(0, TOKEN_PREFIX.length + 6),
        serverScope ? JSON.stringify(serverScope) : null,
        toolScope ? JSON.stringify(toolScope) : null,
        now(),
      );
    const row = db.prepare('SELECT * FROM api_tokens WHERE id = ?').get(Number(res.lastInsertRowid)) as unknown as Row;
    return { token, record: toToken(row) };
  },
  updateScope(id: number, serverScope: string[] | null): boolean {
    return (
      db.prepare('UPDATE api_tokens SET server_scope = ? WHERE id = ?').run(serverScope ? JSON.stringify(serverScope) : null, id)
        .changes > 0
    );
  },
  updateToolScope(id: number, toolScope: string[] | null): boolean {
    return (
      db.prepare('UPDATE api_tokens SET tool_scope = ? WHERE id = ?').run(toolScope ? JSON.stringify(toolScope) : null, id).changes > 0
    );
  },
  revoke(id: number): boolean {
    return db.prepare('UPDATE api_tokens SET revoked = 1 WHERE id = ?').run(id).changes > 0;
  },
  remove(id: number): boolean {
    return db.prepare('DELETE FROM api_tokens WHERE id = ?').run(id).changes > 0;
  },
  verify(token: string): ApiToken | undefined {
    const row = db.prepare('SELECT * FROM api_tokens WHERE token_hash = ? AND revoked = 0').get(sha256(token)) as Row | undefined;
    if (!row) return undefined;
    db.prepare('UPDATE api_tokens SET last_used_at = ? WHERE id = ?').run(now(), row.id);
    return toToken(row);
  },
  get(id: number): ApiToken | undefined {
    const row = db.prepare('SELECT * FROM api_tokens WHERE id = ?').get(id) as Row | undefined;
    return row && toToken(row);
  },
};
