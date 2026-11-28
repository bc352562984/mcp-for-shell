import { randomToken } from '../crypto.ts';
import { config } from '../config.ts';
import type { ServerRecord } from '../repo/servers.ts';
import type { OpContext } from './context.ts';
import { runExec, statusOf, type ExecParams } from './ops.ts';
import { taskManager, type TaskView } from './tasks.ts';

export interface BatchItemResult {
  server: string;
  status: string;
  exitCode: number | null;
  durationMs: number | null;
  stdout: string;
  stderr: string;
  error: string | null;
}

async function mapLimit<T, R>(items: T[], limit: number, fn: (item: T) => Promise<R>): Promise<R[]> {
  const results = new Array<R>(items.length);
  let next = 0;
  const workers = Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (next < items.length) {
      const i = next++;
      results[i] = await fn(items[i]!);
    }
  });
  await Promise.all(workers);
  return results;
}

/** Runs the same command on several servers and waits for all of them. */
export async function runBatch(
  ctx: OpContext,
  servers: ServerRecord[],
  p: ExecParams,
  opts: { concurrency?: number; stopOnError?: boolean },
): Promise<{ batchId: string; results: BatchItemResult[] }> {
  const batchId = 'b_' + randomToken(9).replace(/[^A-Za-z0-9]/g, 'x');
  // Keep the combined result within the per-call output budget.
  const perServerChars = Math.max(1000, Math.floor(config.exec.maxOutputBytes / Math.max(1, servers.length)));
  let stop = false;
  const results = await mapLimit(servers, Math.min(Math.max(opts.concurrency ?? 5, 1), 20), async (server) => {
    if (stop) {
      return { server: server.name, status: 'skipped', exitCode: null, durationMs: null, stdout: '', stderr: '', error: '前序服务器失败，已跳过' };
    }
    try {
      const r = await runExec(ctx, server, p, { kind: 'batch', batchId, maxChars: perServerChars });
      const status = statusOf(r);
      if (status !== 'ok' && opts.stopOnError) stop = true;
      return {
        server: server.name,
        status,
        exitCode: r.exitCode,
        durationMs: r.durationMs,
        stdout: r.stdout,
        stderr: r.stderr,
        error: r.sudoError ?? (r.timedOut ? '执行超时' : null),
      };
    } catch (err) {
      if (opts.stopOnError) stop = true;
      return { server: server.name, status: 'error', exitCode: null, durationMs: null, stdout: '', stderr: '', error: (err as Error).message };
    }
  });
  return { batchId, results };
}

/** Starts one background task per server and returns immediately. */
export function startBatchTasks(
  ctx: OpContext,
  servers: ServerRecord[],
  p: ExecParams,
): { batchId: string; tasks: (TaskView | { serverName: string; error: string })[] } {
  const batchId = 'b_' + randomToken(9).replace(/[^A-Za-z0-9]/g, 'x');
  const tasks = servers.map((server) => {
    try {
      return taskManager.start(ctx, server, p, { batchId });
    } catch (err) {
      return { serverName: server.name, error: (err as Error).message };
    }
  });
  return { batchId, tasks };
}
