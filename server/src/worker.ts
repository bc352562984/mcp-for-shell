// Private execution engine for the Go service. The parent owns admin sessions,
// startup migrations/maintenance and the only public listener.
import { createInterface } from 'node:readline';
import { once } from 'node:events';
import Fastify from 'fastify';
import { config } from './config.ts';
import { validatePatterns } from './policy.ts';
import { safeEqual } from './crypto.ts';
import { registerJsonParser } from './http/json-parser.ts';
import { closeTokenSessions, registerMcpRoute } from './http/mcp-route.ts';
import { registerRuntimeRoutes, runtimeOverview } from './http/runtime-routes.ts';
import { sshPool } from './ssh/pool.ts';
import { taskManager } from './services/tasks.ts';

const socket = process.argv[2];
if (!socket) throw new Error('missing parent socket');
const input = createInterface({ input: process.stdin });
const firstLine = once(input, 'line');
const app = Fastify({ logger: false, bodyLimit: config.files.maxWriteBytes * 2 + 1024 * 1024 });
let stopping = false;
async function stop() {
  if (stopping) return;
  stopping = true;
  const deadline = setTimeout(() => {
    sshPool.closeAll();
    process.exit(0);
  }, 6000);
  deadline.unref();
  // Stop accepting work and let command cancellations reach the remote host.
  const close = app.close();
  app.server.closeAllConnections();
  await Promise.all([close, taskManager.stop()]);
  sshPool.closeAll();
  process.exit(0);
}
input.once('close', () => void stop());
process.once('SIGTERM', () => void stop());
process.once('SIGINT', () => void stop());
const [key] = await firstLine as [string];
if (!/^[a-f0-9]{64}$/.test(key) || stopping) throw new Error('invalid parent handshake');
app.addHook('onRequest', async (req, reply) => {
  const credential = req.headers['x-mcp-worker-key'];
  if (typeof credential !== 'string' || !safeEqual(credential, key)) {
    return reply.code(403).send({ error: 'forbidden' });
  }
  delete req.headers['x-mcp-worker-key'];
});
registerJsonParser(app);
registerRuntimeRoutes(app);
registerMcpRoute(app, 'private-worker');
app.get('/internal/overview', async () => runtimeOverview());
app.post<{ Params: { id: string } }>('/internal/retire/:id', async (req) => {
  sshPool.retire(Number(req.params.id));
  return { ok: true };
});
app.post<{ Params: { id: string } }>('/internal/token/:id', async (req) => {
  closeTokenSessions(Number(req.params.id));
  return { ok: true };
});
app.post<{ Body: string[] }>('/internal/validate-patterns', async (req, reply) => {
  try {
    validatePatterns(req.body);
    return { ok: true };
  } catch (err) {
    return reply.code(400).send({ error: (err as Error).message });
  }
});
await app.listen({ path: socket });
process.stdout.write('ready\n');
