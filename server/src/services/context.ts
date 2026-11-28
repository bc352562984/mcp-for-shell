import type { Actor } from '../repo/audit.ts';
import type { ServerRecord } from '../repo/servers.ts';
import { sudoBroker, type SudoRequest } from '../sudo.ts';
import type { SudoProvider } from '../ssh/exec.ts';

/**
 * Per-call context: who is calling, which servers they may use,
 * and how to tell the human that a sudo password is needed.
 */
export interface OpContext {
  actor: Actor;
  /** null = all servers */
  serverScope: string[] | null;
  /** Called when a sudo password must be typed by the human. */
  notifySudo?: (req: SudoRequest, url: string) => void;
  signal?: AbortSignal;
}

export class AccessError extends Error {}

export function assertServerAccess(ctx: OpContext, server: ServerRecord) {
  if (ctx.serverScope && !ctx.serverScope.includes(server.name)) {
    throw new AccessError(`当前令牌无权访问服务器 ${server.name}`);
  }
}

/**
 * Password source for sudo prompts: the stored sudo password first; if sudo rejects it (or none is stored),
 * ask the human through the web panel. The password never goes to the AI client.
 */
export function makeSudoProvider(
  server: ServerRecord,
  ctx: OpContext,
  info: { command: string; reason: string; taskId?: string | null; onRequest?: (req: SudoRequest | null) => void },
): SudoProvider {
  let storedBad = false;
  // Last password not rejected by sudo; reused for later prompts of the same operation.
  let known: string | null = null;
  return async ({ rejected }) => {
    if (rejected) {
      if (known !== null && known === server.sudoPassword) storedBad = true;
      known = null;
    }
    if (known !== null) return known;
    if (server.sudoPassword && !storedBad) {
      known = server.sudoPassword;
      return known;
    }
    const { req, promise } = sudoBroker.request(
      {
        serverId: server.id,
        serverName: server.name,
        username: server.username,
        command: info.command,
        reason: rejected ? `${info.reason}（上次输入的密码被拒绝）` : info.reason,
        taskId: info.taskId ?? null,
      },
      ctx.signal,
    );
    info.onRequest?.(req);
    ctx.notifySudo?.(req, sudoBroker.url(req.id));
    const pw = await promise;
    info.onRequest?.(null);
    known = pw;
    return pw;
  };
}
