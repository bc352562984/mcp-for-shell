// Loaded first by the standalone Node entrypoint. The private worker shares
// the Go parent's data directory and the parent holds this lock on its behalf.
import fs from 'node:fs';
import path from 'node:path';
import { DatabaseSync } from 'node:sqlite';

const dir = path.resolve(import.meta.dirname, '../..', process.env.DATA_DIR || 'data');
fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
const guard = new DatabaseSync(path.join(dir, '.mcp-shell-instance.sqlite'));
try {
  guard.exec('PRAGMA busy_timeout=0; BEGIN EXCLUSIVE');
} catch (error) {
  guard.close();
  const code = (error as { errcode?: number }).errcode;
  if (typeof code === 'number' && [5, 6].includes(code & 255)) {
    throw new Error(`another mcp-for-shell process is using this data directory: ${dir}`);
  }
  throw error;
}

// SQLite drops the OS lock on close or process death. Never unlink the file.
process.once('exit', () => guard.close());
