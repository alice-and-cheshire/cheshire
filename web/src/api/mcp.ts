import { api, type Client } from "./client";

// The hub's MCP server registry (docs/ui-api.md "Integrations", docs/mcp.md): the list with state and
// tools, save, delete, test. The hub does not return secrets (header and env values):
// instead of a value it sends {set: true}; an empty string when saving means "keep the old one".

export type McpTransport = "builtin" | "stdio" | "http";
export type McpOrigin = "builtin" | "env" | "store";
export type McpState = "disabled" | "connecting" | "ready" | "failing";
export type McpToolState = "active" | "not_listed" | "filtered" | "disabled" | "bad_name" | "collision" | "restart";

export interface McpToolStatus {
  name: string;
  exposed: string;
  description?: string;
  status: McpToolState;
  owner?: string;
  private?: boolean;
}

export interface McpSecret { set: boolean }

/** A registry record as the UI writes it (secret values are strings). */
export interface McpServerInput {
  id: string;
  title?: string;
  transport: McpTransport;
  builtin?: string;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  disable_sse?: boolean;
  enabled: boolean;
  tools?: string[];
  tool_prefix?: string;
  private_tools?: string[];
  send_turn_context?: boolean;
  share_person?: boolean;
  timeout_ms?: number;
  /** Arguments a tool gets when the model leaves them out: {tool: {argument: value}}. */
  arg_defaults?: McpArgDefaults;
}

export type McpArgDefaults = Record<string, Record<string, unknown>>;

/**
 * The text of the «arguments by default» field → the record's arg_defaults: a JSON object of
 * objects, empty text is none. An error is the reason in Russian, for the form.
 */
export function parseArgDefaults(text: string): { value?: McpArgDefaults; error?: string } {
  if (!text.trim()) return {};
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return { error: "не JSON" };
  }
  const isObject = (x: unknown): x is Record<string, unknown> => typeof x === "object" && x !== null && !Array.isArray(x);
  if (!isObject(v)) return { error: "нужен объект {инструмент: {аргумент: значение}}" };
  for (const [tool, args] of Object.entries(v)) {
    if (!isObject(args)) return { error: `${tool}: нужен объект {аргумент: значение}` };
    for (const [name, value] of Object.entries(args)) {
      if (value === null) return { error: `${tool}.${name}: null не бывает значением по умолчанию` };
    }
  }
  return Object.keys(v).length ? { value: v as McpArgDefaults } : {};
}

/** A registry record as the hub returns it. */
export interface McpServer extends Omit<McpServerInput, "env" | "headers"> {
  env?: Record<string, McpSecret>;
  headers?: Record<string, McpSecret>;
  origin: McpOrigin;
  /** Tools switched off in the UI (POST …/servers/tool). */
  disabled_tools?: string[];
  editable: boolean;
  enable_key?: string;
  shadowed?: boolean;
  state: McpState;
  error?: string;
  since?: string;
  listed_at?: string;
  tool_status: McpToolStatus[];
}

export interface McpServers {
  editable: boolean;
  servers: McpServer[];
  builtins: string[];
  active: string[];
  /** Tools are switched off one at a time (the hub has a store). */
  tool_switches?: boolean;
}

export interface McpTestResult {
  ok: boolean;
  error?: string;
  duration_ms: number;
  server?: string;
  tools: McpToolStatus[];
}

/** The MCP section on top of the shared client: the same timeout, cancellation and logout on 401. */
export class McpClient {
  constructor(private readonly c: Client) {}

  private post<T>(path: string, body: unknown, timeoutMs?: number): Promise<T> {
    return this.c.postJSON<T>(path, body, timeoutMs);
  }

  servers(signal?: AbortSignal) { return this.c.request<McpServers>("/ui/api/mcp/servers", {}, signal); }
  save(server: McpServerInput) { return this.post<McpServers>("/ui/api/mcp/servers/save", { server }); }
  remove(id: string) { return this.post<McpServers>("/ui/api/mcp/servers/delete", { id }); }
  /** Switch one tool of a server from any source (a built-in one too) on or off. */
  tool(id: string, tool: string, enabled: boolean) { return this.post<McpServers>("/ui/api/mcp/servers/tool", { id, tool, enabled }); }
  /** The test waits for the connection to the server (up to 30 s on the hub). */
  test(target: { server: McpServerInput } | { id: string }) { return this.post<McpTestResult>("/ui/api/mcp/servers/test", target, 35_000); }
}

// --- forms: "key: value" lines and lists ---------------------------------------------

/** "Authorization: Bearer x" per line → a map; sep is ":" for headers, "=" for env. */
export function parsePairs(text: string, sep: ":" | "="): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const i = line.indexOf(sep);
    const key = (i < 0 ? line : line.slice(0, i)).trim();
    if (!key) continue;
    out[key] = i < 0 ? "" : line.slice(i + 1).trim();
  }
  return Object.keys(out).length ? out : undefined;
}

/** A record's secrets for the form: keys without values ("keep the old one"). */
export function secretKeys(m: Record<string, McpSecret> | undefined, sep: ":" | "="): string {
  return Object.keys(m ?? {}).map((k) => `${k}${sep}`).join("\n");
}

/** A list separated by commas or by lines. */
export function parseList(text: string): string[] | undefined {
  const out = text.split(/[\n,]/).map((s) => s.trim()).filter(Boolean);
  return out.length ? out : undefined;
}

/** Where the server goes, as one line for the table. */
export function target(s: Pick<McpServer, "transport" | "builtin" | "command" | "args" | "url">): string {
  switch (s.transport) {
    case "builtin": return `встроенный: ${s.builtin ?? ""}`;
    case "stdio": return [s.command, ...(s.args ?? [])].filter(Boolean).join(" ");
    case "http": return s.url ?? "";
  }
}

/** How many of the server's tools the model has, and how many in total. */
export function toolCounts(s: Pick<McpServer, "tool_status">): { active: number; total: number } {
  return { active: s.tool_status.filter((t) => t.status === "active").length, total: s.tool_status.length };
}

/** A hub record → what the form sends back (secrets empty: "keep"). */
export function toInput(s: McpServer): McpServerInput {
  const blank = (m?: Record<string, McpSecret>) => (m ? Object.fromEntries(Object.keys(m).map((k) => [k, ""])) : undefined);
  return {
    id: s.id, title: s.title, transport: s.transport, builtin: s.builtin, command: s.command, args: s.args,
    env: blank(s.env), url: s.url, headers: blank(s.headers), disable_sse: s.disable_sse, enabled: s.enabled,
    tools: s.tools, tool_prefix: s.tool_prefix, private_tools: s.private_tools, send_turn_context: s.send_turn_context,
    share_person: s.share_person, timeout_ms: s.timeout_ms, arg_defaults: s.arg_defaults,
  };
}

export const STATE_LABEL: Record<McpState, string> = {
  ready: "работает", connecting: "подключается", failing: "не отвечает", disabled: "выключен",
};

export const TOOL_LABEL: Record<McpToolState, string> = {
  active: "у модели",
  not_listed: "не в списке",
  filtered: "скрыт хабом",
  disabled: "выключен здесь",
  bad_name: "имя не годится модели",
  collision: "имя занято",
  restart: "после перезапуска",
};

export const ORIGIN_LABEL: Record<McpOrigin, string> = { builtin: "встроенный", env: "окружение", store: "из UI" };

export const mcpApi = new McpClient(api);
