import fs from 'node:fs';
import Fastify from 'fastify';
import fastifyCookie from '@fastify/cookie';
import fastifyStatic from '@fastify/static';
import { config } from './config.ts';
import { auditRepo } from './repo/audit.ts';
import { ensureAdmin } from './http/auth.ts';
import { registerApi } from './http/api.ts';
import { registerMcpRoute } from './http/mcp-route.ts';
import { sshPool } from './ssh/pool.ts';
import { taskManager } from './services/tasks.ts';

function httpsOptions() {
  if (!config.tls.enabled) return null;
  if (!config.tls.certFile || !config.tls.keyFile) throw new Error('TLS_ENABLED=true 时必须设置 TLS_CERT 和 TLS_KEY');
  return { cert: fs.readFileSync(config.tls.certFile), key: fs.readFileSync(config.tls.keyFile) };
}

const https = httpsOptions();
const app = Fastify({
  logger: { level: process.env.LOG_LEVEL ?? 'info' },
  trustProxy: config.trustProxy,
  bodyLimit: config.files.maxWriteBytes * 2 + 1024 * 1024,
  ...(https ? { https } : {}),
});

await app.register(fastifyCookie);

// The MCP client sends content-type on DELETE (session close) with no body; treat it as undefined
// instead of letting Fastify reject it with "Body cannot be empty".
app.addContentTypeParser('application/json', { parseAs: 'string' }, (_req, body, done) => {
  const text = typeof body === 'string' ? body.trim() : '';
  if (!text) return done(null, undefined);
  try {
    done(null, JSON.parse(text));
  } catch (err) {
    done(err as Error, undefined);
  }
});

registerApi(app);
registerMcpRoute(app);

app.get('/healthz', async () => ({ ok: true }));

if (fs.existsSync(config.webDist)) {
  await app.register(fastifyStatic, { root: config.webDist, wildcard: false });
  // SPA fallback for client-side routes such as /sudo/:id
  app.setNotFoundHandler((req, reply) => {
    if (req.method === 'GET' && !req.url.startsWith('/api/') && !req.url.startsWith('/mcp')) {
      return reply.sendFile('index.html');
    }
    return reply.code(404).send({ error: 'Not found' });
  });
} else {
  app.log.warn(`web panel not built (${config.webDist} missing); run "npm run build"`);
}

auditRepo.markInterrupted();
auditRepo.prune();
setInterval(() => auditRepo.prune(), 24 * 3600_000).unref();

const admin = ensureAdmin();
if (admin.created && admin.password) {
  app.log.warn(`created admin account "${config.admin.username}" with generated password: ${admin.password}  (change it in the panel)`);
}

const shutdown = async (signal: string) => {
  app.log.info(`${signal} received, shutting down`);
  taskManager.killAll();
  await app.close();
  sshPool.closeAll();
  process.exit(0);
};
process.on('SIGINT', () => void shutdown('SIGINT'));
process.on('SIGTERM', () => void shutdown('SIGTERM'));

await app.listen({ host: config.host, port: config.port });
app.log.info(`MCP endpoint: ${config.publicUrl}/mcp   panel: ${config.publicUrl}/`);
