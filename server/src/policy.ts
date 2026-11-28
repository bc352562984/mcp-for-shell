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

export const DEFAULT_POLICY: Policy = {
  commandBlacklist: [
    { pattern: String.raw`\brm\s+(-[a-z]*\s+)*-[a-z]*r[a-z]*f?[a-z]*\s+(-[a-z]+\s+)*(/|/\*|~|\$HOME)(\s|$)`, description: '递归删除根目录或家目录' },
    { pattern: String.raw`\bmkfs(\.\w+)?\b`, description: '格式化文件系统' },
    { pattern: String.raw`\bdd\b.*\bof=/dev/(sd|nvme|vd|xvd|hd|mmcblk)`, description: '直接写块设备' },
    { pattern: String.raw`>\s*/dev/(sd|nvme|vd|xvd|hd)[a-z0-9]*\b`, description: '重定向写块设备' },
    { pattern: String.raw`\b(shutdown|poweroff|halt|reboot)\b`, description: '关机或重启' },
    { pattern: String.raw`\binit\s+[06]\b`, description: '切换运行级别关机或重启' },
    { pattern: String.raw`:\(\)\s*\{\s*:\|:&\s*\};:`, description: 'fork 炸弹' },
    { pattern: String.raw`\bchmod\s+(-[a-z]+\s+)*[0-7]*777\s+/(\s|$)`, description: '修改根目录权限' },
    { pattern: String.raw`\b(passwd|chpasswd)\b`, description: '修改账户密码' },
  ],
  blockedPaths: ['/etc/shadow', '/etc/gshadow', '/etc/sudoers', '/etc/sudoers.d', '/root/.ssh', '/proc', '/sys', '/dev'],
};

const KEY = 'policy';

export function getPolicy(): Policy {
  return getSetting<Policy>(KEY, DEFAULT_POLICY);
}

export function setPolicy(policy: Policy) {
  for (const rule of policy.commandBlacklist) new RegExp(rule.pattern, 'i'); // throws on invalid regex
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
