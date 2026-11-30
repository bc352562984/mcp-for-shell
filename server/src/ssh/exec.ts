import { StringDecoder } from 'node:string_decoder';
import type { Client, ClientChannel } from 'ssh2';
import { randomToken } from '../crypto.ts';
import type { ServerRecord } from '../repo/servers.ts';
import { sshPool } from './pool.ts';

export function shQuote(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

export const usesSudo = (command: string) => /(^|[^\w-])sudo(\s|$)/.test(command);

/**
 * Asked for the sudo password each time sudo prompts. `rejected` is true when sudo reported that
 * the previously supplied password was wrong. Return null to give up (the command is then terminated).
 */
export type SudoProvider = (ctx: { rejected: boolean; prompt: number }) => Promise<string | null>;

// Classic sudo: "Sorry, try again."  sudo-rs (Ubuntu 25.10+): "Authentication failed, try again."
const SUDO_REJECTED = /Sorry, try again|Authentication failed|incorrect password|对不起，请重试|請重試/i;

export interface ExecOptions {
  cwd?: string | null;
  env?: Record<string, string>;
  timeoutMs: number;
  sudo?: SudoProvider;
  /** Streamed output (already stripped of internal markers). */
  onStdout?: (text: string) => void;
  onStderr?: (text: string) => void;
  onState?: (state: 'running' | 'waiting_sudo') => void;
  /** Abort = kill the remote process. */
  signal?: AbortSignal;
  /** Max chars kept per stream in the result (head + tail). */
  maxChars: number;
}

export interface ExecResult {
  exitCode: number | null;
  signal: string | null;
  stdout: string;
  stderr: string;
  stdoutBytes: number;
  stderrBytes: number;
  truncated: boolean;
  durationMs: number;
  timedOut: boolean;
  killed: boolean;
  usedSudo: boolean;
  /** Set when a sudo prompt could not be answered. */
  sudoError: string | null;
}

/** Keeps the first and last part of a long stream. */
class HeadTail {
  private head = '';
  private tail = '';
  private dropped = 0;
  private readonly max: number;
  constructor(max: number) {
    this.max = max;
  }
  push(s: string) {
    const headMax = Math.floor(this.max * 0.3);
    if (this.head.length < headMax) {
      const take = s.slice(0, headMax - this.head.length);
      this.head += take;
      s = s.slice(take.length);
    }
    if (!s) return;
    this.tail += s;
    const tailMax = this.max - headMax;
    if (this.tail.length > tailMax) {
      this.dropped += this.tail.length - tailMax;
      this.tail = this.tail.slice(this.tail.length - tailMax);
    }
  }
  get truncated() {
    return this.dropped > 0;
  }
  toString() {
    return this.dropped > 0 ? `${this.head}\n…[省略 ${this.dropped} 字符]…\n${this.tail}` : this.head + this.tail;
  }
}

/**
 * Scans stderr text for internal markers, which may be split across chunks.
 * Text that might be the beginning of a marker is held back until it can be decided.
 */
class MarkerScanner {
  private carry = '';
  private readonly markers: string[];
  private readonly onMarker: (marker: string, after: string) => number;
  constructor(markers: string[], onMarker: (marker: string, after: string) => number) {
    this.markers = markers;
    this.onMarker = onMarker;
  }
  /** Returns text with markers removed. onMarker gets the text following the marker and returns how many chars it consumed. */
  feed(text: string): string {
    let buf = this.carry + text;
    this.carry = '';
    let out = '';
    for (;;) {
      let best = -1;
      let which = '';
      for (const m of this.markers) {
        const i = buf.indexOf(m);
        if (i !== -1 && (best === -1 || i < best)) {
          best = i;
          which = m;
        }
      }
      if (best === -1) break;
      out += buf.slice(0, best);
      const rest = buf.slice(best + which.length);
      const consumed = this.onMarker(which, rest);
      if (consumed < 0) {
        // Marker needs more data (e.g. PID line not finished yet).
        this.carry = buf.slice(best);
        return out;
      }
      buf = rest.slice(consumed);
    }
    // Hold back a suffix that could start a marker.
    let hold = 0;
    for (const m of this.markers) {
      for (let k = Math.min(m.length - 1, buf.length); k > hold; k--) {
        if (m.startsWith(buf.slice(buf.length - k))) {
          hold = k;
          break;
        }
      }
    }
    this.carry = buf.slice(buf.length - hold);
    return out + buf.slice(0, buf.length - hold);
  }
  flush(): string {
    const c = this.carry;
    this.carry = '';
    return c;
  }
}

function openExec(client: Client, script: string, onOpen?: (stream: ClientChannel) => void): Promise<ClientChannel> {
  return new Promise((resolve, reject) => {
    client.exec(script, (err, stream) => {
      if (err) return reject(err);
      onOpen?.(stream);
      resolve(stream);
    });
  });
}

async function killRemoteGroup(client: Client, pid: number) {
  // sshd runs each session in its own session/process group, so the shell PID is the group id.
  const cmd = `kill -TERM -- -${pid} 2>/dev/null; sleep 2; kill -KILL -- -${pid} 2>/dev/null; true`;
  try {
    const ch = await openExec(client, cmd);
    ch.on('data', () => {}).stderr.on('data', () => {});
    ch.end();
    await new Promise<void>((r) => {
      ch.on('close', () => r());
      setTimeout(r, 5000);
    });
  } catch {
    // connection may already be gone
  }
}

function buildScript(command: string, opts: { cwd?: string | null; env?: Record<string, string> }, pidMarker: string, sudoMarker: string | null) {
  const lines: string[] = [];
  lines.push(`echo "${pidMarker}$$" >&2`);
  if (sudoMarker) lines.push(`sudo() { command sudo -S -p ${shQuote(sudoMarker)} "$@"; }`);
  for (const [k, v] of Object.entries(opts.env ?? {})) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(k)) throw new Error(`非法环境变量名: ${k}`);
    lines.push(`export ${k}=${shQuote(v)}`);
  }
  if (opts.cwd) lines.push(`cd -- ${shQuote(opts.cwd)} || exit 1`);
  lines.push(command);
  return lines.join('\n');
}

