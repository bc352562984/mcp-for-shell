import type { FastifyInstance, FastifyReply } from 'fastify';
import { z } from 'zod';
import { auditRepo } from '../repo/audit.ts';
import { serversRepo, type ServerInput, type ServerRecord } from '../repo/servers.ts';
import { tokensRepo } from '../repo/tokens.ts';
import { TOOL_CATALOG, TOOL_KEYS } from '../mcp/catalog.ts';
import { getPolicy, setPolicy, DEFAULT_POLICY } from '../policy.ts';
import { sshPool } from '../ssh/pool.ts';
import { registerRuntimeRoutes, runtimeOverview } from './runtime-routes.ts';
import { config } from '../config.ts';
import {
  adminUsername,
  changeAdminPassword,
  checkAdmin,
  clearLoginFailures,
  cookieOptions,
  createSession,
  destroySession,
  loginAllowed,
  recordLoginFailure,
  requireAdmin,
  SESSION_COOKIE,
} from './auth.ts';
import { closeTokenSessions } from './mcp-route.ts';

const serverSchema = z.object({
  name: z
    .string()
    .trim()
    .min(1)
    .max(64)
    .regex(/^[A-Za-z0-9._-]+$/, '名称只能包含字母、数字、点、下划线和短横线'),
  host: z.string().trim().min(1).max(255),
  port: z.number().int().min(1).max(65535).default(22),
  username: z.string().trim().min(1).max(64),
  authType: z.enum(['password', 'key']),
  secret: z.string().nullable().optional(),
  passphrase: z.string().nullable().optional(),
  sudoPassword: z.string().nullable().optional(),
  tags: z.array(z.string().trim().min(1).max(32)).max(20).default([]),
  description: z.string().max(500).default(''),
  defaultCwd: z
    .string()
    .trim()
    .nullable()
    .optional()
    .transform((v) => v || null),
  readonly: z.boolean().default(false),
  blockedPaths: z.array(z.string().trim().min(1)).default([]),
  enabled: z.boolean().default(true),
});

const idParam = z.object({ id: z.coerce.number().int().positive() });

function bad(reply: FastifyReply, err: unknown) {
  if (err instanceof z.ZodError) {
    return reply.code(400).send({ error: err.issues.map((i) => `${i.path.join('.')}: ${i.message}`).join('; ') });
  }
  return reply.code(400).send({ error: (err as Error).message });
}

