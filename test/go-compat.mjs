import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { cp, mkdtemp, rm } from 'node:fs/promises';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { DatabaseSync } from 'node:sqlite';
import { setTimeout as delay } from 'node:timers/promises';
import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { StreamableHTTPClientTransport } from '@modelcontextprotocol/sdk/client/streamableHttp.js';

const root = path.resolve(import.meta.dirname, '..');
if (!process.env.MCP_LEGACY_ROOT) throw new Error('Set MCP_LEGACY_ROOT to the legacy checkout (see README.md)');
const legacyRoot = path.resolve(process.env.MCP_LEGACY_ROOT);
const scratch = await mkdtemp(path.join(tmpdir(), 'mcp-shell-compat-'));
const dataDir = path.join(scratch, 'data');
const backupDir = path.join(scratch, 'before-upgrade');
const nodeCommand = [process.execPath, path.join(legacyRoot, 'server/src/index.ts')];
const admin = 'compat-admin';
const password = () => randomBytes(24).toString('base64url');
const initialPassword = password();
const nodePassword = password();
const goPassword = password();
const secrets = { secret: password(), passphrase: password(), sudoPassword: password() };
const newSecret = password();
const input = { name: 'fixture', host: '127.0.0.1', username: 'fixture', authType: 'password', tags: ['fixture'] };

async function availablePort() {
  const server = createServer();
  await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
  const port = server.address().port;
  await new Promise((resolve, reject) => server.close(err => err ? reject(err) : resolve()));
  return port;
}

