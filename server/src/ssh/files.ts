import path from 'node:path';
import type { Client, SFTPWrapper, Stats } from 'ssh2';
import { randomToken } from '../crypto.ts';
import type { ServerRecord } from '../repo/servers.ts';
import { execOnClient, shQuote, type SudoProvider } from './exec.ts';
import { sshPool } from './pool.ts';

export interface FileEntry {
  name: string;
  type: 'file' | 'dir' | 'symlink' | 'other';
  size: number;
  mode: string;
  mtime: number;
}

export class FileOpError extends Error {}

const S_IFMT = 0o170000;
function typeOf(mode: number): FileEntry['type'] {
  switch (mode & S_IFMT) {
    case 0o100000:
      return 'file';
    case 0o040000:
      return 'dir';
    case 0o120000:
      return 'symlink';
    default:
      return 'other';
  }
}

function sftpErr(err: unknown, p: string): FileOpError {
  const e = err as { code?: number; message?: string };
  const reason = e.code === 2 ? '文件不存在' : e.code === 3 ? '权限不足（可使用 use_sudo）' : (e.message ?? String(err));
  return new FileOpError(`${p}: ${reason}`);
}

const call = <T>(fn: (cb: (err: Error | null | undefined, v: T) => void) => void) =>
  new Promise<T>((resolve, reject) => fn((err, v) => (err ? reject(err) : resolve(v))));

function statP(sftp: SFTPWrapper, p: string) {
  return call<Stats>((cb) => sftp.stat(p, cb));
}
function lstatP(sftp: SFTPWrapper, p: string) {
  return call<Stats>((cb) => sftp.lstat(p, cb));
}

async function readBuffer(sftp: SFTPWrapper, p: string, maxBytes: number): Promise<{ data: Buffer; size: number; truncated: boolean }> {
  const st = await statP(sftp, p);
  if (typeOf(st.mode) === 'dir') throw new FileOpError(`${p} 是目录`);
  const want = Math.min(st.size, maxBytes);
  const handle = await call<Buffer>((cb) => sftp.open(p, 'r', cb));
  try {
    const buf = Buffer.alloc(want);
    let off = 0;
    while (off < want) {
      const n = await new Promise<number>((resolve, reject) =>
        sftp.read(handle, buf, off, Math.min(32768, want - off), off, (err, bytesRead) => (err ? reject(err) : resolve(bytesRead))),
      );
      if (n === 0) break;
      off += n;
    }
    return { data: buf.subarray(0, off), size: st.size, truncated: st.size > want };
  } finally {
    await call<void>((cb) => sftp.close(handle, cb)).catch(() => {});
  }
}

async function writeBuffer(sftp: SFTPWrapper, p: string, data: Buffer, mode?: number) {
  const handle = await call<Buffer>((cb) => sftp.open(p, 'w', mode !== undefined ? { mode } : {}, cb));
  try {
    let off = 0;
    while (off < data.length) {
      const len = Math.min(32768, data.length - off);
      await call<void>((cb) => sftp.write(handle, data, off, len, off, cb));
      off += len;
    }
  } finally {
    await call<void>((cb) => sftp.close(handle, cb)).catch(() => {});
  }
}

async function renameOver(sftp: SFTPWrapper, from: string, to: string) {
  // SFTPv3 rename fails if the target exists; OpenSSH's posix-rename extension replaces atomically.
  try {
    await call<void>((cb) => sftp.ext_openssh_rename(from, to, cb));
  } catch {
    await call<void>((cb) => sftp.unlink(to, cb)).catch(() => {});
    await call<void>((cb) => sftp.rename(from, to, cb));
  }
}

function looksBinary(buf: Buffer): boolean {
  const sample = buf.subarray(0, 8000);
  return sample.includes(0);
}

export interface ReadResult {
  path: string;
  size: number;
  content: string;
  /** 1-based line range returned */
  startLine: number;
  endLine: number;
  totalLines: number | null;
  truncated: boolean;
  binary: boolean;
}

function sliceLines(text: string, offset: number | undefined, limit: number | undefined, fileTruncated: boolean) {
  const lines = text.split('\n');
  const total = lines.length;
  const start = Math.max(1, offset ?? 1);
  const end = limit ? Math.min(total, start + limit - 1) : total;
  return {
    content: lines.slice(start - 1, end).join('\n'),
    startLine: start,
    endLine: end,
    totalLines: fileTruncated ? null : total,
    truncated: fileTruncated || end < total,
  };
}

