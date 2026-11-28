import { EventEmitter } from 'node:events';
import { randomToken } from './crypto.ts';
import { config } from './config.ts';

/**
 * Pending sudo password requests. The password is entered by the human in the web panel
 * (or via an MCP URL elicitation that opens the same page) and never passes through the AI client.
 */
export interface SudoRequest {
  id: string;
  serverId: number;
  serverName: string;
  username: string;
  command: string;
  reason: string;
  createdAt: number;
  expiresAt: number;
  taskId: string | null;
}

interface Pending {
  req: SudoRequest;
  resolve: (password: string | null) => void;
  timer: NodeJS.Timeout;
}

class SudoBroker extends EventEmitter {
  private pending = new Map<string, Pending>();

  /** Resolves with the password, or null if cancelled / timed out / aborted. */
  request(
    info: Omit<SudoRequest, 'id' | 'createdAt' | 'expiresAt'>,
    signal?: AbortSignal,
  ): { req: SudoRequest; promise: Promise<string | null> } {
    const id = randomToken(18);
    const createdAt = Date.now();
    const req: SudoRequest = { ...info, id, createdAt, expiresAt: createdAt + config.sudo.promptTimeoutMs };
    let resolveFn!: (v: string | null) => void;
    const promise = new Promise<string | null>((resolve) => (resolveFn = resolve));
    const finish = (value: string | null) => {
      const p = this.pending.get(id);
      if (!p) return;
      clearTimeout(p.timer);
      this.pending.delete(id);
      this.emit('change');
      this.emit('done', id);
      p.resolve(value);
    };
    const timer = setTimeout(() => finish(null), config.sudo.promptTimeoutMs);
    this.pending.set(id, { req, resolve: resolveFn, timer });
    signal?.addEventListener('abort', () => finish(null), { once: true });
    this.emit('change');
    return { req, promise };
  }

  url(id: string): string {
    return `${config.publicUrl}/sudo/${id}`;
  }

  list(): SudoRequest[] {
    return [...this.pending.values()].map((p) => p.req);
  }

  get(id: string): SudoRequest | undefined {
    return this.pending.get(id)?.req;
  }

  submit(id: string, password: string): boolean {
    return this.settle(id, password);
  }

  cancel(id: string): boolean {
    return this.settle(id, null);
  }

  private settle(id: string, value: string | null): boolean {
    const p = this.pending.get(id);
    if (!p) return false;
    clearTimeout(p.timer);
    this.pending.delete(id);
    this.emit('change');
    this.emit('done', id);
    p.resolve(value);
    return true;
  }

  /** Calls cb once the request is answered, cancelled or expired. */
  onDone(id: string, cb: () => void) {
    if (!this.pending.has(id)) {
      cb();
      return;
    }
    const listener = (doneId: string) => {
      if (doneId !== id) return;
      this.off('done', listener);
      cb();
    };
    this.on('done', listener);
  }
}

export const sudoBroker = new SudoBroker();
