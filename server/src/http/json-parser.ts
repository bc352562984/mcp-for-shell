import type { FastifyInstance } from 'fastify';

export function registerJsonParser(app: FastifyInstance) {
  // The MCP client sends content-type on DELETE (session close) with no body; treat it as undefined
  // instead of letting Fastify reject it with "Body cannot be empty".
  app.addContentTypeParser('application/json', { parseAs: 'string' }, (_req, body, done) => {
    const text = typeof body === 'string' ? body.trim() : '';
    if (!text) return done(null, undefined);
    try {
      done(null, JSON.parse(text));
    } catch (err) {
      done(err as Error, undefined);
    }
  });
}
