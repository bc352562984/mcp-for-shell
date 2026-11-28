import { config } from '../config.ts';
import { auditRepo, makeSummary, type AuditKind, type AuditStatus } from '../repo/audit.ts';
import { serversRepo, type ServerRecord } from '../repo/servers.ts';
import { checkCommand, checkPath, normalizeRemotePath, PolicyError } from '../policy.ts';
import { execCommand, usesSudo, type ExecResult } from '../ssh/exec.ts';
import { remoteFiles } from '../ssh/files.ts';
import { AccessError, assertServerAccess, makeSudoProvider, type OpContext } from './context.ts';

export class NotFoundError extends Error {}

export function resolveServer(ctx: OpContext, name: string): ServerRecord {
  const server = serversRepo.getByName(name);
  if (!server) throw new NotFoundError(`服务器 ${name} 不存在。可用 list_servers 查看可用服务器。`);
  assertServerAccess(ctx, server);
  if (!server.enabled) throw new PolicyError(`服务器 ${name} 已停用`);
  return server;
}

/** Servers visible to the caller, optionally filtered by names and/or tag. */
export function selectServers(ctx: OpContext, filter: { names?: string[]; tag?: string }): ServerRecord[] {
  const all = serversRepo
    .listPublic()
    .filter((s) => s.enabled && (!ctx.serverScope || ctx.serverScope.includes(s.name)));
  let picked = all;
  if (filter.names?.length) {
    const missing = filter.names.filter((n) => !all.some((s) => s.name === n));
    if (missing.length) throw new NotFoundError(`以下服务器不存在或无权访问：${missing.join(', ')}`);
    picked = picked.filter((s) => filter.names!.includes(s.name));
  }
  if (filter.tag) picked = picked.filter((s) => s.tags.includes(filter.tag!));
  return picked.map((s) => serversRepo.get(s.id)!);
}

export function clampTimeout(ms: number | undefined): number {
  return Math.min(Math.max(ms ?? config.exec.defaultTimeoutMs, 1000), config.exec.maxTimeoutMs);
}

export function statusOf(r: ExecResult): AuditStatus {
  if (r.killed) return 'killed';
  if (r.timedOut) return 'timeout';
  if (r.sudoError) return 'error';
  return r.exitCode === 0 ? 'ok' : 'error';
}

/** Policy check shared by exec, batch and background tasks. Records blocked attempts. */
export function guardCommand(ctx: OpContext, server: ServerRecord, command: string, kind: AuditKind, extra: { batchId?: string } = {}) {
  try {
    checkCommand(server, command);
    if (server.readonly && usesSudo(command)) throw new PolicyError(`服务器 ${server.name} 为只读模式，禁止使用 sudo`);
  } catch (err) {
    if (err instanceof PolicyError) {
      auditRepo.blocked(
        { actor: ctx.actor, serverId: server.id, serverName: server.name, kind, action: 'exec', command, batchId: extra.batchId },
        err.message,
      );
    }
    throw err;
  }
}

export interface ExecParams {
  command: string;
  cwd?: string;
  env?: Record<string, string>;
  timeoutMs?: number;
}

