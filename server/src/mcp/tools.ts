import { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js';
import type { CallToolResult } from '@modelcontextprotocol/sdk/types.js';
import { z } from 'zod';
import type { ApiToken } from '../repo/tokens.ts';
import { serversRepo, type ServerInput } from '../repo/servers.ts';
import { sudoBroker, type SudoRequest } from '../sudo.ts';
import type { ExecResult } from '../ssh/exec.ts';
import { assertServerAccess, type OpContext } from '../services/context.ts';
import { fileOps, resolveServer, runExec, selectServers, statusOf } from '../services/ops.ts';
import { runBatch, startBatchTasks } from '../services/batch.ts';
import { taskManager } from '../services/tasks.ts';
import { sshPool } from '../ssh/pool.ts';
import { auditRepo } from '../repo/audit.ts';
import { allowedTools } from './catalog.ts';

const text = (t: string, isError = false): CallToolResult => ({ content: [{ type: 'text', text: t }], isError });
const json = (v: unknown): CallToolResult => text(JSON.stringify(v, null, 2));

function formatExec(server: string, r: ExecResult): string {
  const head = [
    `server: ${server}`,
    `status: ${statusOf(r)}`,
    `exit_code: ${r.exitCode ?? 'null'}${r.signal ? ` (signal ${r.signal})` : ''}`,
    `duration_ms: ${r.durationMs}`,
  ];
  if (r.truncated) head.push(`note: 输出过长已截断（stdout ${r.stdoutBytes}B, stderr ${r.stderrBytes}B）。大量输出请重定向到文件后用 read_file 分段读取。`);
  if (r.timedOut) head.push('note: 执行超时，已终止。长时间运行的命令请用 start_task。');
  if (r.sudoError) head.push(`sudo: ${r.sudoError}`);
  const parts = [head.join('\n')];
  if (r.stdout) parts.push(`--- stdout ---\n${r.stdout}`);
  if (r.stderr) parts.push(`--- stderr ---\n${r.stderr}`);
  return parts.join('\n');
}

/** Wraps a handler: converts thrown errors into tool errors the model can read. */
function safe<A>(fn: (args: A, extra: Extra) => Promise<CallToolResult>) {
  return async (args: A, extra: Extra): Promise<CallToolResult> => {
    try {
      return await fn(args, extra);
    } catch (err) {
      return text(`错误：${(err as Error).message}`, true);
    }
  };
}

/** One finished audit row for a server-management action. */
function logManage(ctx: OpContext, serverId: number, serverName: string, action: string, summary: string) {
  const id = auditRepo.start({ actor: ctx.actor, serverId, serverName, kind: 'manage', action });
  auditRepo.finish(id, { status: 'ok', durationMs: 0, summary });
}

function checkTool(allowed: Set<string>, toolName: string) {
  if (!allowed.has(toolName)) throw new Error(`当前令牌无权使用工具 ${toolName}，请在面板的"令牌权限"里授权后重试`);
}

type Extra = {
  signal: AbortSignal;
  requestId: string | number;
  _meta?: { progressToken?: string | number };
  sendNotification: (n: { method: 'notifications/progress'; params: { progressToken: string | number; progress: number; message?: string } }) => Promise<void>;
};

const SUDO_NOTE =
  '命令中的 sudo 会自动处理：优先使用面板中保存的 sudo 密码；没有保存或密码错误时，会请用户在管理面板中输入，密码不会经过你（AI）。不要自己在命令里拼接密码，也不要用 sudo -S。';

export function createMcpServer(token: ApiToken): McpServer {
  const allowed = allowedTools(token.toolScope);
  const mcp = new McpServer(
    { name: 'mcp-for-shell', version: '0.1.0' },
    {
      capabilities: { logging: {} },
      instructions:
        '通过 SSH 在受管服务器上执行命令和读写文件。先调用 list_servers 查看可用服务器。' +
        '短命令用 exec_command；超过约一分钟的命令（编译、安装、日志跟踪）用 start_task 放到后台，再用 get_task_output 轮询。' +
        '多台服务器执行同一命令用 exec_batch。修改文件优先用 edit_file 做局部替换。' +
        SUDO_NOTE,
    },
  );

  const ctxFor = (extra: Extra): OpContext => ({
    actor: { source: 'mcp', tokenId: token.id, tokenName: token.name },
    serverScope: token.serverScope,
    signal: extra.signal,
    notifySudo: (req: SudoRequest, url: string) => notifySudo(mcp, extra, req, url),
  });

  mcp.registerTool(
    'list_servers',
    {
      title: '列出服务器',
      description: '列出当前可用的服务器（名称、地址、用户、标签、说明、是否只读）。不包含任何凭据。',
      inputSchema: { tag: z.string().optional().describe('只列出带该标签的服务器') },
      annotations: { readOnlyHint: true },
    },
    safe(async ({ tag }, extra) => {
      const ctx = ctxFor(extra);
      const list = serversRepo
        .listPublic()
        .filter((s) => s.enabled && (!ctx.serverScope || ctx.serverScope.includes(s.name)) && (!tag || s.tags.includes(tag)))
        .map((s) => ({
          name: s.name,
          address: `${s.username}@${s.host}:${s.port}`,
          tags: s.tags,
          description: s.description,
          default_cwd: s.defaultCwd,
          readonly: s.readonly,
          sudo_password_saved: s.hasSudoPassword,
          host_key_trusted: !!s.hostFingerprint,
        }));
      return json(list);
    }),
  );

  const execShape = {
    command: z.string().min(1).describe('要执行的 shell 命令（由远端登录 shell 解释，可包含管道和 &&）'),
    cwd: z.string().optional().describe('工作目录，默认使用服务器配置的默认目录或家目录'),
    env: z.record(z.string(), z.string()).optional().describe('额外的环境变量'),
    timeout_ms: z.number().int().positive().optional().describe('超时毫秒数，默认 60000，等待 sudo 密码的时间不计入'),
  };

  mcp.registerTool(
    'exec_command',
    {
      title: '执行命令',
      description: `在指定服务器上执行 shell 命令并等待结束，返回退出码、stdout、stderr。stdin 为空。${SUDO_NOTE}`,
      inputSchema: { server: z.string().describe('服务器名称（list_servers 返回的 name）'), ...execShape },
      annotations: { destructiveHint: true, openWorldHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'exec_command');
      const server = resolveServer(ctx, a.server);
      const r = await runExec(ctx, server, { command: a.command, cwd: a.cwd, env: a.env, timeoutMs: a.timeout_ms });
      return text(formatExec(server.name, r), statusOf(r) !== 'ok');
    }),
  );

  mcp.registerTool(
    'exec_batch',
    {
      title: '批量执行',
      description:
        '在多台服务器上执行同一条命令。用 servers 指定名称列表，或用 tag 按标签选择（两者可同时使用取交集）。' +
        'background=false 时等待全部完成并返回每台的结果；background=true 时为每台启动后台任务并立即返回 task_id。',
      inputSchema: {
        servers: z.array(z.string()).optional(),
        tag: z.string().optional(),
        ...execShape,
        concurrency: z.number().int().min(1).max(20).optional().describe('并发数，默认 5'),
        stop_on_error: z.boolean().optional().describe('某台失败后跳过尚未开始的服务器'),
        background: z.boolean().optional(),
      },
      annotations: { destructiveHint: true, openWorldHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'exec_batch');
      if (!a.servers?.length && !a.tag) return text('错误：必须指定 servers 或 tag', true);
      const servers = selectServers(ctx, { names: a.servers, tag: a.tag });
      if (!servers.length) return text('没有匹配的服务器', true);
      const p = { command: a.command, cwd: a.cwd, env: a.env, timeoutMs: a.timeout_ms };
      if (a.background) {
        const { batchId, tasks } = startBatchTasks({ ...ctx, signal: undefined }, servers, p);
        return json({
          batch_id: batchId,
          tasks: tasks.map((t) => ('id' in t ? { server: t.serverName, task_id: t.id } : { server: t.serverName, error: t.error })),
          hint: '用 get_task_output 查看各任务输出',
        });
      }
      const { batchId, results } = await runBatch(ctx, servers, p, { concurrency: a.concurrency, stopOnError: a.stop_on_error });
      const ok = results.filter((r) => r.status === 'ok').length;
      const body = results
        .map((r) =>
          [
            `=== ${r.server}: ${r.status} exit=${r.exitCode ?? 'null'}${r.durationMs !== null ? ` ${r.durationMs}ms` : ''} ===`,
            r.error ? `error: ${r.error}` : '',
            r.stdout,
            r.stderr ? `[stderr]\n${r.stderr}` : '',
          ]
            .filter(Boolean)
            .join('\n'),
        )
        .join('\n\n');
      return text(`batch_id: ${batchId}\n成功 ${ok}/${results.length}\n\n${body}`, ok !== results.length);
    }),
  );

  mcp.registerTool(
    'start_task',
    {
      title: '启动后台任务',
      description: `在后台执行长时间运行的命令，立即返回 task_id。用 get_task_output 增量读取输出，用 kill_task 终止。服务重启会中断任务。${SUDO_NOTE}`,
      inputSchema: {
        server: z.string(),
        ...execShape,
        timeout_ms: z.number().int().positive().optional().describe('最长运行时间，默认 6 小时'),
      },
      annotations: { destructiveHint: true, openWorldHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'start_task');
      const server = resolveServer(ctx, a.server);
      const t = taskManager.start({ ...ctx, signal: undefined }, server, { command: a.command, cwd: a.cwd, env: a.env, timeoutMs: a.timeout_ms });
      return json({ task_id: t.id, server: t.serverName, state: t.state });
    }),
  );

  mcp.registerTool(
    'get_task_output',
    {
      title: '读取任务输出',
      description:
        '读取后台任务的状态和输出（stdout 与 stderr 合并）。since 传上次返回的 next_offset 可只取新输出。state 为 waiting_sudo 时表示正在等用户在面板输入 sudo 密码。',
      inputSchema: {
        task_id: z.string(),
        since: z.number().int().min(0).optional().describe('从该偏移量开始读取，默认 0'),
        max_chars: z.number().int().min(100).max(200_000).optional().describe('本次最多返回的字符数，默认 20000'),
        wait_ms: z.number().int().min(0).max(30_000).optional().describe('任务仍在运行且没有新输出时，最多等待多少毫秒'),
      },
      annotations: { readOnlyHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'get_task_output');
      const since = a.since ?? 0;
      const deadline = Date.now() + (a.wait_ms ?? 0);
      let out = taskManager.output(a.task_id, since, a.max_chars ?? 20_000, ctx);
      while (out && !out.text && !out.task.finishedAt && Date.now() < deadline && !extra.signal.aborted) {
        await new Promise((r) => setTimeout(r, 300));
        out = taskManager.output(a.task_id, since, a.max_chars ?? 20_000, ctx);
      }
      if (!out) return text(`任务 ${a.task_id} 不存在或已过期`, true);
      const t = out.task;
      const head = [
        `task_id: ${t.id}`,
        `server: ${t.serverName}`,
        `state: ${t.state}`,
        `exit_code: ${t.exitCode ?? 'null'}`,
        `elapsed_ms: ${(t.finishedAt ?? Date.now()) - t.startedAt}`,
        `next_offset: ${out.next}`,
        `has_more: ${out.next < t.outputChars}`,
      ];
      if (out.dropped) head.push(`note: 有 ${out.dropped} 字符的旧输出已从缓冲区丢弃`);
      if (t.error) head.push(`error: ${t.error}`);
      if (t.sudoRequest) head.push(`sudo: 等待用户在面板输入 sudo 密码 ${t.sudoRequest.url}`);
      return text(`${head.join('\n')}\n--- output ---\n${out.text}`);
    }),
  );

  mcp.registerTool(
    'list_tasks',
    {
      title: '列出后台任务',
      description: '列出近期的后台任务及状态。',
      inputSchema: { only_running: z.boolean().optional() },
      annotations: { readOnlyHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'list_tasks');
      const list = taskManager
        .list(ctx)
        .filter((t) => !a.only_running || !t.finishedAt)
        .map((t) => ({
          task_id: t.id,
          server: t.serverName,
          command: t.command.length > 200 ? t.command.slice(0, 200) + '…' : t.command,
          state: t.state,
          exit_code: t.exitCode,
          started_at: new Date(t.startedAt).toISOString(),
          batch_id: t.batchId,
        }));
      return json(list);
    }),
  );

  mcp.registerTool(
    'kill_task',
    {
      title: '终止后台任务',
      description: '终止后台任务（向远端进程组发送 TERM，2 秒后 KILL）。',
      inputSchema: { task_id: z.string() },
      annotations: { destructiveHint: true },
    },
    safe(async (a, extra) => {
      checkTool(allowed, 'kill_task');
      const ok = taskManager.kill(a.task_id, ctxFor(extra));
      return ok ? text(`已发送终止信号：${a.task_id}`) : text(`任务 ${a.task_id} 不存在或已结束`, true);
    }),
  );

  // ---------- files ----------

  const sudoFlag = z
    .boolean()
    .optional()
    .describe('以 root 权限操作（用于 /etc 等登录用户无权限的路径），会触发 sudo 密码流程');

  mcp.registerTool(
    'list_dir',
    {
      title: '列目录',
      description: '列出远端目录内容（名称、类型、大小、权限、修改时间）。',
      inputSchema: { server: z.string(), path: z.string() },
      annotations: { readOnlyHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'list_dir');
      const server = resolveServer(ctx, a.server);
      const list = await fileOps.listDir(ctx, server, a.path);
      const lines = list.map((e) => `${e.type.padEnd(7)} ${e.mode} ${String(e.size).padStart(10)} ${new Date(e.mtime).toISOString()} ${e.name}`);
      return text(lines.join('\n') || '(空目录)');
    }),
  );

  mcp.registerTool(
    'stat_path',
    {
      title: '查看文件信息',
      description: '查看远端路径的类型、大小、权限、属主和时间。',
      inputSchema: { server: z.string(), path: z.string() },
      annotations: { readOnlyHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'stat_path');
      return json(await fileOps.stat(ctx, resolveServer(ctx, a.server), a.path));
    }),
  );

  mcp.registerTool(
    'read_file',
    {
      title: '读取文件',
      description: '读取远端文本文件。可用 offset（起始行，从 1 开始）和 limit（行数）分段读取大文件。二进制文件只返回元信息。',
      inputSchema: {
        server: z.string(),
        path: z.string(),
        offset: z.number().int().min(1).optional(),
        limit: z.number().int().min(1).optional(),
        use_sudo: sudoFlag,
      },
      annotations: { readOnlyHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'read_file');
      const r = await fileOps.read(ctx, resolveServer(ctx, a.server), a.path, { offset: a.offset, limit: a.limit, useSudo: a.use_sudo });
      if (r.binary) return text(`${r.path} 是二进制文件（${r.size} 字节），不返回内容`);
      const head = `path: ${r.path}\nsize: ${r.size}\nlines: ${r.startLine}-${r.endLine}${r.totalLines !== null ? ` / ${r.totalLines}` : ''}${r.truncated ? '\nnote: 未读完，可用 offset 继续读取' : ''}`;
      return text(`${head}\n--- content ---\n${r.content}`);
    }),
  );

  mcp.registerTool(
    'write_file',
    {
      title: '写入文件',
      description:
        '写入远端文件。mode=overwrite 覆盖（默认），append 追加，create 仅在文件不存在时创建。覆盖时先写临时文件再替换，保留原权限。',
      inputSchema: {
        server: z.string(),
        path: z.string(),
        content: z.string(),
        mode: z.enum(['overwrite', 'append', 'create']).optional(),
        backup: z.boolean().optional().describe('覆盖前把原文件复制为 <path>.bak'),
        use_sudo: sudoFlag,
      },
      annotations: { destructiveHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'write_file');
      const r = await fileOps.write(ctx, resolveServer(ctx, a.server), a.path, a.content, {
        mode: a.mode ?? 'overwrite',
        backup: a.backup ?? false,
        useSudo: a.use_sudo,
      });
      return text(`已写入 ${r.path}（${r.bytes} 字节${r.created ? '，新建' : ''}${r.backupPath ? `，备份 ${r.backupPath}` : ''}）`);
    }),
  );

  mcp.registerTool(
    'edit_file',
    {
      title: '编辑文件',
      description: '把文件中的 old_text 替换为 new_text。old_text 必须与文件内容完全一致且唯一（除非 replace_all）。',
      inputSchema: {
        server: z.string(),
        path: z.string(),
        old_text: z.string().min(1),
        new_text: z.string(),
        replace_all: z.boolean().optional(),
        backup: z.boolean().optional(),
        use_sudo: sudoFlag,
      },
      annotations: { destructiveHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'edit_file');
      const r = await fileOps.edit(ctx, resolveServer(ctx, a.server), a.path, {
        oldText: a.old_text,
        newText: a.new_text,
        replaceAll: a.replace_all ?? false,
        backup: a.backup ?? false,
        useSudo: a.use_sudo,
      });
      return text(`已修改 ${r.path}，替换 ${r.replacements} 处`);
    }),
  );

  mcp.registerTool(
    'make_dir',
    {
      title: '创建目录',
      description: '创建远端目录。',
      inputSchema: { server: z.string(), path: z.string(), recursive: z.boolean().optional(), use_sudo: sudoFlag },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'make_dir');
      await fileOps.mkdir(ctx, resolveServer(ctx, a.server), a.path, a.recursive ?? true, a.use_sudo);
      return text(`已创建目录 ${a.path}`);
    }),
  );

  mcp.registerTool(
    'remove_path',
    {
      title: '删除文件或目录',
      description: '删除远端文件或目录。删除非空目录需要 recursive=true。',
      inputSchema: { server: z.string(), path: z.string(), recursive: z.boolean().optional(), use_sudo: sudoFlag },
      annotations: { destructiveHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'remove_path');
      await fileOps.remove(ctx, resolveServer(ctx, a.server), a.path, a.recursive ?? false, a.use_sudo);
      return text(`已删除 ${a.path}`);
    }),
  );

  mcp.registerTool(
    'move_path',
    {
      title: '移动或重命名',
      description: '移动或重命名远端文件或目录。',
      inputSchema: { server: z.string(), from: z.string(), to: z.string(), use_sudo: sudoFlag },
      annotations: { destructiveHint: true },
    },
    safe(async (a, extra) => {
      const ctx = ctxFor(extra);
      checkTool(allowed, 'move_path');
      await fileOps.rename(ctx, resolveServer(ctx, a.server), a.from, a.to, a.use_sudo);
      return text(`已移动 ${a.from} → ${a.to}`);
    }),
  );

  // ---------- server management (only if token has manage_servers in toolScope) ----------

  if (allowed.has('add_server')) {
    const serverInputSchema = {
      name: z.string().min(1).max(64).regex(/^[A-Za-z0-9._-]+$/).describe('服务器名称，只能包含字母、数字、点、下划线和短横线'),
      host: z.string().min(1).max(255).describe('主机 IP 或域名'),
      port: z.number().int().min(1).max(65535).default(22).describe('SSH 端口，默认 22'),
      username: z.string().min(1).max(64).describe('登录用户名'),
      auth_type: z.enum(['password', 'key']).describe('认证方式'),
      secret: z.string().optional().describe('密码或私钥 PEM（服务端接收后立刻加密存储，不会出现在任何响应里）'),
      passphrase: z.string().optional().describe('私钥口令（仅 auth_type=key 时有效）'),
      sudo_password: z.string().optional().describe('sudo 密码，可选。设置后自动注入，不需要在面板手动输入'),
      tags: z.array(z.string()).default([]).describe('标签，用于 exec_batch 按标签选服务器'),
      description: z.string().default('').describe('说明，会展示给 AI'),
      default_cwd: z.string().optional().describe('默认工作目录'),
      readonly: z.boolean().default(false).describe('只读模式，禁止写文件和 sudo'),
      blocked_paths: z.array(z.string()).default([]).describe('额外禁止访问的路径'),
      enabled: z.boolean().default(true),
    };

    mcp.registerTool(
      'add_server',
      {
        title: '添加服务器',
        description: '在管理面板中注册一台新服务器。凭据（密码、私钥、sudo 密码）服务端接收后立刻加密存储，不会出现在任何工具返回值里。添加后需在面板确认主机指纹才能执行命令。',
        inputSchema: serverInputSchema,
        annotations: { destructiveHint: false, openWorldHint: false },
      },
      safe(async (a, extra) => {
        const ctx = ctxFor(extra);
        const existing = serversRepo.getByName(a.name);
        if (existing) return text(`服务器名称 ${a.name} 已存在（id=${existing.id}）`, true);
        const input: ServerInput = {
          name: a.name,
          host: a.host,
          port: a.port,
          username: a.username,
          authType: a.auth_type,
          secret: a.secret ?? null,
          passphrase: a.passphrase ?? null,
          sudoPassword: a.sudo_password ?? null,
          tags: a.tags,
          description: a.description,
          defaultCwd: a.default_cwd ?? null,
          readonly: a.readonly,
          blockedPaths: a.blocked_paths,
          enabled: a.enabled,
        };
        const created = serversRepo.create(input);
        logManage(ctx, created.id, created.name, 'add_server', `${a.username}@${a.host}:${a.port}`);
        return json({ ...created, note: '服务器已添加。请在管理面板的"服务器"页面点击"测试连接"确认并信任主机指纹，之后才能执行命令。' });
      }),
    );

    mcp.registerTool(
      'update_server',
      {
        title: '修改服务器',
        description: '修改服务器的元信息（名称、说明、标签、默认目录、只读模式、启用状态）。不涉及凭据，凭据请在面板中修改。',
        inputSchema: {
          name: z.string().describe('要修改的服务器名称（当前名称）'),
          new_name: z.string().min(1).max(64).regex(/^[A-Za-z0-9._-]+$/).optional().describe('新名称（不改则省略）'),
          description: z.string().optional(),
          tags: z.array(z.string()).optional(),
          default_cwd: z.string().nullable().optional(),
          readonly: z.boolean().optional(),
          blocked_paths: z.array(z.string()).optional(),
          enabled: z.boolean().optional(),
        },
        annotations: { destructiveHint: false },
      },
      safe(async (a, extra) => {
        const ctx = ctxFor(extra);
        const existing = serversRepo.getByName(a.name);
        if (!existing) return text(`服务器 ${a.name} 不存在`, true);
        assertServerAccess(ctx, existing);
        if (a.new_name && a.new_name !== a.name && serversRepo.getByName(a.new_name)) {
          return text(`名称 ${a.new_name} 已被其他服务器使用`, true);
        }
        const updated = serversRepo.update(existing.id, {
          name: a.new_name ?? existing.name,
          host: existing.host,
          port: existing.port,
          username: existing.username,
          authType: existing.authType,
          secret: undefined,
          passphrase: undefined,
          sudoPassword: undefined,
          tags: a.tags ?? existing.tags,
          description: a.description ?? existing.description,
          defaultCwd: a.default_cwd !== undefined ? a.default_cwd : existing.defaultCwd,
          readonly: a.readonly ?? existing.readonly,
          blockedPaths: a.blocked_paths ?? existing.blockedPaths,
          enabled: a.enabled ?? existing.enabled,
        });
        sshPool.retire(existing.id);
        logManage(ctx, existing.id, existing.name, 'update_server', a.new_name && a.new_name !== a.name ? `→ ${a.new_name}` : '');
        return json(updated);
      }),
    );

    mcp.registerTool(
      'delete_server',
      {
        title: '删除服务器',
        description: '从面板中删除一台服务器。运行中的任务会被中断。此操作不可撤销。',
        inputSchema: { name: z.string().describe('服务器名称') },
        annotations: { destructiveHint: true },
      },
      safe(async (a, extra) => {
        const ctx = ctxFor(extra);
        const s = serversRepo.getByName(a.name);
        if (!s) return text(`服务器 ${a.name} 不存在`, true);
        assertServerAccess(ctx, s);
        sshPool.retire(s.id);
        serversRepo.remove(s.id);
        logManage(ctx, s.id, s.name, 'delete_server', `${s.username}@${s.host}:${s.port}`);
        return text(`服务器 ${a.name}（id=${s.id}）已删除`);
      }),
    );
  }

  return mcp;
}

