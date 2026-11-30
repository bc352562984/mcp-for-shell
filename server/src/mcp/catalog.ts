import catalog from '../contracts/tools.json' with { type: 'json' };

/**
 * Tools a token can be granted. `key` is what is stored in api_tokens.tool_scope.
 * Most keys are a single tool name; "manage_servers" is a group switch for add/update/delete_server.
 *
 * Semantics of tool_scope:
 *   null  -> every tool except the ones marked `explicit` (those must always be granted by name)
 *   array -> only the listed keys (list_servers is always available)
 */
export interface ToolCatalogEntry {
  key: string;
  label: string;
  group: '基础' | '命令' | '文件' | '管理';
  /** Tools covered by this key. */
  tools: string[];
  /** Not included when tool_scope is null; must be granted explicitly. */
  explicit?: boolean;
  readOnly?: boolean;
}

export const TOOL_CATALOG = catalog as ToolCatalogEntry[];

/** Always registered regardless of tool_scope. */
export const ALWAYS_ALLOWED_TOOLS = ['list_servers'];

export const TOOL_KEYS = new Set(TOOL_CATALOG.map((e) => e.key));

/** Set of concrete tool names a token may use. */
export function allowedTools(toolScope: string[] | null): Set<string> {
  const allowed = new Set(ALWAYS_ALLOWED_TOOLS);
  for (const entry of TOOL_CATALOG) {
    const granted = toolScope === null ? !entry.explicit : toolScope.includes(entry.key);
    if (granted) for (const t of entry.tools) allowed.add(t);
  }
  return allowed;
}