async function sudoExec(client: Client, command: string, sudo: SudoProvider, maxChars: number) {
  const r = await execOnClient(client, command, { timeoutMs: 120_000, sudo, maxChars });
  if (r.sudoError) throw new FileOpError(r.sudoError);
  if (r.exitCode !== 0) throw new FileOpError((r.stderr || r.stdout || `exit code ${r.exitCode}`).trim());
  return r;
}

export const remoteFiles = {
  async listDir(server: ServerRecord, p: string): Promise<FileEntry[]> {
    return sshPool.use(server, async (_c, { sftp: getSftp }) => {
      const sftp = await getSftp();
      try {
        const list = await call<{ filename: string; attrs: Stats }[]>((cb) => sftp.readdir(p, cb));
        return list
          .map((e) => ({
            name: e.filename,
            type: typeOf(e.attrs.mode),
            size: e.attrs.size,
            mode: (e.attrs.mode & 0o7777).toString(8).padStart(4, '0'),
            mtime: e.attrs.mtime * 1000,
          }))
          .sort((a, b) => (a.type === 'dir' ? 0 : 1) - (b.type === 'dir' ? 0 : 1) || a.name.localeCompare(b.name));
      } catch (err) {
        throw sftpErr(err, p);
      }
    });
  },

  async stat(server: ServerRecord, p: string) {
    return sshPool.use(server, async (_c, { sftp: getSftp }) => {
      const sftp = await getSftp();
      try {
        const st = await lstatP(sftp, p);
        return {
          path: p,
          type: typeOf(st.mode),
          size: st.size,
          mode: (st.mode & 0o7777).toString(8).padStart(4, '0'),
          uid: st.uid,
          gid: st.gid,
          mtime: st.mtime * 1000,
          atime: st.atime * 1000,
        };
      } catch (err) {
        throw sftpErr(err, p);
      }
    });
  },

  async read(
    server: ServerRecord,
    p: string,
    opts: { offset?: number; limit?: number; maxBytes: number; sudo?: SudoProvider },
  ): Promise<ReadResult> {
    return sshPool.use(server, async (client, { sftp: getSftp }) => {
      let data: Buffer;
      let size: number;
      let truncated: boolean;
      if (opts.sudo) {
        const r = await sudoExec(
          client,
          `sudo stat -c %s -- ${shQuote(p)} && sudo head -c ${opts.maxBytes} -- ${shQuote(p)}`,
          opts.sudo,
          opts.maxBytes + 64,
        );
        const nl = r.stdout.indexOf('\n');
        size = Number.parseInt(r.stdout.slice(0, nl), 10);
        data = Buffer.from(r.stdout.slice(nl + 1), 'utf8');
        truncated = size > opts.maxBytes;
      } else {
        const sftp = await getSftp();
        try {
          ({ data, size, truncated } = await readBuffer(sftp, p, opts.maxBytes));
        } catch (err) {
          throw err instanceof FileOpError ? err : sftpErr(err, p);
        }
      }
      if (looksBinary(data)) {
        return { path: p, size, content: '', startLine: 0, endLine: 0, totalLines: null, truncated, binary: true };
      }
      return { path: p, size, binary: false, ...sliceLines(data.toString('utf8'), opts.offset, opts.limit, truncated) };
    });
  },

  /**
   * Writes atomically: temp file next to the target, then rename. Keeps the existing file mode.
   * With sudo: upload to /tmp, then `sudo sh -c 'cat tmp > target'` (keeps target owner and mode).
   */
  async write(
    server: ServerRecord,
    p: string,
    content: string,
    opts: { mode: 'overwrite' | 'append' | 'create'; backup: boolean; sudo?: SudoProvider },
  ): Promise<{ path: string; bytes: number; created: boolean; backupPath: string | null }> {
    return sshPool.use(server, async (client, { sftp: getSftp }) => {
      const sftp = await getSftp();
      let existing: Stats | null = null;
      try {
        existing = await statP(sftp, p);
      } catch {
        existing = null;
      }
      if (existing && typeOf(existing.mode) === 'dir') throw new FileOpError(`${p} 是目录`);
      if (opts.mode === 'create' && existing) throw new FileOpError(`${p} 已存在`);

      let data = Buffer.from(content, 'utf8');
      const backupPath = opts.backup && existing ? `${p}.bak` : null;

      if (opts.sudo) {
        const tmp = `/tmp/.mcp-upload-${randomToken(8).replace(/[^A-Za-z0-9]/g, 'x')}`;
        await writeBuffer(sftp, tmp, data, 0o600);
        try {
          const redirect = opts.mode === 'append' ? '>>' : '>';
          const backup = backupPath ? `sudo cp -p -- ${shQuote(p)} ${shQuote(backupPath)} && ` : '';
          await sudoExec(client, `${backup}sudo sh -c 'cat "$1" ${redirect} "$2"' _ ${shQuote(tmp)} ${shQuote(p)}`, opts.sudo, 4096);
        } finally {
          await call<void>((cb) => sftp.unlink(tmp, cb)).catch(() => {});
        }
        return { path: p, bytes: data.length, created: !existing, backupPath };
      }

      try {
        if (opts.mode === 'append' && existing) {
          const old = await readBuffer(sftp, p, existing.size);
          data = Buffer.concat([old.data, data]);
        }
        if (backupPath) {
          const old = await readBuffer(sftp, p, existing!.size);
          await writeBuffer(sftp, backupPath, old.data, existing!.mode & 0o7777);
        }
        const dir = path.posix.dirname(p);
        const tmp = path.posix.join(dir, `.${path.posix.basename(p)}.mcp-tmp-${randomToken(6).replace(/[^A-Za-z0-9]/g, 'x')}`);
        await writeBuffer(sftp, tmp, data, existing ? existing.mode & 0o7777 : 0o644);
        try {
          await renameOver(sftp, tmp, p);
        } catch (err) {
          await call<void>((cb) => sftp.unlink(tmp, cb)).catch(() => {});
          throw err;
        }
        return { path: p, bytes: data.length, created: !existing, backupPath };
      } catch (err) {
        throw err instanceof FileOpError ? err : sftpErr(err, p);
      }
    });
  },

  async mkdir(server: ServerRecord, p: string, recursive: boolean, sudo?: SudoProvider) {
    return sshPool.use(server, async (client, { sftp: getSftp }) => {
      if (sudo || recursive) {
        const cmd = `${sudo ? 'sudo ' : ''}mkdir ${recursive ? '-p ' : ''}-- ${shQuote(p)}`;
        if (sudo) await sudoExec(client, cmd, sudo, 4096);
        else {
          const r = await execOnClient(client, cmd, { timeoutMs: 30_000, maxChars: 4096 });
          if (r.exitCode !== 0) throw new FileOpError(r.stderr.trim() || `mkdir 失败`);
        }
        return;
      }
      const sftp = await getSftp();
      try {
        await call<void>((cb) => sftp.mkdir(p, cb));
      } catch (err) {
        throw sftpErr(err, p);
      }
    });
  },

  async remove(server: ServerRecord, p: string, recursive: boolean, sudo?: SudoProvider) {
    return sshPool.use(server, async (client, { sftp: getSftp }) => {
      if (sudo || recursive) {
        const cmd = `${sudo ? 'sudo ' : ''}rm ${recursive ? '-r ' : ''}-f -- ${shQuote(p)}`;
        if (sudo) await sudoExec(client, cmd, sudo, 4096);
        else {
          const r = await execOnClient(client, cmd, { timeoutMs: 120_000, maxChars: 4096 });
          if (r.exitCode !== 0) throw new FileOpError(r.stderr.trim() || 'rm 失败');
        }
        return;
      }
      const sftp = await getSftp();
      try {
        const st = await lstatP(sftp, p);
        if (typeOf(st.mode) === 'dir') await call<void>((cb) => sftp.rmdir(p, cb));
        else await call<void>((cb) => sftp.unlink(p, cb));
      } catch (err) {
        throw sftpErr(err, p);
      }
    });
  },

  async rename(server: ServerRecord, from: string, to: string, sudo?: SudoProvider) {
    return sshPool.use(server, async (client, { sftp: getSftp }) => {
      if (sudo) {
        await sudoExec(client, `sudo mv -- ${shQuote(from)} ${shQuote(to)}`, sudo, 4096);
        return;
      }
      const sftp = await getSftp();
      try {
        await call<void>((cb) => sftp.rename(from, to, cb));
      } catch (err) {
        throw sftpErr(err, from);
      }
    });
  },
};
