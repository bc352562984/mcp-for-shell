// Both programs use the disposable DATA_DIR supplied by the Go test.
import { ensureAdmin, checkAdmin } from '../../../server/src/http/auth.ts';
import { auditRepo } from '../../../server/src/repo/audit.ts';
import { serversRepo } from '../../../server/src/repo/servers.ts';
import { tokensRepo } from '../../../server/src/repo/tokens.ts';
import { getSetting } from '../../../server/src/db.ts';
import assert from 'node:assert/strict';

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
}