export async function runExec(
  ctx: OpContext,
  server: ServerRecord,
  p: ExecParams,
  extra: { kind?: AuditKind; batchId?: string; maxChars?: number } = {},
): Promise<ExecResult> {
  const kind = extra.kind ?? 'exec';
  guardCommand(ctx, server, p.command, kind, extra);
  const auditId = auditRepo.start({
    actor: ctx.actor,
    serverId: server.id,
    serverName: server.name,
    kind,
    action: 'exec',
    command: p.command,
    batchId: extra.batchId,
  });
  try {
    const r = await execCommand(server, p.command, {
      cwd: p.cwd ?? server.defaultCwd,
      env: p.env,
      timeoutMs: clampTimeout(p.timeoutMs),
      maxChars: extra.maxChars ?? config.exec.maxOutputBytes,
      signal: ctx.signal,
      sudo: makeSudoProvider(server, ctx, { command: p.command, reason: '执行命令需要 sudo 密码' }),
    });
    auditRepo.finish(auditId, {
      status: statusOf(r),
      exitCode: r.exitCode,
      durationMs: r.durationMs,
      stdoutBytes: r.stdoutBytes,
      stderrBytes: r.stderrBytes,
      summary: makeSummary(r.stdout, r.stderr),
      error: r.sudoError ?? (r.timedOut ? '执行超时' : null),
      usedSudo: r.usedSudo,
    });
    return r;
  } catch (err) {
    auditRepo.finish(auditId, { status: 'error', error: (err as Error).message });
    throw err;
  }
}

type FileAction = 'list_dir' | 'stat' | 'read_file' | 'write_file' | 'edit_file' | 'mkdir' | 'remove' | 'rename';

/** Wraps a file operation with path policy and audit logging. */
async function fileOp<T>(
  ctx: OpContext,
  server: ServerRecord,
  action: FileAction,
  rawPath: string,
  op: 'read' | 'write',
  useSudo: boolean,
  fn: (absPath: string) => Promise<T>,
  summarize: (r: T) => string = () => '',
): Promise<T> {
  const absPath = normalizeRemotePath(rawPath, server.defaultCwd);
  const base = { actor: ctx.actor, serverId: server.id, serverName: server.name, kind: 'file' as const, action, path: absPath };
  try {
    checkPath(server, absPath, op);
    if (useSudo && server.readonly) throw new PolicyError(`服务器 ${server.name} 为只读模式，禁止使用 sudo`);
  } catch (err) {
    if (err instanceof PolicyError) auditRepo.blocked(base, err.message);
    throw err;
  }
  const started = Date.now();
  const auditId = auditRepo.start(base);
  try {
    const r = await fn(absPath);
    auditRepo.finish(auditId, { status: 'ok', durationMs: Date.now() - started, summary: summarize(r), usedSudo: useSudo });
    return r;
  } catch (err) {
    auditRepo.finish(auditId, { status: 'error', durationMs: Date.now() - started, error: (err as Error).message, usedSudo: useSudo });
    throw err;
  }
}

const fileSudo = (ctx: OpContext, server: ServerRecord, useSudo: boolean | undefined, what: string) =>
  useSudo ? makeSudoProvider(server, ctx, { command: what, reason: '文件操作需要 sudo 密码' }) : undefined;

