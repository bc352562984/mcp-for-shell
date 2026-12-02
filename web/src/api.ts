import { ref } from 'vue';
import router from './router';

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export const currentUser = ref<string | null>(null);

export async function api<T = any>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data: any = null;
  const text = await res.text();
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = { error: text };
  }
  if (res.status === 401 && path !== '/api/auth/login') {
    currentUser.value = null;
    const target = router.currentRoute.value.fullPath;
    if (!target.startsWith('/login')) void router.push({ path: '/login', query: { redirect: target } });
  }
  if (!res.ok) throw new ApiError(res.status, data?.error ?? data?.message ?? `HTTP ${res.status}`);
  return data as T;
}

export interface Paginated<T> {
  rows: T[];
  total: number;
  page: number;
  pageSize: number;
}

export interface ServerEnvironment {
  id: number;
  name: string;
  description: string;
  serverCount: number;
  enabledCount: number;
  pendingFingerprintCount: number;
}

export interface Server {
  id: number;
  name: string;
  host: string;
  port: number;
  username: string;
  authType: 'password' | 'key';
  hasSecret: boolean;
  hasPassphrase: boolean;
  hasSudoPassword: boolean;
  hostFingerprint: string | null;
  environmentId: number | null;
  environment: string | null;
  tags: string[];
  description: string;
  defaultCwd: string | null;
  readonly: boolean;
  defaultSudo: boolean;
  blockedPaths: string[];
  enabled: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface Token {
  id: number;
  name: string;
  prefix: string;
  serverScope: string[] | null;
  serverScopeCount?: number | null;
  allServers?: boolean;
  /** null = all tools except explicit ones (manage_servers) */
  toolScope: string[] | null;
  revoked: boolean;
  createdAt: number;
  lastUsedAt: number | null;
}

export interface ToolCatalogEntry {
  key: string;
  label: string;
  group: string;
  tools: string[];
  explicit?: boolean;
  readOnly?: boolean;
}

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

export interface TaskView {
  id: string;
  serverName: string;
  command: string;
  cwd: string | null;
  state: string;
  exitCode: number | null;
  startedAt: number;
  finishedAt: number | null;
  batchId: string | null;
  error: string | null;
  sudoRequest: { id: string; url: string } | null;
  tokenName: string | null;
  outputChars: number;
}

export const fmtTime = (ts: number | null | undefined) => (ts ? new Date(ts).toLocaleString('zh-CN', { hour12: false }) : '-');
export const fmtDuration = (ms: number | null | undefined) => {
  if (ms === null || ms === undefined) return '-';
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  return `${Math.floor(ms / 60_000)}m${Math.round((ms % 60_000) / 1000)}s`;
};

export const statusType = (s: string): 'success' | 'error' | 'warning' | 'info' | 'default' =>
  s === 'ok' ? 'success' : s === 'blocked' ? 'warning' : s === 'running' || s === 'waiting_sudo' ? 'info' : s === 'skipped' ? 'default' : 'error';

export const statusLabel: Record<string, string> = {
  ok: '成功',
  error: '失败',
  blocked: '已拦截',
  timeout: '超时',
  killed: '已终止',
  interrupted: '中断',
  running: '运行中',
  waiting_sudo: '等待 sudo',
};
