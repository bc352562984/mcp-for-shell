import type { FastifyReply, FastifyRequest } from 'fastify';
import { config } from '../config.ts';
import { getSetting, setSetting } from '../db.ts';
import { hashPassword, randomToken, safeEqual, verifyPassword } from '../crypto.ts';

/** Single admin account. Password hash stored in settings. */
const ADMIN_KEY = 'admin';
interface AdminRecord {
  username: string;
  passwordHash: string;
}

export function ensureAdmin(): { created: boolean; password?: string } {
  const existing = getSetting<AdminRecord | null>(ADMIN_KEY, null);
  if (existing) return { created: false };
  const password = config.admin.initialPassword ?? randomToken(12);
  setSetting(ADMIN_KEY, { username: config.admin.username, passwordHash: hashPassword(password) });
  return { created: true, password: config.admin.initialPassword ? undefined : password };
}

export function checkAdmin(username: string, password: string): boolean {
  const admin = getSetting<AdminRecord | null>(ADMIN_KEY, null);
  if (!admin) return false;
  const nameOk = safeEqual(username, admin.username);
  const pwOk = verifyPassword(password, admin.passwordHash);
  return nameOk && pwOk;
}

export function changeAdminPassword(current: string, next: string): boolean {
  const admin = getSetting<AdminRecord | null>(ADMIN_KEY, null);
  if (!admin || !verifyPassword(current, admin.passwordHash)) return false;
  setSetting(ADMIN_KEY, { ...admin, passwordHash: hashPassword(next) });
  sessions.clear();
  return true;
}

export function adminUsername(): string {
  return getSetting<AdminRecord | null>(ADMIN_KEY, null)?.username ?? config.admin.username;
}

// In-memory sessions: a restart logs the admin out, which is acceptable for a single user.
const sessions = new Map<string, { expiresAt: number }>();
export const SESSION_COOKIE = 'mcps_sid';

export function createSession(): string {
  const id = randomToken(32);
  sessions.set(id, { expiresAt: Date.now() + config.admin.sessionTtlMs });
  return id;
}

export function destroySession(id: string | undefined) {
  if (id) sessions.delete(id);
}

function validSession(id: string | undefined): boolean {
  if (!id) return false;
  const s = sessions.get(id);
  if (!s) return false;
  if (s.expiresAt < Date.now()) {
    sessions.delete(id);
    return false;
  }
  return true;
}

export async function requireAdmin(req: FastifyRequest, reply: FastifyReply) {
  if (!validSession(req.cookies[SESSION_COOKIE])) {
    return reply.code(401).send({ error: '未登录' });
  }
}

/** Basic brute-force protection for the login endpoint, per IP. */
const attempts = new Map<string, { count: number; resetAt: number }>();
export function loginAllowed(ip: string): boolean {
  const a = attempts.get(ip);
  if (!a || a.resetAt < Date.now()) return true;
  return a.count < 10;
}
export function recordLoginFailure(ip: string) {
  const a = attempts.get(ip);
  if (!a || a.resetAt < Date.now()) attempts.set(ip, { count: 1, resetAt: Date.now() + 15 * 60_000 });
  else a.count += 1;
}
export function clearLoginFailures(ip: string) {
  attempts.delete(ip);
}

export const cookieOptions = () => ({
  httpOnly: true,
  sameSite: 'strict' as const,
  secure: config.tls.enabled || config.publicUrl.startsWith('https://'),
  path: '/',
  maxAge: Math.floor(config.admin.sessionTtlMs / 1000),
});