export const fileOps = {
  listDir(ctx: OpContext, server: ServerRecord, p: string) {
    return fileOp(ctx, server, 'list_dir', p, 'read', false, (abs) => remoteFiles.listDir(server, abs), (r) => `${r.length} 项`);
  },
  stat(ctx: OpContext, server: ServerRecord, p: string) {
    return fileOp(ctx, server, 'stat', p, 'read', false, (abs) => remoteFiles.stat(server, abs), (r) => `${r.type} ${r.size}B`);
  },
  read(ctx: OpContext, server: ServerRecord, p: string, o: { offset?: number; limit?: number; useSudo?: boolean }) {
    return fileOp(
      ctx,
      server,
      'read_file',
      p,
      'read',
      !!o.useSudo,
      (abs) =>
        remoteFiles.read(server, abs, {
          offset: o.offset,
          limit: o.limit,
          maxBytes: config.files.maxReadBytes,
          sudo: fileSudo(ctx, server, o.useSudo, `read ${abs}`),
        }),
      (r) => `${r.size}B 行 ${r.startLine}-${r.endLine}${r.binary ? ' (binary)' : ''}`,
    );
  },
  write(
    ctx: OpContext,
    server: ServerRecord,
    p: string,
    content: string,
    o: { mode: 'overwrite' | 'append' | 'create'; backup: boolean; useSudo?: boolean },
  ) {
    if (Buffer.byteLength(content) > config.files.maxWriteBytes) {
      throw new PolicyError(`内容超过写入上限 ${config.files.maxWriteBytes} 字节`);
    }
    return fileOp(
      ctx,
      server,
      'write_file',
      p,
      'write',
      !!o.useSudo,
      (abs) => remoteFiles.write(server, abs, content, { ...o, sudo: fileSudo(ctx, server, o.useSudo, `write ${abs}`) }),
      (r) => `${o.mode} ${r.bytes}B${r.created ? ' (新建)' : ''}${r.backupPath ? ` 备份 ${r.backupPath}` : ''}`,
    );
  },
  edit(
    ctx: OpContext,
    server: ServerRecord,
    p: string,
    o: { oldText: string; newText: string; replaceAll: boolean; backup: boolean; useSudo?: boolean },
  ) {
    return fileOp(
      ctx,
      server,
      'edit_file',
      p,
      'write',
      !!o.useSudo,
      async (abs) => {
        const sudo = fileSudo(ctx, server, o.useSudo, `edit ${abs}`);
        const cur = await remoteFiles.read(server, abs, { maxBytes: config.files.maxWriteBytes + 1, sudo });
        if (cur.binary) throw new PolicyError('不能编辑二进制文件');
        if (cur.truncated) throw new PolicyError('文件过大，无法编辑');
        if (!o.oldText) throw new PolicyError('old_text 不能为空');
        const count = cur.content.split(o.oldText).length - 1;
        if (count === 0) throw new PolicyError('未找到 old_text，请先用 read_file 确认文件内容');
        if (count > 1 && !o.replaceAll) throw new PolicyError(`old_text 出现了 ${count} 次，请提供更多上下文使其唯一，或设置 replace_all`);
        const next = o.replaceAll ? cur.content.split(o.oldText).join(o.newText) : cur.content.replace(o.oldText, () => o.newText);
        await remoteFiles.write(server, abs, next, { mode: 'overwrite', backup: o.backup, sudo });
        return { path: abs, replacements: o.replaceAll ? count : 1 };
      },
      (r) => `替换 ${r.replacements} 处`,
    );
  },
  mkdir(ctx: OpContext, server: ServerRecord, p: string, recursive: boolean, useSudo?: boolean) {
    return fileOp(ctx, server, 'mkdir', p, 'write', !!useSudo, (abs) =>
      remoteFiles.mkdir(server, abs, recursive, fileSudo(ctx, server, useSudo, `mkdir ${abs}`)),
    );
  },
  remove(ctx: OpContext, server: ServerRecord, p: string, recursive: boolean, useSudo?: boolean) {
    const abs = normalizeRemotePath(p, server.defaultCwd);
    if (abs === '/' || /^\/[^/]+\/?$/.test(abs)) {
      const err = new PolicyError(`拒绝删除顶层目录 ${abs}`);
      auditRepo.blocked(
        { actor: ctx.actor, serverId: server.id, serverName: server.name, kind: 'file', action: 'remove', path: abs },
        err.message,
      );
      throw err;
    }
    return fileOp(ctx, server, 'remove', p, 'write', !!useSudo, (a) =>
      remoteFiles.remove(server, a, recursive, fileSudo(ctx, server, useSudo, `rm ${a}`)),
    );
  },
  rename(ctx: OpContext, server: ServerRecord, from: string, to: string, useSudo?: boolean) {
    const absTo = normalizeRemotePath(to, server.defaultCwd);
    checkPath(server, absTo, 'write');
    return fileOp(
      ctx,
      server,
      'rename',
      from,
      'write',
      !!useSudo,
      (abs) => remoteFiles.rename(server, abs, absTo, fileSudo(ctx, server, useSudo, `mv ${abs} ${absTo}`)),
      () => `→ ${absTo}`,
    );
  },
};

export { AccessError, PolicyError };
