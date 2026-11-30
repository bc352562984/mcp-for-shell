import { db, now } from '../db.ts';
import { config } from '../config.ts';

export type AuditKind = 'exec' | 'file' | 'task' | 'batch' | 'manage';
export type AuditStatus = 'running' | 'ok' | 'error' | 'blocked' | 'timeout' | 'killed' | 'interrupted';

/** Who triggered an operation. */
export interface Actor {
  source: 'mcp' | 'panel';
  tokenId: number | null;
  tokenName: string | null;
}

export interface AuditStart {
  actor: Actor;
  serverId: number | null;
  serverName: string | null;
  kind: AuditKind;
  action: string;
  command?: string | null;
  path?: string | null;
  batchId?: string | null;
  taskId?: string | null;
}

export interface AuditFinish {
  status: AuditStatus;
  exitCode?: number | null;
  durationMs?: number | null;
  stdoutBytes?: number | null;
  stderrBytes?: number | null;
  summary?: string | null;
  error?: string | null;
  usedSudo?: boolean;
}

export function makeSummary(stdout: string, stderr: string): string {
  const max = config.audit.summaryChars;
  const text = [stdout.trim(), stderr.trim() ? `[stderr] ${stderr.trim()}` : ''].filter(Boolean).join('\n');
  return text.length > max ? text.slice(0, max) + '…' : text;
}

