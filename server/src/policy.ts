import defaults from './contracts/policy.json' with { type: 'json' };
import path from 'node:path';
import { getSetting, setSetting } from './db.ts';
import type { ServerRecord } from './repo/servers.ts';

export interface CommandRule {
  pattern: string;
  description: string;
}

export interface Policy {
  /** Regex rules (case-insensitive). A match blocks the command. */
  commandBlacklist: CommandRule[];
  /** Absolute path prefixes the file tools must not touch (applies to all servers). */
  blockedPaths: string[];
}

export const DEFAULT_POLICY: Policy = defaults;

export function validatePatterns(patterns: Iterable<string>) {
  for (const pattern of patterns) new RegExp(pattern, 'i');
}

validatePatterns(DEFAULT_POLICY.commandBlacklist.map((rule) => rule.pattern));

const KEY = 'policy';

export function getPolicy(): Policy {
  return getSetting<Policy>(KEY, DEFAULT_POLICY);
}

export function setPolicy(policy: Policy) {
  validatePatterns(policy.commandBlacklist.map((rule) => rule.pattern));
  setSetting(KEY, policy);
}

export class PolicyError extends Error {}

export function checkCommand(server: ServerRecord, command: string) {
  for (const rule of getPolicy().commandBlacklist) {
    let re: RegExp;
    try {
      re = new RegExp(rule.pattern, 'i');
    } catch {
      continue;
    }
    if (re.test(command)) throw new PolicyError(`命令被策略拦截：${rule.description}（规则 /${rule.pattern}/）`);
  }
  if (!server.enabled) throw new PolicyError(`服务器 ${server.name} 已停用`);
}

/** Resolves a remote path to a normalized absolute POSIX path. */
export function normalizeRemotePath(p: string, cwd?: string | null): string {
  if (!p) throw new PolicyError('路径不能为空');
  if (p.includes('\0')) throw new PolicyError('路径包含非法字符');
  const base = cwd && cwd.startsWith('/') ? cwd : '/';
  return path.posix.resolve(base, p);
}

function isUnder(target: string, prefix: string): boolean {
  const pre = prefix.replace(/\/+$/, '') || '/';
  return pre === '/' || target === pre || target.startsWith(pre + '/');
}

export function checkPath(server: ServerRecord, absPath: string, op: 'read' | 'write') {
  if (!server.enabled) throw new PolicyError(`服务器 ${server.name} 已停用`);
  if (op === 'write' && server.readonly) throw new PolicyError(`服务器 ${server.name} 为只读模式，禁止写操作`);
  const blocked = [...getPolicy().blockedPaths, ...server.blockedPaths];
  for (const prefix of blocked) {
    if (prefix && isUnder(absPath, prefix)) throw new PolicyError(`路径 ${absPath} 被策略禁止访问（${prefix}）`);
  }
}
