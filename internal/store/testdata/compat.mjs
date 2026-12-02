// Both programs use the disposable DATA_DIR supplied by the Go test.
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import assert from 'node:assert/strict';

const legacySource = path.join(process.env.MCP_LEGACY_ROOT, 'server/src');
const load = file => import(pathToFileURL(path.join(legacySource, file)).href);
const { ensureAdmin, checkAdmin } = await load('http/auth.ts');
const { auditRepo } = await load('repo/audit.ts');
const { serversRepo } = await load('repo/servers.ts');
const { tokensRepo } = await load('repo/tokens.ts');
const { getSetting } = await load('db.ts');

const mode = process.argv[2];
if (mode === 'seed') {
  ensureAdmin();
  const server = serversRepo.create({
    name: 'legacy-fixture', host: 'example.invalid', port: 22,
    username: 'fixture', authType: 'key', secret: 'fixture-key-海',
    passphrase: 'fixture-passphrase', sudoPassword: 'fixture-sudo',
    tags: ['旧库'], description: 'legacy', defaultCwd: null, readonly: true,
    blockedPaths: [], enabled: true,
  });
  serversRepo.setFingerprint(server.id, 'SHA256:fixture');
  const { token } = tokensRepo.create('fixture', ['legacy-fixture'], []);
  const audit = auditRepo.start({actor: {source: 'mcp', tokenId: null, tokenName: 'fixture'},
    serverId: server.id, serverName: server.name, kind: 'exec', action: 'example', command: 'fixture'});
  auditRepo.finish(audit, {status: 'ok', durationMs: 2});
  console.log(JSON.stringify({ id: server.id, token }));
} else if (mode === 'read') {
  const updated = serversRepo.getByName('legacy-fixture');
  assert.equal(updated.secret, 'Go 密文');
  assert.equal(updated.passphrase, 'fixture-passphrase');
  assert.equal(updated.sudoPassword, null);
  assert.equal(updated.hostFingerprint, null);
  const token = tokensRepo.verify(process.argv[3]);
  assert.equal(token.name, 'new');
  assert.deepEqual(token.toolScope, ['list_servers']);
  assert.equal(token.serverScope, null);
  assert.equal(checkAdmin('fixture-admin', 'updated fixture password'), true);
  assert.deepEqual(getSetting('fixture-setting', null), { value: 42 });
  assert.equal(auditRepo.query({status:'interrupted'}).total, 1);
} else if (mode === 'read-restored') {
  const restored = serversRepo.getByName('legacy-fixture');
  assert.equal(restored.secret, 'fixture-key-海');
  assert.equal(restored.passphrase, 'fixture-passphrase');
  assert.equal(restored.sudoPassword, 'fixture-sudo');
  assert.equal(restored.host, 'example.invalid');
  assert.equal(restored.hostFingerprint, 'SHA256:fixture');
  const token = tokensRepo.verify(process.argv[3]);
  assert.equal(token.name, 'fixture');
  assert.deepEqual(token.toolScope, []);
  assert.deepEqual(token.serverScope, ['legacy-fixture']);
  assert.equal(checkAdmin('fixture-admin', 'initial fixture password'), true);
  assert.equal(checkAdmin('fixture-admin', 'updated fixture password'), false);
  assert.equal(getSetting('fixture-setting', null), null);
  assert.equal(auditRepo.query({status:'ok'}).total, 1);
  assert.equal(auditRepo.query({status:'interrupted'}).total, 0);
} else {
  throw new Error('Unknown compatibility fixture mode: ' + mode);
}
