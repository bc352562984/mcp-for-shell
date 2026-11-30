import { randomToken } from '../crypto.ts';
import { config } from '../config.ts';
import { auditRepo, makeSummary, type AuditStatus } from '../repo/audit.ts';
import type { ServerRecord } from '../repo/servers.ts';
import { execCommand } from '../ssh/exec.ts';
import { makeSudoProvider, type OpContext } from './context.ts';
import { guardCommand, statusOf } from './ops.ts';
import type { SudoRequest } from '../sudo.ts';

export type TaskState = 'running' | 'waiting_sudo' | AuditStatus;

/** Merged stdout/stderr ring buffer with absolute byte-ish (char) offsets for incremental reads. */
class OutputLog {
  private buf = '';
  /** Absolute offset of buf[0]. */
  private start = 0;
  private readonly max: number;
  constructor(max: number) {
    this.max = max;
  }
  append(text: string) {
    this.buf += text;
    if (this.buf.length > this.max) {
      const drop = this.buf.length - this.max;
      this.buf = this.buf.slice(drop);
      this.start += drop;
    }
  }
  get end() {
    return this.start + this.buf.length;
  }
  read(since: number, maxChars: number): { text: string; from: number; next: number; dropped: number } {
    const from = Math.max(since, this.start);
    const dropped = from - since;
    const text = this.buf.slice(from - this.start, from - this.start + maxChars);
    return { text, from, next: from + text.length, dropped: Math.max(0, dropped) };
  }
  tail(maxChars: number) {
    return this.buf.slice(-maxChars);
  }
}

export interface Task {
  id: string;
  serverId: number;
  serverName: string;
  command: string;
  cwd: string | null;
  state: TaskState;
  exitCode: number | null;
  startedAt: number;
  finishedAt: number | null;
  batchId: string | null;
  error: string | null;
  sudoRequest: { id: string; url: string } | null;
  tokenName: string | null;
  tokenId: number | null;
  log: OutputLog;
  abort: AbortController;
}

export type TaskView = Omit<Task, 'log' | 'abort'> & { outputChars: number };

function view(t: Task): TaskView {
  const { log, abort: _abort, ...rest } = t;
  return { ...rest, outputChars: log.end };
}

class TaskManager {
  private tasks = new Map<string, Task>();
  private active = new Set<Promise<void>>();
  private stopping = false;

  constructor() {
    setInterval(() => this.gc(), 60_000).unref();
  }

  private gc() {
    const cutoff = Date.now() - config.tasks.retainMs;
    for (const [id, t] of this.tasks) {
      if (t.finishedAt && t.finishedAt < cutoff) this.tasks.delete(id);
    }
  }

  runningCount() {
    return [...this.tasks.values()].filter((t) => t.state === 'running' || t.state === 'waiting_sudo').length;
  }