/**
 * Tell the human a sudo password is needed:
 * - URL-mode elicitation if the client supports it (opens the panel page),
 * - a progress notification and a log message otherwise.
 * The panel also lists the pending request.
 */
function notifySudo(mcp: McpServer, extra: Extra, req: SudoRequest, url: string) {
  const message = `服务器 ${req.serverName} 需要 sudo 密码（${req.username}）。请在管理面板输入：${url}`;
  const caps = mcp.server.getClientCapabilities() as { elicitation?: { url?: object } } | undefined;
  if (caps?.elicitation?.url) {
    mcp.server
      .elicitInput({ mode: 'url', message, url, elicitationId: req.id }, { relatedRequestId: extra.requestId })
      .then((r) => {
        if (r.action !== 'accept') sudoBroker.cancel(req.id);
      })
      .catch(() => {});
    const complete = mcp.server.createElicitationCompletionNotifier(req.id, { relatedRequestId: extra.requestId });
    sudoBroker.onDone(req.id, () => void complete().catch(() => {}));
  }
  const progressToken = extra._meta?.progressToken;
  if (progressToken !== undefined) {
    void extra.sendNotification({ method: 'notifications/progress', params: { progressToken, progress: 0, message } }).catch(() => {});
  }
  void mcp.sendLoggingMessage({ level: 'warning', logger: 'sudo', data: message }).catch(() => {});
}
