import { randomUUID } from 'node:crypto';
import type { FastifyInstance, FastifyReply, FastifyRequest } from 'fastify';
import type { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js';
import { StreamableHTTPServerTransport } from '@modelcontextprotocol/sdk/server/streamableHttp.js';
import { isInitializeRequest } from '@modelcontextprotocol/sdk/types.js';
import { tokensRepo, type ApiToken } from '../repo/tokens.ts';
import { createMcpServer } from '../mcp/tools.ts';

interface Session {
  transport: StreamableHTTPServerTransport;
  mcp: McpServer;
  tokenId: number;
  scopes: string;
  lastSeen: number;
}

const sessions = new Map<string, Session>();
const SESSION_IDLE_MS = 60 * 60_000;

setInterval(() => {
  const cutoff = Date.now() - SESSION_IDLE_MS;
  for (const [id, s] of sessions) {
    if (s.lastSeen < cutoff) {
      sessions.delete(id);
      void s.transport.close();
    }
  }
}, 5 * 60_000).unref();

const BEARER = /^Bearer\s+(\S+)/i;

function bearer(req: FastifyRequest): string | null {
  const h = req.headers.authorization;
  const m = h && BEARER.exec(h);
  return m ? m[1]!.trim() : null;
}

/**
 * Explains *why* authentication failed. Clients that copy the token straight into the header
 * (config-sync tools, hand-edited JSON) get a 401 that reads like a bad token; naming the missing
 * "Bearer " prefix turns that into something actionable.
 */
function authFailureMessage(req: FastifyRequest): string {
  const h = req.headers.authorization;
  if (!h) return '缺少 Authorization 头。正确写法：Authorization: Bearer <API 令牌>';
  if (!BEARER.test(h)) return `Authorization 头缺少 "Bearer " 前缀。正确写法：Authorization: Bearer <API 令牌>`;
  return 'API 令牌无效或已被吊销';
}

function rpcError(reply: FastifyReply, status: number, message: string) {
  return reply.code(status).send({ jsonrpc: '2.0', error: { code: -32000, message }, id: null });
}

export function mcpSessionCount() {
  return sessions.size;
}

/** Drop sessions of a revoked token. */
export function closeTokenSessions(tokenId: number) {
  for (const [id, s] of sessions) {
    if (s.tokenId === tokenId) {
      sessions.delete(id);
      void s.transport.close();
    }
  }
}

export function registerMcpRoute(app: FastifyInstance, mode: 'standalone' | 'private-worker' = 'standalone') {
  const authenticate = (req: FastifyRequest): ApiToken | null => {
    if (mode === 'private-worker') {
      // The worker's onRequest hook authenticates the Go process before this
      // handler runs. Re-read current scopes and revocation without touching
      // last_used_at a second time.
      const id = req.headers['x-mcp-token-id'];
      if (typeof id !== 'string' || !/^[1-9][0-9]*$/.test(id) || !Number.isSafeInteger(Number(id))) return null;
      const token = tokensRepo.get(Number(id));
      return token && !token.revoked ? token : null;
    }
    const t = bearer(req);
    return t ? (tokensRepo.verify(t) ?? null) : null;
  };

  const handle = async (req: FastifyRequest, reply: FastifyReply) => {
    const token = authenticate(req);
    if (!token) {
      reply.header('WWW-Authenticate', 'Bearer realm="mcp-for-shell"');
      return rpcError(reply, 401, mode === 'private-worker' ? 'API 令牌无效或已被吊销' : authFailureMessage(req));
    }
    const sessionId = req.headers['mcp-session-id'] as string | undefined;
    let session = sessionId ? sessions.get(sessionId) : undefined;

    if (sessionId && !session) return rpcError(reply, 404, '会话不存在或已过期，请重新初始化');
    if (session && session.tokenId !== token.id) return rpcError(reply, 403, '会话与令牌不匹配');
    const scopes = JSON.stringify([token.serverScope, token.toolScope]);
    if (session && session.scopes !== scopes) {
      closeTokenSessions(token.id);
      return rpcError(reply, 404, '令牌权限已变更，请重新初始化');
    }

    if (!session) {
      if (req.method !== 'POST' || !isInitializeRequest(req.body)) {
        return rpcError(reply, 400, '缺少 mcp-session-id，且不是 initialize 请求');
      }
      const mcp = createMcpServer(token);
      const transport: StreamableHTTPServerTransport = new StreamableHTTPServerTransport({
        sessionIdGenerator: () => randomUUID(),
        onsessioninitialized: (id) => {
          sessions.set(id, { transport, mcp, tokenId: token.id, scopes, lastSeen: Date.now() });
        },
      });
      transport.onclose = () => {
        if (transport.sessionId) sessions.delete(transport.sessionId);
      };
      await mcp.connect(transport);
      reply.hijack();
      await transport.handleRequest(req.raw, reply.raw, req.body);
      return;
    }

    session.lastSeen = Date.now();
    reply.hijack();
    await session.transport.handleRequest(req.raw, reply.raw, req.method === 'POST' ? req.body : undefined);
  };

  app.post('/mcp', handle);
  app.get('/mcp', handle);
  app.delete('/mcp', handle);
}