// Each backend owns the database exclusively. Run the entrypoints directly so the project's
// .env never reaches the fixture. Empty MASTER_KEY selects the temporary master.key on disk.
async function withBackend(command, fn, nativeOnly = false) {
  const port = await availablePort();
  const url = 'http://127.0.0.1:' + port;
  const runtimeEnv = nativeOnly ? { PATH: scratch } : {};
  const child = spawn(command[0], command.slice(1), {
    cwd: root, windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'],
    env: {
      ...process.env, ...runtimeEnv, DATA_DIR: dataDir, MASTER_KEY: '', HOST: '127.0.0.1', PORT: String(port),
      PUBLIC_URL: url, TLS_ENABLED: 'false', TRUST_PROXY: 'false',
      ADMIN_USERNAME: admin, ADMIN_PASSWORD: initialPassword,
    },
  });
  let diagnostics = '';
  const capture = chunk => { diagnostics = (diagnostics + chunk.toString()).slice(-3000); };
  child.stdout.on('data', capture);
  child.stderr.on('data', capture);
  let spawnError;
  child.once('error', err => { spawnError = err; });
  const finished = new Promise(resolve => child.once('close', resolve));
  try {
    const deadline = Date.now() + 15_000;
    for (;;) {
      if (spawnError) throw spawnError;
      if (child.exitCode !== null || child.signalCode !== null || Date.now() >= deadline) {
        throw new Error('Backend failed to become ready: ' + diagnostics);
      }
      const res = await fetch(url + '/api/auth/me', { signal: AbortSignal.timeout(500) }).catch(() => null);
      if (res) {
        await res.arrayBuffer();
        assert.equal(res.status, 401, 'anonymous admin request');
        break;
      }
      await delay(75);
    }
    await fn(url);
  } finally {
    if (child.pid && child.exitCode === null && child.signalCode === null) {
      // Windows does not deliver SIGTERM. Terminate the fixture process tree.
      if (process.platform === 'win32') {
        spawnSync('taskkill.exe', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore', windowsHide: true });
      } else {
        child.kill('SIGTERM');
      }
    }
    const force = setTimeout(() => child.kill('SIGKILL'), 3000);
    try { await finished; } finally { clearTimeout(force); }
  }
}

function adminApi(url) {
  let cookie;
  return async (method, route, body, status = 200) => {
    const headers = {};
    if (cookie) headers.Cookie = cookie;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const response = await fetch(url + '/api/' + route, {
      method, headers, body: JSON.stringify(body), signal: AbortSignal.timeout(5000),
    });
    assert.equal(response.status, status, method + ' ' + route);
    const setCookie = response.headers.get('set-cookie');
    if (setCookie) cookie = setCookie.split(';')[0];
    return response.json();
  };
}

async function withClient(url, token, fn) {
  const client = new Client({ name: 'compat', version: '1' });
  const transport = new StreamableHTTPClientTransport(new URL('/mcp', url), {
    requestInit: { headers: { Authorization: 'Bearer ' + token } },
  });
  try {
    await client.connect(transport);
    assert.ok(transport.sessionId, 'Streamable HTTP returns a session id');
    await fn(client, transport.sessionId);
  } finally {
    await client.close();
  }
}

async function toolNames(client) {
  return (await client.listTools({}, { timeout: 5000 })).tools.map(tool => tool.name).sort();
}

// MCP names changed to avoid host-tool collisions; persisted permission keys stay compatible.
const goToolName = name => ['read_file', 'write_file', 'edit_file'].includes(name) ? 'ssh_' + name : name;

async function sessionStatus(url, token, sessionId) {
  const res = await fetch(url + '/mcp', {
    method: 'POST',
    headers: {
      Authorization: 'Bearer ' + token, 'mcp-session-id': sessionId, 'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
    },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
    signal: AbortSignal.timeout(5000),
  });
  await res.arrayBuffer();
  return res.status;
}

async function inspectCredentials(expected) {
  // Use the original decoder to check on-disk compatibility, including the file-based key.
  // Import it only after pointing its config at our already-seeded, stopped database.
  process.env.DATA_DIR = dataDir;
  process.env.MASTER_KEY = '';
  const { decryptOptional } = await import(pathToFileURL(path.join(legacyRoot, 'server/src/crypto.ts')).href);
  const db = new DatabaseSync(path.join(dataDir, 'mcp-shell.db'), { readOnly: true });
  try {
    const row = db.prepare('SELECT secret_enc, passphrase_enc, sudo_password_enc FROM servers WHERE name = ?').get(input.name);
    assert.ok(row, 'fixture exists in the shared database');
    for (const [column, plain] of Object.entries(expected)) {
      assert.ok(decryptOptional(row[column]) === plain, column + ' round trip');
    }
    return row;
  } finally {
    db.close();
  }
}

try {
  const goBinary = process.env.MCP_GO_BINARY
    ? path.resolve(process.env.MCP_GO_BINARY)
    : path.join(scratch, 'mcp-for-shell' + (process.platform === 'win32' ? '.exe' : ''));
  if (!process.env.MCP_GO_BINARY) {
    const build = spawnSync('go', ['build', '-o', goBinary, './cmd/mcp-for-shell'], { cwd: root, stdio: 'inherit', windowsHide: true });
    if (build.error) throw build.error;
    assert.equal(build.status, 0, 'Go build');
  }

  let serverId, legacy, issued;
  let legacyTools, legacyCatalog, legacyDefaults;
  await withBackend(nodeCommand, async url => {
    const api = adminApi(url);
    await api('POST', 'auth/login', { username: admin, password: initialPassword });
    await api('POST', 'auth/password', { current: initialPassword, next: nodePassword });
    await api('POST', 'auth/login', { username: admin, password: nodePassword });
    legacyCatalog = await api('GET', 'tools');
    legacyDefaults = (await api('GET', 'policy')).defaults;
    const server = await api('POST', 'servers', { ...input, ...secrets });
    serverId = server.id;
    await api('POST', 'servers', { ...input, name: 'hidden' });
    legacy = await api('POST', 'tokens', { name: 'node-created', toolScope: [], serverScope: [input.name] });
    await withClient(url, legacy.token, async client => { legacyTools = await toolNames(client); });
    assert.ok(legacyTools.includes('list_servers') && !legacyTools.includes('add_server'));
  });
  const original = await inspectCredentials({
    secret_enc: secrets.secret, passphrase_enc: secrets.passphrase, sudo_password_enc: secrets.sudoPassword,
  });
  await cp(dataDir, backupDir, { recursive: true });
  console.log('PASS Node fixture, SDK discovery and original credential format');

  await withBackend([goBinary, '-env-file='], async url => {
    const api = adminApi(url);
    await api('POST', 'auth/login', { username: admin, password: initialPassword }, 401);
    await api('POST', 'auth/login', { username: admin, password: nodePassword });
    const goCatalog = legacyCatalog.map(group => ({ ...group, tools: group.tools.map(goToolName) }));
    goCatalog.find(group => group.key === 'manage_servers').tools.push('test_server');
    goCatalog.push({"key":"trust_server_fingerprint","label":"确认首次 SSH 主机指纹","group":"管理","tools":["trust_server_fingerprint"],"explicit":true});
    const goTools = [...legacyTools.map(goToolName), 'list_environments', 'get_server'].sort();
    assert.deepEqual(await api('GET', 'tools'), goCatalog, 'panel catalog preserves legacy permission keys with prefixed MCP names');
    assert.deepEqual((await api('GET', 'policy')).defaults, legacyDefaults, 'default policy matches original Node backend');
    const server = await api('GET', 'servers/' + serverId);
    assert.ok(server?.hasSecret && server.hasPassphrase && server.hasSudoPassword);
    for (const name of Object.keys(secrets)) assert.ok(!(name in server), 'private field removed: ' + name);
    const edited = await api('PUT', 'servers/' + serverId, { ...input, secret: newSecret, passphrase: null });
    assert.ok(edited.hasSecret && !edited.hasPassphrase && edited.hasSudoPassword, 'replace, clear and preserve credentials');

    issued = await api('POST', 'tokens', { name: 'go-created', toolScope: [], serverScope: [input.name] });
    await withClient(url, legacy.token, async (client, sessionId) => {
      assert.deepEqual(await toolNames(client), goTools);
      const result = await client.callTool({ name: 'list_servers', arguments: { environment_id: 0 } });
      assert.ok(!result.isError);
      assert.deepEqual(JSON.parse(result.content[0].text).items.map(item => item.name), [input.name]);
      const denied = await client.callTool({ name: 'list_tasks', arguments: {} });
      assert.equal(denied.isError, true, 'discovery and authorization are independent for ordinary tools');
      assert.equal(await sessionStatus(url, issued.token, sessionId), 403, 'token cannot use another token’s session');
      await api('PUT', 'tokens/' + legacy.record.id, { toolScope: ['list_tasks'] });
      assert.equal(await sessionStatus(url, legacy.token, sessionId), 404, 'scope update expires existing sessions');
    });
    await withClient(url, legacy.token, async (client, sessionId) => {
      assert.deepEqual(await toolNames(client), goTools);
      const allowed = await client.callTool({ name: 'list_tasks', arguments: {} });
      assert.ok(!allowed.isError, 'new session sees the new tool scope');
      await api('POST', 'tokens/' + legacy.record.id + '/revoke');
      assert.equal(await sessionStatus(url, legacy.token, sessionId), 401, 'revocation rejects existing bearer');
    });
    await api('POST', 'auth/password', { current: nodePassword, next: goPassword });
    await api('GET', 'auth/me', undefined, 401);
  }, true);
  const changed = await inspectCredentials({ secret_enc: newSecret, passphrase_enc: null, sudo_password_enc: secrets.sudoPassword });
  assert.ok(changed.sudo_password_enc === original.sudo_password_enc, 'omitted credential preserves ciphertext');
  console.log('PASS Go reads Node data, updates credentials, rotates admin, invalidates MCP sessions with Node absent from PATH');

  await withBackend(nodeCommand, async url => {
    const api = adminApi(url);
    await api('POST', 'auth/login', { username: admin, password: nodePassword }, 401);
    await api('POST', 'auth/login', { username: admin, password: goPassword });
    const tokens = await api('GET', 'tokens');
    assert.equal(tokens.find(token => token.id === legacy.record.id)?.revoked, true);
    await withClient(url, issued.token, async client => { assert.deepEqual(await toolNames(client), legacyTools); });
  });
  console.log('PASS original Node backend reads Go credentials, password and token');

  // A deployment rollback restores the entire pre-upgrade snapshot. Verify
  // that path as well; upgrade-time writes are intentionally not in the backup.
  await rm(dataDir, { recursive: true, force: true });
  await cp(backupDir, dataDir, { recursive: true });
  await withBackend(nodeCommand, async url => {
    const api = adminApi(url);
    await api('POST', 'auth/login', { username: admin, password: nodePassword });
    const tokens = await api('GET', 'tokens');
    assert.equal(tokens.find(token => token.id === legacy.record.id)?.revoked, false);
    assert.ok(!tokens.some(token => token.id === issued.record.id), 'Go-created token is outside the restored snapshot');
    await withClient(url, legacy.token, async client => { assert.deepEqual(await toolNames(client), legacyTools); });
  });
  await inspectCredentials({ secret_enc: secrets.secret, passphrase_enc: secrets.passphrase, sudo_password_enc: secrets.sudoPassword });
  console.log('PASS restoring the complete pre-upgrade backup preserves original access and credentials');
} finally {
  await rm(scratch, { recursive: true, force: true, maxRetries: 3 });
}
