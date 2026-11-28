import path from 'node:path';
import fs from 'node:fs';
import { randomBytes } from 'node:crypto';

function env(name: string, fallback?: string): string | undefined {
  const v = process.env[name];
  return v === undefined || v === '' ? fallback : v;
}

function intEnv(name: string, fallback: number): number {
  const v = env(name);
  if (v === undefined) return fallback;
  const n = Number.parseInt(v, 10);
  if (!Number.isFinite(n)) throw new Error(`Invalid integer for ${name}: ${v}`);
  return n;
}

function boolEnv(name: string, fallback: boolean): boolean {
  const v = env(name);
  if (v === undefined) return fallback;
  return ['1', 'true', 'yes', 'on'].includes(v.toLowerCase());
}

const rootDir = path.resolve(import.meta.dirname, '..', '..');
const dataDir = path.resolve(rootDir, env('DATA_DIR', 'data')!);
fs.mkdirSync(dataDir, { recursive: true, mode: 0o700 });

/**
 * Master key for encrypting stored credentials (32 bytes, base64).
 * If MASTER_KEY is not set, a key file is generated in DATA_DIR on first run.
 * Losing the key makes stored credentials unrecoverable.
 */
function loadMasterKey(): Buffer {
  const fromEnv = env('MASTER_KEY');
  if (fromEnv) {
    const key = Buffer.from(fromEnv, 'base64');
    if (key.length !== 32) throw new Error('MASTER_KEY must be 32 bytes encoded as base64');
    return key;
  }
  const keyFile = path.join(dataDir, 'master.key');
  if (fs.existsSync(keyFile)) {
    return Buffer.from(fs.readFileSync(keyFile, 'utf8').trim(), 'base64');
  }
  const key = randomBytes(32);
  fs.writeFileSync(keyFile, key.toString('base64'), { mode: 0o600 });
  console.warn(`[config] MASTER_KEY not set; generated ${keyFile}. Back it up, or set MASTER_KEY in production.`);
  return key;
}

const tlsEnabled = boolEnv('TLS_ENABLED', false);
const host = env('HOST', '0.0.0.0')!;
const port = intEnv('PORT', 8787);

export const config = {
  rootDir,
  dataDir,
  dbFile: path.join(dataDir, 'mcp-shell.db'),
  webDist: path.join(rootDir, 'web', 'dist'),

  host,
  port,
  /** Reserved switch for HTTPS. When true, TLS_CERT and TLS_KEY must point to PEM files. */
  tls: {
    enabled: tlsEnabled,
    certFile: env('TLS_CERT'),
    keyFile: env('TLS_KEY'),
  },
  /** Set when running behind a reverse proxy (nginx/caddy) that terminates TLS. */
  trustProxy: boolEnv('TRUST_PROXY', false),
  /** Externally reachable base URL, used for links such as the sudo password page. */
  publicUrl: (env('PUBLIC_URL') ?? `${tlsEnabled ? 'https' : 'http'}://localhost:${port}`).replace(/\/$/, ''),

  masterKey: loadMasterKey(),
  admin: {
    username: env('ADMIN_USERNAME', 'admin')!,
    /** Only used to seed the admin account on first start. */
    initialPassword: env('ADMIN_PASSWORD'),
    sessionTtlMs: intEnv('SESSION_TTL_HOURS', 12) * 3600_000,
  },

  exec: {
    defaultTimeoutMs: intEnv('EXEC_DEFAULT_TIMEOUT_MS', 60_000),
    maxTimeoutMs: intEnv('EXEC_MAX_TIMEOUT_MS', 10 * 60_000),
    /** Max bytes of stdout / stderr each returned to the AI client. */
    maxOutputBytes: intEnv('EXEC_MAX_OUTPUT_BYTES', 64 * 1024),
    perServerConcurrency: intEnv('EXEC_PER_SERVER_CONCURRENCY', 6),
  },
  tasks: {
    maxRuntimeMs: intEnv('TASK_MAX_RUNTIME_MS', 6 * 3600_000),
    bufferBytes: intEnv('TASK_BUFFER_BYTES', 1024 * 1024),
    retainMs: intEnv('TASK_RETAIN_MS', 2 * 3600_000),
    maxRunning: intEnv('TASK_MAX_RUNNING', 50),
  },
  files: {
    maxReadBytes: intEnv('FILE_MAX_READ_BYTES', 2 * 1024 * 1024),
    maxWriteBytes: intEnv('FILE_MAX_WRITE_BYTES', 5 * 1024 * 1024),
  },
  sudo: {
    promptTimeoutMs: intEnv('SUDO_PROMPT_TIMEOUT_MS', 5 * 60_000),
  },
  ssh: {
    readyTimeoutMs: intEnv('SSH_READY_TIMEOUT_MS', 15_000),
    idleCloseMs: intEnv('SSH_IDLE_CLOSE_MS', 5 * 60_000),
    keepaliveIntervalMs: intEnv('SSH_KEEPALIVE_MS', 15_000),
  },
  audit: {
    summaryChars: intEnv('AUDIT_SUMMARY_CHARS', 300),
    retainDays: intEnv('AUDIT_RETAIN_DAYS', 180),
  },
};

export type Config = typeof config;
