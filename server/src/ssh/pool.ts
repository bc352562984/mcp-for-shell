import { createHash } from 'node:crypto';
import { Client, type ConnectConfig, type SFTPWrapper } from 'ssh2';
import { config } from '../config.ts';
import type { ServerRecord } from '../repo/servers.ts';

/** OpenSSH-style fingerprint: SHA256:<base64 without padding> */
export function fingerprintOf(key: Buffer): string {
  return 'SHA256:' + createHash('sha256').update(key).digest('base64').replace(/=+$/, '');
}

export class HostKeyError extends Error {}

function buildConfig(server: ServerRecord, verify: (fp: string) => boolean): ConnectConfig {
  const base: ConnectConfig = {
    host: server.host,
    port: server.port,
    username: server.username,
    readyTimeout: config.ssh.readyTimeoutMs,
    keepaliveInterval: config.ssh.keepaliveIntervalMs,
    keepaliveCountMax: 3,
    hostVerifier: (key: Buffer) => verify(fingerprintOf(key)),
  };
  if (server.authType === 'password') {
    base.password = server.secret ?? '';
    // Some servers only offer keyboard-interactive for password logins.
    base.tryKeyboard = true;
  } else {
    base.privateKey = server.secret ?? '';
    if (server.passphrase) base.passphrase = server.passphrase;
  }
  return base;
}

function connectClient(server: ServerRecord, verify: (fp: string) => boolean): Promise<Client> {
  return new Promise((resolve, reject) => {
    const client = new Client();
    let settled = false;
    client.on('keyboard-interactive', (_name, _instr, _lang, prompts, finish) => {
      finish(prompts.map(() => server.secret ?? ''));
    });
    client.once('ready', () => {
      settled = true;
      resolve(client);
    });
    client.once('error', (err) => {
      if (!settled) {
        settled = true;
        reject(err);
      }
    });
    client.connect(buildConfig(server, verify));
  });
}

/**
 * Connects once without trusting anything, to read the host key fingerprint and check credentials.
 * Used by the panel's "test connection" button.
 */
export async function probeServer(server: ServerRecord): Promise<{ fingerprint: string | null; ok: boolean; error?: string }> {
  let fingerprint: string | null = null;
  try {
    const client = await connectClient(server, (fp) => {
      fingerprint = fp;
      return true;
    });
    client.end();
    return { fingerprint, ok: true };
  } catch (err) {
    return { fingerprint, ok: false, error: (err as Error).message };
  }
}

interface Entry {
  client: Client;
  /** Fingerprint + credential version; a change forces reconnect. */
  version: number;
  active: number;
  idleTimer: NodeJS.Timeout | null;
  sftp: Promise<SFTPWrapper> | null;
  closed: boolean;
  retired: boolean;
}

class Semaphore {
  private queue: (() => void)[] = [];
  private count = 0;
  private readonly max: number;
  constructor(max: number) {
    this.max = max;
  }
  async acquire(): Promise<() => void> {
    if (this.count >= this.max) await new Promise<void>((r) => this.queue.push(r));
    this.count += 1;
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.count -= 1;
      this.queue.shift()?.();
    };
  }
}

/**
 * One SSH connection per server, shared by concurrent channels.
 * Connections close after SSH_IDLE_CLOSE_MS without active channels.
 */
class SshPool {
  private entries = new Map<number, Entry>();
  private connecting = new Map<number, Promise<Entry>>();
  private limits = new Map<number, Semaphore>();

  private async connect(server: ServerRecord): Promise<Entry> {
    if (!server.hostFingerprint) {
      throw new HostKeyError(`服务器 ${server.name} 尚未确认主机指纹，请先在管理面板中"测试连接"并信任指纹`);
    }
    let mismatch: string | null = null;
    let client: Client;
    try {
      client = await connectClient(server, (fp) => {
        if (fp === server.hostFingerprint) return true;
        mismatch = fp;
        return false;
      });
    } catch (err) {
      if (mismatch) {
        throw new HostKeyError(
          `服务器 ${server.name} 的主机指纹与已信任的不一致（期望 ${server.hostFingerprint}，实际 ${mismatch}），已拒绝连接。可能遭遇中间人攻击或服务器已重装。`,
        );
      }
      throw err;
    }
    const entry: Entry = { client, version: server.updatedAt, active: 0, idleTimer: null, sftp: null, closed: false, retired: false };
    const drop = () => {
      entry.closed = true;
      if (entry.idleTimer) clearTimeout(entry.idleTimer);
      if (this.entries.get(server.id) === entry) this.entries.delete(server.id);
    };
    client.on('close', drop);
    client.on('error', drop);
    this.entries.set(server.id, entry);
    return entry;
  }

  private async getEntry(server: ServerRecord): Promise<Entry> {
    const existing = this.entries.get(server.id);
    if (existing && !existing.closed && existing.version === server.updatedAt) return existing;
    if (existing) this.retire(server.id);
    const pending = this.connecting.get(server.id);
    if (pending) return pending;
    const p = this.connect(server).finally(() => this.connecting.delete(server.id));
    this.connecting.set(server.id, p);
    return p;
  }

  /**
   * Borrow the connection for the duration of `fn`. Keeps it from idling out while channels run,
   * and enforces per-server channel concurrency.
   */
  async use<T>(server: ServerRecord, fn: (client: Client, entry: { sftp: () => Promise<SFTPWrapper> }) => Promise<T>): Promise<T> {
    let limit = this.limits.get(server.id);
    if (!limit) {
      limit = new Semaphore(config.exec.perServerConcurrency);
      this.limits.set(server.id, limit);
    }
    const release = await limit.acquire();
    try {
      const entry = await this.getEntry(server);
      entry.active += 1;
      if (entry.idleTimer) {
        clearTimeout(entry.idleTimer);
        entry.idleTimer = null;
      }
      try {
        return await fn(entry.client, { sftp: () => this.getSftp(entry) });
      } finally {
        entry.active -= 1;
        if (entry.active === 0 && entry.retired) {
          entry.client.end();
        } else if (entry.active === 0 && !entry.closed) {
          entry.idleTimer = setTimeout(() => {
            if (entry.active === 0) entry.client.end();
          }, config.ssh.idleCloseMs);
        }
      }
    } finally {
      release();
    }
  }

  private getSftp(entry: Entry): Promise<SFTPWrapper> {
    if (!entry.sftp) {
      entry.sftp = new Promise<SFTPWrapper>((resolve, reject) => {
        entry.client.sftp((err, sftp) => {
          if (err) {
            entry.sftp = null;
            reject(err);
            return;
          }
          sftp.on('close', () => {
            entry.sftp = null;
          });
          resolve(sftp);
        });
      });
    }
    return entry.sftp;
  }

  /**
   * Stop handing out a server's connection, e.g. after its config changed.
   * Channels already running (background tasks) finish on the old connection, which closes afterwards.
   */
  retire(serverId: number) {
    const entry = this.entries.get(serverId);
    if (!entry) return;
    this.entries.delete(serverId);
    entry.retired = true;
    if (entry.idleTimer) clearTimeout(entry.idleTimer);
    if (entry.active === 0) entry.client.end();
  }

  /** Close immediately, cutting running channels. */
  private destroy(serverId: number) {
    const entry = this.entries.get(serverId);
    if (!entry) return;
    this.entries.delete(serverId);
    entry.client.end();
  }

  status() {
    return [...this.entries.entries()].map(([serverId, e]) => ({ serverId, activeChannels: e.active }));
  }

  closeAll() {
    for (const id of [...this.entries.keys()]) this.destroy(id);
  }
}

export const sshPool = new SshPool();
