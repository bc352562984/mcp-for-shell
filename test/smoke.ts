/**
 * End-to-end smoke test against a running server and a real sshd.
 *   BASE=http://localhost:8787 ADMIN_PASSWORD=... SSH_HOST=127.0.0.1 SSH_PORT=2222 SSH_USER=devops SSH_PASS=... \
 *   node test/smoke.ts
 */
import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { StreamableHTTPClientTransport } from '@modelcontextprotocol/sdk/client/streamableHttp.js';

const BASE = process.env.BASE ?? 'http://localhost:8787';
const env = (k: string, d?: string) => process.env[k] ?? d ?? (() => { throw new Error(`missing ${k}`); })();

let cookie = '';
async function api<T = any>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(BASE + path, {
    method,
    headers: body === undefined ? { cookie } : { 'content-type': 'application/json', cookie },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const set = res.headers.get('set-cookie');
  if (set) cookie = set.split(';')[0]!;
  const data = await res.json();
  if (!res.ok) throw new Error(`${method} ${path} -> ${res.status} ${JSON.stringify(data)}`);
  return data as T;
}

// Explicit inventory search for fixture cleanup; ordinary UI/MCP calls stay scoped.
async function serverSearch(query: string): Promise<any[]> {
  const result: any[] = [];
  for (let page = 1;; page++) {
    const data = await api('GET', `/api/servers?allEnvironments=true&pageSize=100&page=${page}&query=${encodeURIComponent(query)}`);
    result.push(...data.rows);
    if (page * data.pageSize >= data.total) return result;
  }
}

let failures = 0;
function check(name: string, cond: boolean, detail?: unknown) {
  console.log(`${cond ? 'PASS' : 'FAIL'}  ${name}`);
  if (!cond) {
    failures++;
    if (detail !== undefined) console.log('      ', typeof detail === 'string' ? detail : JSON.stringify(detail, null, 2));
  }
}

const textOf = (r: any) => (r.content as { text: string }[]).map((c) => c.text).join('\n');

await api('POST', '/api/auth/login', { username: env('ADMIN_USERNAME', 'admin'), password: env('ADMIN_PASSWORD') });

// Fresh server record
for (const s of await serverSearch('smoke-')) if (s.name.startsWith('smoke-')) await api('DELETE', `/api/servers/${s.id}`);
const srv = await api('POST', '/api/servers', {
  name: 'smoke-local',
  host: env('SSH_HOST', '127.0.0.1'),
  port: Number(env('SSH_PORT', '22')),
  username: env('SSH_USER'),
  authType: 'password',
  secret: env('SSH_PASS'),
  tags: ['smoke'],
  description: 'smoke test target',
});
const probe = await api('POST', `/api/servers/${srv.id}/test`);
check('probe reports untrusted fingerprint before authentication', !probe.matches && /^SHA256:/.test(probe.fingerprint), probe);

const { token } = await api('POST', '/api/tokens', { name: 'smoke' });
const client = new Client({ name: 'smoke', version: '0' });
await client.connect(new StreamableHTTPClientTransport(new URL(BASE + '/mcp'), { requestInit: { headers: { Authorization: `Bearer ${token}` } } }));
const call = (name: string, args: Record<string, unknown>) => client.callTool({ name, arguments: args });

let r: any = await call('exec_command', { server: 'smoke-local', command: 'echo hi' });
check('exec refused before fingerprint trusted', r.isError && textOf(r).includes('指纹'), textOf(r));

await api('POST', `/api/servers/${srv.id}/trust`, { fingerprint: probe.fingerprint });

const verified = await api('POST', `/api/servers/${srv.id}/test`);
check('trusted SSH authentication succeeds', verified.ok && verified.matches, verified);
const tools = await client.listTools();
check('tools listed', tools.tools.length >= 14, tools.tools.map((t) => t.name));
const listedNames = tools.tools.map((t) => t.name);
for (const oldName of ['read_file', 'write_file', 'edit_file']) {
  check(`${oldName} exposed only with ssh_ prefix`, listedNames.includes(`ssh_${oldName}`) && !listedNames.includes(oldName), listedNames);
}

r = await call('list_servers', { environment_id: 0 });
check('list_servers shows server', textOf(r).includes('smoke-local'));
const checkEnv = await api('POST', '/api/environments', { name: `smoke-inventory-${srv.id}-${Date.now()}` });
try {
  await api('PATCH', `/api/servers/${srv.id}/environment`, { environmentId: checkEnv.id });
  r = await call('list_servers', { environment: checkEnv.name, tag: 'smoke' });
  const page = JSON.parse(textOf(r));
  const members = page.items;
  check('list_servers intersects environment and tag', members.length === 1 && members[0].name === srv.name && page.environment_id === checkEnv.id);
  r = await call('list_servers', { environment: checkEnv.name, tag: 'missing-smoke-tag' });
  check('nonmatching environment/tag intersection is empty', JSON.parse(textOf(r)).items.length === 0);
} finally {
  await api('DELETE', `/api/environments/${checkEnv.id}`);
}
r = await call('list_servers', { environment: '未分组', tag: 'smoke' });
check('deleting environment returns server to ungrouped', JSON.parse(textOf(r)).environment_id === 0 && JSON.parse(textOf(r)).items.some((s: any) => s.name === srv.name));

r = await call('exec_command', { server: 'smoke-local', command: 'echo hello; echo oops >&2; exit 3' });
check('exec stdout/stderr/exit', textOf(r).includes('hello') && textOf(r).includes('oops') && textOf(r).includes('exit_code: 3') && r.isError, textOf(r));

r = await call('exec_command', { server: 'smoke-local', command: 'pwd; echo $FOO', cwd: '/tmp', env: { FOO: "a'b" } });
check('exec cwd + env quoting', textOf(r).includes('/tmp') && textOf(r).includes("a'b"), textOf(r));

r = await call('exec_command', { server: 'smoke-local', command: 'cat' });
check('stdin is closed (cat returns)', textOf(r).includes('exit_code: 0'), textOf(r));

r = await call('exec_command', { server: 'smoke-local', command: 'sleep 30', timeout_ms: 1500 });
check('timeout kills', textOf(r).includes('status: timeout'), textOf(r));
await new Promise((res) => setTimeout(res, 2500));
r = await call('exec_command', { server: 'smoke-local', command: `ps -eo args | grep -x 'sleep 30' || echo none` });
check('timed-out process is gone', textOf(r).includes('none'), textOf(r));

const { policy } = await api('GET', '/api/policy');
const marker = `mcp_smoke_block_${Date.now()}`;
const blockedFile = `/tmp/${marker}`;
try {
  await api('PUT', '/api/policy', {
    commandBlacklist: [...policy.commandBlacklist, { pattern: marker, description: 'smoke test' }],
    blockedPaths: [...policy.blockedPaths, blockedFile],
  });
  r = await call('exec_command', { server: 'smoke-local', command: `echo ${marker}` });
  check('blacklist blocks a marked echo', r.isError && textOf(r).includes('拦截'), textOf(r));
  r = await call('ssh_read_file', { server: 'smoke-local', path: blockedFile });
  check('blocked path', r.isError && textOf(r).includes('禁止'), textOf(r));
} finally {
  await api('PUT', '/api/policy', policy);
}

r = await call('exec_command', { server: 'smoke-local', command: 'seq 1 200000' });
check('large output truncated', textOf(r).includes('省略') && textOf(r).includes('200000'), textOf(r).slice(0, 300));

// --- sudo with panel-entered password ---
const sudoCall = call('exec_command', { server: 'smoke-local', command: 'sudo id -u && sudo whoami' });
let pending: any[] = [];
for (let i = 0; i < 40 && !pending.length; i++) {
  await new Promise((res) => setTimeout(res, 250));
  pending = await api('GET', '/api/sudo');
}
check('sudo request appears in panel', pending.length === 1, pending);
if (pending[0]) {
  await api('POST', `/api/sudo/${pending[0].id}`, { password: 'wrong-password' });
  // sudo rejects it and prompts again -> a second panel request
  let second: any[] = [];
  for (let i = 0; i < 40 && !second.length; i++) {
    await new Promise((res) => setTimeout(res, 250));
    second = (await api<any[]>('GET', '/api/sudo')).filter((p) => p.id !== pending[0].id);
  }
  check('wrong password -> new request', second.length === 1 && second[0].reason.includes('拒绝'), second);
  if (second[0]) await api('POST', `/api/sudo/${second[0].id}`, { password: env('SSH_PASS') });
}
r = await sudoCall;
check('sudo command succeeds with panel password', textOf(r).includes('\n0\n') || /stdout ---\n0\nroot/.test(textOf(r)), textOf(r));
check('sudo prompt marker not leaked', !textOf(r).includes('__MCP_'), textOf(r));

// --- stored sudo password ---
const full = await api('GET', `/api/servers/${srv.id}`);
await api('PUT', `/api/servers/${srv.id}`, { ...full, sudoPassword: env('SSH_PASS'), secret: undefined });
r = await call('exec_command', { server: 'smoke-local', command: 'sudo -k; sudo whoami' });
check('stored sudo password used automatically', textOf(r).includes('root') && (await api<any[]>('GET', '/api/sudo')).length === 0, textOf(r));

// --- files ---
await api('PUT', `/api/servers/${srv.id}`, { ...full, defaultSudo: true });
r = await call('exec_command', { server: 'smoke-local', command: 'id -u && whoami' });
check('per-server default sudo applies to each command', !r.isError && textOf(r).includes('0\nroot'), textOf(r));
r = await call('exec_command', { server: 'smoke-local', command: '(id -u && whoami); exec id -u' });
check('default sudo supports nested shells and exec', !r.isError && textOf(r).includes('0\nroot\n0'), textOf(r));
r = await call('exec_batch', { servers: ['smoke-local'], command: 'id -un' });
check('batch inherits per-server default sudo', !r.isError && textOf(r).trimEnd().endsWith('\nroot'), textOf(r));
r = await call('start_task', { server: 'smoke-local', command: 'id -u' });
const elevatedTaskId = JSON.parse(textOf(r)).task_id;
for (let i = 0; i < 40; i++) {
  r = await call('get_task_output', { task_id: elevatedTaskId, wait_ms: 300 });
  if (textOf(r).includes('state: ok')) break;
  await new Promise(resolve => setTimeout(resolve, 100));
}
const jobOutput = textOf(r).split('--- output ---\n')[1] ?? '';
check('single-host background task inherits default sudo', textOf(r).includes('state: ok') && jobOutput.split('\n').includes('0'), textOf(r));
await api('PUT', `/api/servers/${srv.id}`, { ...full, defaultSudo: false });
const dir = `/tmp/smoke-${Date.now()}`;
r = await call('make_dir', { server: 'smoke-local', path: dir });
r = await call('ssh_write_file', { server: 'smoke-local', path: `${dir}/a.txt`, content: 'line1\nline2\nline3\n' });
check('ssh_write_file', !r.isError, textOf(r));
r = await call('ssh_read_file', { server: 'smoke-local', path: `${dir}/a.txt`, offset: 2, limit: 1 });
check('ssh_read_file line range', textOf(r).endsWith('line2'), textOf(r));
r = await call('ssh_edit_file', { server: 'smoke-local', path: `${dir}/a.txt`, old_text: 'line2', new_text: 'LINE-TWO', backup: true });
check('ssh_edit_file', !r.isError, textOf(r));
r = await call('ssh_read_file', { server: 'smoke-local', path: `${dir}/a.txt` });
check('edit applied', textOf(r).includes('LINE-TWO'), textOf(r));
await api('PUT', `/api/servers/${srv.id}`, { ...full, readonly: true });
try {
  r = await call('ssh_read_file', { server: 'smoke-local', path: `${dir}/a.txt` });
  check('prefixed read works on readonly server', !r.isError && textOf(r).includes('LINE-TWO'), textOf(r));
  r = await call('ssh_write_file', { server: 'smoke-local', path: `${dir}/a.txt`, content: 'blocked' });
  check('prefixed write blocked on readonly server', r.isError && textOf(r).includes('只读'), textOf(r));
  r = await call('ssh_edit_file', { server: 'smoke-local', path: `${dir}/a.txt`, old_text: 'LINE-TWO', new_text: 'blocked' });
  check('prefixed edit blocked on readonly server', r.isError && textOf(r).includes('只读'), textOf(r));
} finally {
  await api('PUT', `/api/servers/${srv.id}`, { ...full, readonly: false });
}
r = await call('list_dir', { server: 'smoke-local', path: dir });
check('list_dir shows backup', textOf(r).includes('a.txt.bak'), textOf(r));
r = await call('ssh_write_file', { server: 'smoke-local', path: `${dir}/a.txt`, content: 'x', mode: 'create' });
check('create refuses existing', r.isError, textOf(r));
const rootFile = `${dir}/sudo-fixture.conf`;
r = await call('ssh_write_file', { server: 'smoke-local', path: rootFile, content: 'k=v\n', use_sudo: true });
check('sudo write to temporary fixture', !r.isError, textOf(r));
r = await call('ssh_read_file', { server: 'smoke-local', path: rootFile, use_sudo: true });
check('sudo read', textOf(r).includes('k=v'), textOf(r));
r = await call('remove_path', { server: 'smoke-local', path: rootFile, use_sudo: true });
check('sudo remove', !r.isError, textOf(r));
r = await call('remove_path', { server: 'smoke-local', path: dir, recursive: true });
check('remove dir', !r.isError, textOf(r));

// --- background tasks ---
r = await call('start_task', { server: 'smoke-local', command: 'for i in 1 2 3; do echo tick $i; sleep 1; done' });
const taskId = JSON.parse(textOf(r)).task_id;
check('start_task returns id', !!taskId, textOf(r));
let offset = 0;
let collected = '';
for (let i = 0; i < 20; i++) {
  r = await call('get_task_output', { task_id: taskId, since: offset, wait_ms: 2000 });
  const t = textOf(r);
  offset = Number(/next_offset: (\d+)/.exec(t)![1]);
  collected += t.split('--- output ---\n')[1] ?? '';
  if (/state: (ok|error)/.test(t)) break;
}
check('incremental task output', collected.includes('tick 1') && collected.includes('tick 3') && textOf(r).includes('state: ok'), collected);

r = await call('start_task', { server: 'smoke-local', command: 'sleep 300' });
const longId = JSON.parse(textOf(r)).task_id;
await new Promise((res) => setTimeout(res, 800));
r = await call('kill_task', { task_id: longId });
await new Promise((res) => setTimeout(res, 3500));
r = await call('get_task_output', { task_id: longId });
check('kill_task', textOf(r).includes('state: killed'), textOf(r));

// --- batch ---
r = await call('exec_batch', { environment_id: 0, tag: 'smoke', command: 'hostname' });
check('exec_batch by tag', textOf(r).includes('成功 1/1'), textOf(r));
r = await call('exec_batch', { environment_id: 0, tag: 'smoke', command: 'echo bg', background: true });
check('exec_batch background', textOf(r).includes('task_id'), textOf(r));

// --- audit & stats ---
const audit = await api('GET', '/api/audit?pageSize=200');
check('audit rows recorded', audit.total > 20, audit.total);
check('audit has blocked row', audit.rows.some((x: any) => x.status === 'blocked'));
check('audit never stores sudo password', !JSON.stringify(audit.rows).includes(env('SSH_PASS')));
const stats = await api('GET', '/api/stats?days=1');
check('stats totals', stats.totals.total > 0 && stats.topCommands.length > 0, stats.totals);

// --- scope ---
const scoped = await api('POST', '/api/tokens', { name: 'smoke-scoped', serverScope: ['nothing'] });
const c2 = new Client({ name: 'smoke2', version: '0' });
await c2.connect(new StreamableHTTPClientTransport(new URL(BASE + '/mcp'), { requestInit: { headers: { Authorization: `Bearer ${scoped.token}` } } }));
r = await c2.callTool({ name: 'exec_command', arguments: { server: 'smoke-local', command: 'id' } });
check('token scope enforced', r.isError && textOf(r).includes('无权'), textOf(r));
await c2.close();

// --- tool scope ---
const connectWith = async (tok: string) => {
  const c = new Client({ name: 'smoke-tools', version: '0' });
  await c.connect(new StreamableHTTPClientTransport(new URL(BASE + '/mcp'), { requestInit: { headers: { Authorization: `Bearer ${tok}` } } }));
  return c;
};
const names = (l: { tools: { name: string }[] }) => l.tools.map((t) => t.name);

const defaultNames = names(tools);
check('default token has no server-management tools', !defaultNames.includes('add_server') && !defaultNames.includes('delete_server'), defaultNames);

const limited = await api('POST', '/api/tokens', { name: 'smoke-limited', toolScope: ['exec_command'] });
const c3 = await connectWith(limited.token);
r = await c3.callTool({ name: 'exec_command', arguments: { server: 'smoke-local', command: 'echo allowed' } });
check('allowed tool works', textOf(r).includes('allowed'), textOf(r));
r = await c3.callTool({ name: 'ssh_read_file', arguments: { server: 'smoke-local', path: '/etc/hostname' } });
check('disallowed tool rejected', r.isError && textOf(r).includes('无权使用工具'), textOf(r));
r = await c3.callTool({ name: 'list_servers', arguments: { environment_id: 0 } });
check('list_servers always available', !r.isError && textOf(r).includes('smoke-local'), textOf(r));
await c3.close();

const badScope = await fetch(BASE + '/api/tokens', {
  method: 'POST',
  headers: { 'content-type': 'application/json', cookie },
  body: JSON.stringify({ name: 'smoke-bad', toolScope: ['no_such_tool'] }),
});
check('unknown tool key rejected', badScope.status === 400);

const mgr = await api('POST', '/api/tokens', { name: 'smoke-manager', toolScope: ['manage_servers'] });
const c4 = await connectWith(mgr.token);
const mgrNames = names(await c4.listTools());
check('manage token lists add/update/delete_server', ['add_server', 'update_server', 'delete_server'].every((n) => mgrNames.includes(n)), mgrNames);
const managedEnvironment = await api('POST', '/api/environments', { name: `smoke-managed-${srv.id}-${Date.now()}` });
r = await c4.callTool({
  name: 'add_server',
  arguments: { name: 'smoke-added', host: '127.0.0.1', port: 2222, username: 'devops', auth_type: 'password', secret: env('SSH_PASS'), environment: managedEnvironment.name, tags: ['smoke-added'] },
});
check('add_server creates server', !r.isError && textOf(r).includes('smoke-added'), textOf(r));
check('add_server assigns environment and preserves tags', !r.isError && JSON.parse(textOf(r)).environment === managedEnvironment.name && JSON.parse(textOf(r)).tags.includes('smoke-added'), textOf(r));
check('add_server response has no secret', !textOf(r).includes(env('SSH_PASS')), textOf(r));
r = await c4.callTool({ name: 'add_server', arguments: { name: 'smoke-added', host: 'x', username: 'u', auth_type: 'password' } });
check('add_server rejects duplicate name', r.isError, textOf(r));
r = await c4.callTool({ name: 'update_server', arguments: { name: 'smoke-added', new_name: 'smoke-renamed', description: 'renamed by mcp', environment: null } });
check('update_server renames', !r.isError && textOf(r).includes('smoke-renamed'), textOf(r));
const afterUpdate = (await serverSearch('smoke-')).find((s) => s.name === 'smoke-renamed');
check('update_server keeps stored credential', afterUpdate?.hasSecret === true && afterUpdate?.description === 'renamed by mcp', afterUpdate);
check('update_server clears environment without clearing tags', afterUpdate?.environmentId === null && afterUpdate?.tags.includes('smoke-added'), afterUpdate);
r = await c4.callTool({ name: 'exec_command', arguments: { server: 'smoke-local', command: 'id' } });
check('manage-only token cannot exec', r.isError && textOf(r).includes('无权使用工具'), textOf(r));
r = await c4.callTool({ name: 'delete_server', arguments: { name: 'smoke-renamed' } });
check('delete_server removes server', !r.isError && !(await serverSearch('smoke-')).some((s) => s.name === 'smoke-renamed'), textOf(r));
await api('DELETE', `/api/environments/${managedEnvironment.id}`);
await c4.close();

const manageAudit = await api('GET', '/api/audit?kind=manage&pageSize=20');
check(
  'server management audited',
  ['add_server', 'update_server', 'delete_server'].every((a) => manageAudit.rows.some((x: any) => x.action === a && x.status === 'ok')),
  manageAudit.rows.map((x: any) => `${x.action}:${x.status}`),
);

// Changing tool scope from the panel drops the token's sessions; a reconnect sees the new scope.
const c5 = await connectWith(limited.token);
await api('PUT', `/api/tokens/${limited.record.id}`, { toolScope: ['exec_command', 'manage_servers'] });
let staleFailed = false;
try {
  await c5.listTools();
} catch {
  staleFailed = true;
}
check('scope change closes existing session', staleFailed);
await c5.close().catch(() => {});
const c6 = await connectWith(limited.token);
check('reconnect sees new scope', names(await c6.listTools()).includes('add_server'));
await c6.close();

const unauth = await fetch(BASE + '/mcp', { method: 'POST', headers: { 'content-type': 'application/json' }, body: '{}' });
check('mcp requires token', unauth.status === 401);

await client.close();
for (const t of await api<any[]>('GET', '/api/tokens')) if (t.name.startsWith('smoke')) await api('DELETE', `/api/tokens/${t.id}`);

console.log(failures ? `\n${failures} FAILED` : '\nALL PASSED');
process.exit(failures ? 1 : 0);
