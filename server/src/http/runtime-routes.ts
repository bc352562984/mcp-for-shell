import type { FastifyInstance } from 'fastify';
import { z } from 'zod';
import { serversRepo } from '../repo/servers.ts';
import { probeServer, sshPool } from '../ssh/pool.ts';
import { sudoBroker } from '../sudo.ts';
import { taskManager } from '../services/tasks.ts';
import { mcpSessionCount } from './mcp-route.ts';

export function runtimeOverview() {
  return {
    mcpSessions: mcpSessionCount(),
    runningTasks: taskManager.runningCount(),
    pendingSudo: sudoBroker.list().length,
    sshConnections: sshPool.status(),
  };
}

// Mount behind the panel's admin guard or the private worker's guard.
export function registerRuntimeRoutes(r: FastifyInstance) {
  const idParam = z.object({ id: z.coerce.number().int().positive() });
  /** Connects once, reports the host key fingerprint and whether it matches the trusted one. */
  r.post('/api/servers/:id/test', async (req, reply) => {
    const { id } = idParam.parse(req.params);
    const server = serversRepo.get(id);
    if (!server) return reply.code(404).send({ error: '不存在' });
    const res = await probeServer(server);
    return {
      ...res,
      trusted: server.hostFingerprint,
      matches: !!res.fingerprint && res.fingerprint === server.hostFingerprint,
    };
  });

  // ---------- tasks ----------
  r.get('/api/tasks', async () => taskManager.list());

  r.get('/api/tasks/:id', async (req, reply) => {
    const { id } = z.object({ id: z.string() }).parse(req.params);
    const { since } = z.object({ since: z.coerce.number().int().min(0).default(0) }).parse(req.query);
    const out = taskManager.output(id, since, 200_000);
    return out ?? reply.code(404).send({ error: '不存在或已过期' });
  });

  r.post('/api/tasks/:id/kill', async (req, reply) => {
    const { id } = z.object({ id: z.string() }).parse(req.params);
    return taskManager.kill(id) ? { ok: true } : reply.code(404).send({ error: '不存在或已结束' });
  });

  // ---------- sudo ----------
  r.get('/api/sudo', async () => sudoBroker.list());

  r.get('/api/sudo/:id', async (req, reply) => {
    const { id } = z.object({ id: z.string() }).parse(req.params);
    return sudoBroker.get(id) ?? reply.code(404).send({ error: '请求不存在、已处理或已过期' });
  });

  r.post('/api/sudo/:id', async (req, reply) => {
    const { id } = z.object({ id: z.string() }).parse(req.params);
    const body = z.object({ password: z.string().min(1) }).safeParse(req.body);
    if (!body.success) return reply.code(400).send({ error: body.error.issues.map((issue) => issue.message).join('; ') });
    return sudoBroker.submit(id, body.data.password) ? { ok: true } : reply.code(404).send({ error: '请求不存在、已处理或已过期' });
  });

  r.post('/api/sudo/:id/cancel', async (req, reply) => {
    const { id } = z.object({ id: z.string() }).parse(req.params);
    return sudoBroker.cancel(id) ? { ok: true } : reply.code(404).send({ error: '请求不存在' });
  });
}