/** Run a command on an already-borrowed client. */
export async function execOnClient(client: Client, command: string, opts: ExecOptions): Promise<ExecResult> {
  const started = Date.now();
  const token = randomToken(9).replace(/[^A-Za-z0-9]/g, 'x');
  const pidMarker = `__MCP_PID_${token}__`;
  const needSudo = usesSudo(command);
  const sudoMarker = needSudo ? `__MCP_SUDO_${token}__` : null;
  const script = buildScript(command, opts, pidMarker, sudoMarker);

  const stdout = new HeadTail(opts.maxChars);
  const stderr = new HeadTail(opts.maxChars);
  let stdoutBytes = 0;
  let stderrBytes = 0;
  let remotePid: number | null = null;
  let exitCode: number | null = null;
  let exitSignal: string | null = null;
  let timedOut = false;
  let killed = false;
  let sudoPrompts = 0;
  let rejections = 0;
  let stderrSincePrompt = '';
  let sudoError: string | null = null;
  let usedSudo = false;
  let finished = false;
  // ssh2 can deliver exit status and close in the same read as exec's reply.
  // Install those listeners inside its callback, before resuming the await.
  let markClosed!: () => void;
  const closed = new Promise<void>((resolve) => { markClosed = resolve; });
  const stream = await openExec(client, script, (channel) => {
    channel.on('exit', (code: number | null, signal?: string) => {
      exitCode = code ?? null;
      exitSignal = signal ?? null;
    });
    channel.once('close', markClosed);
  });

  // Timeout is paused while waiting for a human to type the sudo password.
  let remaining = opts.timeoutMs;
  let timerStart = Date.now();
  let timer: NodeJS.Timeout | null = null;
  const armTimer = () => {
    timerStart = Date.now();
    timer = setTimeout(() => {
      timedOut = true;
      void terminate();
    }, remaining);
  };
  const pauseTimer = () => {
    if (timer) {
      clearTimeout(timer);
      timer = null;
      remaining = Math.max(1000, remaining - (Date.now() - timerStart));
    }
  };

  const terminate = async () => {
    if (finished) return;
    try {
      stream.signal('KILL');
    } catch {
      /* not supported by every sshd */
    }
    if (remotePid) await killRemoteGroup(client, remotePid);
    stream.close();
  };

  const onAbort = () => {
    killed = true;
    void terminate();
  };
  opts.signal?.addEventListener('abort', onAbort, { once: true });

  const handleSudoPrompt = async () => {
    usedSudo = true;
    sudoPrompts += 1;
    const rejected = SUDO_REJECTED.test(stderrSincePrompt);
    stderrSincePrompt = '';
    rejections = rejected ? rejections + 1 : 0;
    if (!opts.sudo || rejections >= 3) {
      sudoError = opts.sudo ? 'sudo 密码连续 3 次错误' : '该操作未提供 sudo 密码来源';
      void terminate();
      return;
    }
    pauseTimer();
    opts.onState?.('waiting_sudo');
    let password: string | null = null;
    try {
      password = await opts.sudo({ rejected, prompt: sudoPrompts });
    } catch (err) {
      sudoError = (err as Error).message;
    }
    if (finished) return;
    opts.onState?.('running');
    if (password === null) {
      sudoError ??= 'sudo 密码输入被取消或超时';
      void terminate();
      return;
    }
    stream.write(password + '\n');
    armTimer();
  };

  // sudo-rs decorates custom prompts as "[sudo: <prompt>] Password: "; strip the whole thing.
  const sudoMarkers = sudoMarker ? [`[sudo: ${sudoMarker}] Password: `, sudoMarker] : [];
  const scanner = new MarkerScanner([pidMarker, ...sudoMarkers], (marker, after) => {
    if (marker === pidMarker) {
      const nl = after.indexOf('\n');
      if (nl === -1) return -1;
      remotePid = Number.parseInt(after.slice(0, nl), 10) || null;
      return nl + 1;
    }
    // Deferred so that stderr text preceding the prompt (e.g. "Sorry, try again.") is recorded first.
    queueMicrotask(() => void handleSudoPrompt());
    return 0;
  });

  const outDecoder = new StringDecoder('utf8');
  const errDecoder = new StringDecoder('utf8');
  const emitOut = (text: string) => {
    if (!text) return;
    stdout.push(text);
    opts.onStdout?.(text);
  };
  const emitErr = (text: string) => {
    if (!text) return;
    stderr.push(text);
    if (needSudo) stderrSincePrompt = (stderrSincePrompt + text).slice(-500);
    opts.onStderr?.(text);
  };

  stream.on('data', (chunk: Buffer) => {
    stdoutBytes += chunk.length;
    emitOut(outDecoder.write(chunk));
  });
  stream.stderr.on('data', (chunk: Buffer) => {
    stderrBytes += chunk.length;
    emitErr(scanner.feed(errDecoder.write(chunk)));
  });

  // Commands without sudo get EOF on stdin right away so that stdin readers don't hang.
  if (!needSudo) stream.end();
  armTimer();

  await closed;
  finished = true;
  pauseTimer();
  opts.signal?.removeEventListener('abort', onAbort);
  emitOut(outDecoder.end());
  emitErr(scanner.feed(errDecoder.end()) + scanner.flush());

  return {
    exitCode,
    signal: exitSignal,
    stdout: stdout.toString(),
    stderr: stderr.toString(),
    stdoutBytes,
    stderrBytes,
    truncated: stdout.truncated || stderr.truncated,
    durationMs: Date.now() - started,
    timedOut,
    killed,
    usedSudo,
    sudoError,
  };
}

export function execCommand(server: ServerRecord, command: string, opts: ExecOptions): Promise<ExecResult> {
  return sshPool.use(server, (client) => execOnClient(client, command, opts));
}