export const auditRepo = {
  start(e: AuditStart): number {
    const res = db
      .prepare(
        `INSERT INTO audit_logs (ts, source, token_id, token_name, server_id, server_name, kind, action, command, path, status, batch_id, task_id)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'running', ?, ?)`,
      )
      .run(
        now(),
        e.actor.source,
        e.actor.tokenId,
        e.actor.tokenName,
        e.serverId,
        e.serverName,
        e.kind,
        e.action,
        e.command ?? null,
        e.path ?? null,
        e.batchId ?? null,
        e.taskId ?? null,
      );
    return Number(res.lastInsertRowid);
  },

  finish(id: number, f: AuditFinish) {
    db.prepare(
      `UPDATE audit_logs SET finished_at = ?, status = ?, exit_code = ?, duration_ms = ?, stdout_bytes = ?, stderr_bytes = ?,
        summary = ?, error = ?, used_sudo = ? WHERE id = ?`,
    ).run(
      now(),
      f.status,
      f.exitCode ?? null,
      f.durationMs ?? null,
      f.stdoutBytes ?? null,
      f.stderrBytes ?? null,
      f.summary ?? null,
      f.error ?? null,
      f.usedSudo ? 1 : 0,
      id,
    );
  },

  /** Convenience for operations that are rejected before they start. */
  blocked(e: AuditStart, reason: string) {
    const id = this.start(e);
    this.finish(id, { status: 'blocked', error: reason, durationMs: 0 });
  },

  /** Any row left 'running' at startup belongs to a previous process. */
  markInterrupted() {
    db.prepare(`UPDATE audit_logs SET status = 'interrupted', finished_at = ? WHERE status = 'running'`).run(now());
  },

  prune() {
    const cutoff = now() - config.audit.retainDays * 86400_000;
    db.prepare('DELETE FROM audit_logs WHERE ts < ?').run(cutoff);
  },

  query(q: AuditQuery) {
    const where: string[] = [];
    const params: (string | number)[] = [];
    if (q.serverId) {
      where.push('server_id = ?');
      params.push(q.serverId);
    }
    if (q.tokenId) {
      where.push('token_id = ?');
      params.push(q.tokenId);
    }
    if (q.status) {
      where.push('status = ?');
      params.push(q.status);
    }
    if (q.kind) {
      where.push('kind = ?');
      params.push(q.kind);
    }
    if (q.from) {
      where.push('ts >= ?');
      params.push(q.from);
    }
    if (q.to) {
      where.push('ts <= ?');
      params.push(q.to);
    }
    if (q.q) {
      where.push(`(command LIKE ? ESCAPE '\\' OR path LIKE ? ESCAPE '\\' OR summary LIKE ? ESCAPE '\\')`);
      const like = `%${q.q.replace(/[%_]/g, (m) => '\\' + m)}%`;
      params.push(like, like, like);
    }
    const whereSql = where.length ? 'WHERE ' + where.join(' AND ') : '';
    const total = (db.prepare(`SELECT COUNT(*) AS n FROM audit_logs ${whereSql}`).get(...params) as { n: number }).n;
    const pageSize = Math.min(Math.max(q.pageSize ?? 50, 1), 1000);
    const page = Math.max(q.page ?? 1, 1);
    const rows = db
      .prepare(`SELECT * FROM audit_logs ${whereSql} ORDER BY id DESC LIMIT ? OFFSET ?`)
      .all(...params, pageSize, (page - 1) * pageSize);
    return { total, page, pageSize, rows };
  },

  stats(days: number) {
    const since = now() - days * 86400_000;
    const terminal = `status != 'running'`;
    const totals = db
      .prepare(
        `SELECT COUNT(*) AS total,
           SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END) AS ok,
           SUM(CASE WHEN status IN ('error', 'timeout', 'killed', 'interrupted') THEN 1 ELSE 0 END) AS failed,
           SUM(CASE WHEN status = 'blocked' THEN 1 ELSE 0 END) AS blocked,
           SUM(CASE WHEN used_sudo = 1 THEN 1 ELSE 0 END) AS sudo,
           AVG(duration_ms) AS avg_duration_ms
         FROM audit_logs WHERE ts >= ? AND ${terminal}`,
      )
      .get(since);
    // Bucket by local day (server's local time zone).
    const daily = db
      .prepare(
        `SELECT strftime('%Y-%m-%d', ts / 1000, 'unixepoch', 'localtime') AS day,
           COUNT(*) AS total,
           SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END) AS ok,
           SUM(CASE WHEN status IN ('error', 'timeout', 'killed', 'interrupted') THEN 1 ELSE 0 END) AS failed,
           SUM(CASE WHEN status = 'blocked' THEN 1 ELSE 0 END) AS blocked
         FROM audit_logs WHERE ts >= ? AND ${terminal} GROUP BY day ORDER BY day`,
      )
      .all(since);
    const byServer = db
      .prepare(
        `SELECT server_name AS name, COUNT(*) AS total,
           SUM(CASE WHEN status != 'ok' THEN 1 ELSE 0 END) AS failed, AVG(duration_ms) AS avg_duration_ms
         FROM audit_logs WHERE ts >= ? AND ${terminal} AND server_name IS NOT NULL
         GROUP BY server_name ORDER BY total DESC LIMIT 20`,
      )
      .all(since);
    const byToken = db
      .prepare(
        `SELECT COALESCE(token_name, '(panel)') AS name, COUNT(*) AS total
         FROM audit_logs WHERE ts >= ? AND ${terminal} GROUP BY name ORDER BY total DESC LIMIT 20`,
      )
      .all(since);
    const byKind = db
      .prepare(`SELECT kind AS name, COUNT(*) AS total FROM audit_logs WHERE ts >= ? AND ${terminal} GROUP BY kind`)
      .all(since);
    const commandRows = db
      .prepare(`SELECT command FROM audit_logs WHERE ts >= ? AND command IS NOT NULL AND kind IN ('exec', 'task', 'batch')`)
      .all(since) as { command: string }[];
    const counts = new Map<string, number>();
    for (const { command } of commandRows) {
      const key = commandHead(command);
      if (key) counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    const topCommands = [...counts.entries()]
      .sort((a, b) => b[1] - a[1])
      .slice(0, 15)
      .map(([name, total]) => ({ name, total }));
    return { days, totals, daily, byServer, byToken, byKind, topCommands };
  },
};

/** First program name of a command, ignoring sudo/env prefixes. */
function commandHead(command: string): string {
  const words = command.trim().split(/\s+/);
  for (const w of words) {
    if (w === 'sudo' || w.startsWith('-') || /^[A-Za-z_][A-Za-z0-9_]*=/.test(w)) continue;
    return w.replace(/^.*\//, '').slice(0, 40);
  }
  return '';
}

export interface AuditQuery {
  serverId?: number;
  tokenId?: number;
  status?: string;
  kind?: string;
  from?: number;
  to?: number;
  q?: string;
  page?: number;
  pageSize?: number;
}