export function registerApi(app: FastifyInstance) {
  // ---------- auth (public) ----------
  app.post('/api/auth/login', async (req, reply) => {
    const body = z.object({ username: z.string(), password: z.string() }).safeParse(req.body);
    if (!body.success) return reply.code(400).send({ error: '参数错误' });
    if (!loginAllowed(req.ip)) return reply.code(429).send({ error: '失败次数过多，请 15 分钟后再试' });
    if (!checkAdmin(body.data.username, body.data.password)) {
      recordLoginFailure(req.ip);
      return reply.code(401).send({ error: '用户名或密码错误' });
    }
    clearLoginFailures(req.ip);
    reply.setCookie(SESSION_COOKIE, createSession(), cookieOptions());
    return { ok: true, username: adminUsername() };
  });

  app.post('/api/auth/logout', async (req, reply) => {
    destroySession(req.cookies[SESSION_COOKIE]);
    reply.clearCookie(SESSION_COOKIE, { path: '/' });
    return { ok: true };
  });

  // ---------- everything below requires the admin session ----------
  app.register(async (r) => {
    r.addHook('preHandler', requireAdmin);

    r.get('/api/auth/me', async () => ({ username: adminUsername() }));

    r.post('/api/auth/password', async (req, reply) => {
      const body = z.object({ current: z.string(), next: z.string().min(8, '新密码至少 8 位') }).safeParse(req.body);
      if (!body.success) return bad(reply, body.error);
      if (!changeAdminPassword(body.data.current, body.data.next)) return reply.code(400).send({ error: '当前密码错误' });
      reply.clearCookie(SESSION_COOKIE, { path: '/' });
      return { ok: true };
    });

    r.get('/api/overview', async () => ({
      servers: serversRepo.listPublic().length,
      tokens: tokensRepo.list().filter((t) => !t.revoked).length,
      ...runtimeOverview(),
      publicUrl: config.publicUrl,
      tls: config.tls.enabled,
    }));

    // ---------- servers ----------
    r.get('/api/servers', async () => serversRepo.listPublic());

    r.post('/api/servers', async (req, reply) => {
      try {
        const input = serverSchema.parse(req.body) as ServerInput;
        if (serversRepo.getByName(input.name)) return reply.code(409).send({ error: '名称已存在' });
        return serversRepo.create(input);
      } catch (err) {
        return bad(reply, err);
      }
    });

    r.put('/api/servers/:id', async (req, reply) => {
      try {
        const { id } = idParam.parse(req.params);
        const input = serverSchema.parse(req.body) as ServerInput;
        const dup = serversRepo.getByName(input.name);
        if (dup && dup.id !== id) return reply.code(409).send({ error: '名称已存在' });
        const updated = serversRepo.update(id, input);
        if (!updated) return reply.code(404).send({ error: '不存在' });
        sshPool.retire(id);
        return updated;
      } catch (err) {
        return bad(reply, err);
      }
    });

    r.delete('/api/servers/:id', async (req, reply) => {
      const { id } = idParam.parse(req.params);
      sshPool.retire(id);
      return serversRepo.remove(id) ? { ok: true } : reply.code(404).send({ error: '不存在' });
    });

    r.post('/api/servers/:id/trust', async (req, reply) => {
      const { id } = idParam.parse(req.params);
      const body = z.object({ fingerprint: z.string().regex(/^SHA256:[A-Za-z0-9+/]+$/).nullable() }).safeParse(req.body);
      if (!body.success) return bad(reply, body.error);
      if (!serversRepo.get(id)) return reply.code(404).send({ error: '不存在' });
      serversRepo.setFingerprint(id, body.data.fingerprint);
      sshPool.retire(id);
      return serversRepo.getPublic(id);
    });

    // ---------- tokens ----------
    r.get('/api/tokens', async () => tokensRepo.list());

    r.get('/api/tools', async () => TOOL_CATALOG);

    const scopeArray = z.array(z.string().trim().min(1)).nullable();
    const toolScopeSchema = z
      .array(z.string().refine((k) => TOOL_KEYS.has(k), '未知的工具'))
      .nullable();

    r.post('/api/tokens', async (req, reply) => {
      const body = z
        .object({
          name: z.string().trim().min(1).max(64),
          serverScope: scopeArray.default(null),
          toolScope: toolScopeSchema.default(null),
        })
        .safeParse(req.body);
      if (!body.success) return bad(reply, body.error);
      return tokensRepo.create(
        body.data.name,
        body.data.serverScope?.length ? body.data.serverScope : null,
        // [] is meaningful for tools (only list_servers), so it is kept rather than collapsed to null.
        body.data.toolScope,
      );
    });

    r.put('/api/tokens/:id', async (req, reply) => {
      const { id } = idParam.parse(req.params);
      const body = z.object({ serverScope: scopeArray.optional(), toolScope: toolScopeSchema.optional() }).safeParse(req.body);
      if (!body.success) return bad(reply, body.error);
      if (!tokensRepo.get(id)) return reply.code(404).send({ error: '不存在' });
      if (body.data.serverScope !== undefined) {
        tokensRepo.updateScope(id, body.data.serverScope?.length ? body.data.serverScope : null);
      }
      if (body.data.toolScope !== undefined) {
        tokensRepo.updateToolScope(id, body.data.toolScope);
      }
      // Sessions cache the token's scope; drop them so the new scope applies.
      closeTokenSessions(id);
      return tokensRepo.get(id);
    });

    r.post('/api/tokens/:id/revoke', async (req, reply) => {
      const { id } = idParam.parse(req.params);
      if (!tokensRepo.revoke(id)) return reply.code(404).send({ error: '不存在' });
      closeTokenSessions(id);
      return { ok: true };
    });

    r.delete('/api/tokens/:id', async (req, reply) => {
      const { id } = idParam.parse(req.params);
      closeTokenSessions(id);
      return tokensRepo.remove(id) ? { ok: true } : reply.code(404).send({ error: '不存在' });
    });

    // ---------- audit & stats ----------
    const auditQuery = z.object({
      serverId: z.coerce.number().int().optional(),
      tokenId: z.coerce.number().int().optional(),
      status: z.string().optional(),
      kind: z.string().optional(),
      from: z.coerce.number().optional(),
      to: z.coerce.number().optional(),
      q: z.string().optional(),
      page: z.coerce.number().int().optional(),
      pageSize: z.coerce.number().int().optional(),
    });

    r.get('/api/audit', async (req, reply) => {
      const q = auditQuery.safeParse(req.query);
      if (!q.success) return bad(reply, q.error);
      return auditRepo.query(q.data);
    });

    r.get('/api/audit/export.csv', async (req, reply) => {
      const q = auditQuery.safeParse(req.query);
      if (!q.success) return bad(reply, q.error);
      const { rows } = auditRepo.query({ ...q.data, page: 1, pageSize: 1000 });
      const cols = ['id', 'ts', 'source', 'token_name', 'server_name', 'kind', 'action', 'command', 'path', 'status', 'exit_code', 'duration_ms', 'summary', 'error'];
      const esc = (v: unknown) => {
        if (v === null || v === undefined) return '';
        let s = String(v);
        // Neutralise spreadsheet formula injection.
        if (/^[=+\-@\t\r]/.test(s)) s = "'" + s;
        return /[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
      };
      const lines = [cols.join(',')];
      for (const row of rows as Record<string, unknown>[]) {
        lines.push(cols.map((c) => esc(c === 'ts' ? new Date(row[c] as number).toISOString() : row[c])).join(','));
      }
      reply.header('Content-Type', 'text/csv; charset=utf-8');
      reply.header('Content-Disposition', 'attachment; filename="audit.csv"');
      return '﻿' + lines.join('\n');
    });

    r.get('/api/stats', async (req) => {
      const { days } = z.object({ days: z.coerce.number().int().min(1).max(365).default(14) }).parse(req.query);
      return auditRepo.stats(days);
    });

    registerRuntimeRoutes(r);

    // ---------- policy ----------
    r.get('/api/policy', async () => ({ policy: getPolicy(), defaults: DEFAULT_POLICY }));

    r.put('/api/policy', async (req, reply) => {
      const body = z
        .object({
          commandBlacklist: z.array(z.object({ pattern: z.string().min(1), description: z.string().default('') })),
          blockedPaths: z.array(z.string().trim().min(1)),
        })
        .safeParse(req.body);
      if (!body.success) return bad(reply, body.error);
      try {
        setPolicy(body.data);
      } catch (err) {
        return reply.code(400).send({ error: `正则表达式无效：${(err as Error).message}` });
      }
      return getPolicy();
    });
  });
}

export type { ServerRecord };
