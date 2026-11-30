import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import Fastify from 'fastify';

test('standalone and private MCP routes use their respective authentication sources', async () => {
  const data = await mkdtemp(join(tmpdir(), 'mcp-worker-auth-'));
  process.env.DATA_DIR = data;
  process.env.MASTER_KEY = '';
  const { db } = await import('../../../server/src/db.ts');
  const { tokensRepo } = await import('../../../server/src/repo/tokens.ts');
  const { registerMcpRoute } = await import('../../../server/src/http/mcp-route.ts');
  const standalone = Fastify();
  const worker = Fastify();
  try {
    registerMcpRoute(standalone);
    registerMcpRoute(worker, 'private-worker');
    const { token, record } = tokensRepo.create('fixture', null);
    const id = { 'x-mcp-token-id': String(record.id) };
    const bearer = { authorization: 'Bearer ' + token };
    // A well-formed but uninitialized call reaches the session check only
    // after the request has successfully authenticated.
    const request = (app, headers) => app.inject({ method: 'POST', url: '/mcp', headers, payload: {} });
    assert.equal((await request(standalone, id)).statusCode, 401);
    assert.equal((await request(worker, bearer)).statusCode, 401);
    assert.equal((await request(worker, { ...bearer, 'x-mcp-token-id': '01' })).statusCode, 401);
    assert.equal((await request(worker, id)).statusCode, 400);
    assert.equal(tokensRepo.get(record.id).lastUsedAt, null, 'worker never updates last_used_at');
    assert.equal((await request(standalone, bearer)).statusCode, 400);
    assert.ok(tokensRepo.get(record.id).lastUsedAt, 'standalone backend still verifies tokens');
    tokensRepo.revoke(record.id);
    const rejected = await request(worker, id);
    assert.equal(rejected.statusCode, 401);
    assert.equal(rejected.headers['www-authenticate'], 'Bearer realm="mcp-for-shell"');
    assert.equal(rejected.json().error.code, -32000);
  } finally {
    await Promise.all([worker.close(), standalone.close()]);
    db.close();
    await rm(data, { recursive: true, force: true });
  }
});