  start(
    ctx: OpContext,
    server: ServerRecord,
    p: { command: string; cwd?: string; env?: Record<string, string>; timeoutMs?: number },
    extra: { batchId?: string } = {},
  ): TaskView {
    if (this.stopping) throw new Error('服务正在关闭');
    if (this.runningCount() >= config.tasks.maxRunning) {
      throw new Error(`后台任务数已达上限 ${config.tasks.maxRunning}`);
    }
    guardCommand(ctx, server, p.command, 'task', extra);
    const id = 't_' + randomToken(9).replace(/[^A-Za-z0-9]/g, 'x');
    const abort = new AbortController();
    const task: Task = {
      id,
      serverId: server.id,
      serverName: server.name,
      command: p.command,
      cwd: p.cwd ?? server.defaultCwd,
      state: 'running',
      exitCode: null,
      startedAt: Date.now(),
      finishedAt: null,
      batchId: extra.batchId ?? null,
      error: null,
      sudoRequest: null,
      tokenName: ctx.actor.tokenName,
      tokenId: ctx.actor.tokenId,
      log: new OutputLog(config.tasks.bufferBytes),
      abort,
    };
    this.tasks.set(id, task);

    const auditId = auditRepo.start({
      actor: ctx.actor,
      serverId: server.id,
      serverName: server.name,
      kind: 'task',
      action: 'exec',
      command: p.command,
      batchId: extra.batchId,
      taskId: id,
    });

    // The task outlives the MCP request, so it gets its own abort signal (kill_task), not the request's.
    const taskCtx: OpContext = { ...ctx, signal: abort.signal };
    const onRequest = (req: SudoRequest | null) => {
      task.sudoRequest = req ? { id: req.id, url: '' } : null;
    };
    const sudo = makeSudoProvider(server, taskCtx, { command: p.command, reason: '后台任务需要 sudo 密码', taskId: id, onRequest });
    const notify = ctx.notifySudo;
    taskCtx.notifySudo = (req, url) => {
      if (task.sudoRequest) task.sudoRequest.url = url;
      notify?.(req, url);
    };

    let stdoutAll = '';
    let stderrAll = '';
    const execution = execCommand(server, p.command, {
      cwd: task.cwd,
      env: p.env,
      timeoutMs: Math.min(Math.max(p.timeoutMs ?? config.tasks.maxRuntimeMs, 1000), config.tasks.maxRuntimeMs),
      maxChars: 4096,
      signal: abort.signal,
      sudo,
      onStdout: (s) => {
        task.log.append(s);
        if (stdoutAll.length < 2000) stdoutAll += s;
      },
      onStderr: (s) => {
        task.log.append(s);
        if (stderrAll.length < 2000) stderrAll += s;
      },
      onState: (st) => {
        task.state = st;
      },
    })
      .then((r) => {
        task.state = statusOf(r);
        task.exitCode = r.exitCode;
        task.error = r.sudoError ?? (r.timedOut ? '执行超时' : null);
        auditRepo.finish(auditId, {
          status: task.state as AuditStatus,
          exitCode: r.exitCode,
          durationMs: r.durationMs,
          stdoutBytes: r.stdoutBytes,
          stderrBytes: r.stderrBytes,
          summary: makeSummary(r.stdout, r.stderr),
          error: task.error,
          usedSudo: r.usedSudo,
        });
      })
      .catch((err: Error) => {
        task.state = 'error';
        task.error = err.message;
        auditRepo.finish(auditId, { status: 'error', error: err.message });
      })
      .finally(() => {
        task.finishedAt = Date.now();
        task.sudoRequest = null;
        this.active.delete(execution);
      });
    this.active.add(execution);
    return view(task);
  }

  get(id: string, ctx?: OpContext): Task | undefined {
    const t = this.tasks.get(id);
    if (t && ctx?.serverScope && !ctx.serverScope.includes(t.serverName)) return undefined;
    return t;
  }

  output(id: string, since: number, maxChars: number, ctx?: OpContext) {
    const t = this.get(id, ctx);
    if (!t) return undefined;
    return { task: view(t), ...t.log.read(since, maxChars) };
  }

  tail(id: string, maxChars: number) {
    const t = this.tasks.get(id);
    return t ? t.log.tail(maxChars) : undefined;
  }

  kill(id: string, ctx?: OpContext): boolean {
    const t = this.get(id, ctx);
    if (!t || t.finishedAt) return false;
    t.abort.abort();
    return true;
  }

  list(ctx?: OpContext): TaskView[] {
    return [...this.tasks.values()]
      .filter((t) => !ctx?.serverScope || ctx.serverScope.includes(t.serverName))
      .sort((a, b) => b.startedAt - a.startedAt)
      .map(view);
  }

  async stop() {
    this.stopping = true;
    for (const t of this.tasks.values()) if (!t.finishedAt) t.abort.abort();
    await Promise.allSettled(this.active);
  }
}

export const taskManager = new TaskManager();
