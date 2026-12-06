import type { McpSecret } from "../api/mcp";

// The HTTP server's headers and the stdio server's environment in the form: the values are secrets, the hub returns
// only "set". A row already set has the name and the actions «Заменить» / «Убрать»; a new one has a name and a
// value. In the request: keep means an empty value (the hub fills in the old one if the address or the command
// are the same), replace means the new value, remove means no key at all.

export type PairMode = "keep" | "replace" | "remove";

export interface PairRow {
  key: string;
  value: string;
  /** Came from the hub: the name does not change, the value is not shown. */
  existing: boolean;
  mode: PairMode;
}

export function pairRows(m: Record<string, McpSecret> | undefined): PairRow[] {
  return Object.keys(m ?? {}).sort().map((key) => ({ key, value: "", existing: true, mode: "keep" }));
}

export function emptyPair(): PairRow {
  return { key: "", value: "", existing: false, mode: "replace" };
}

export function pairsToMap(rows: PairRow[]): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const key = r.key.trim();
    if (!key || r.mode === "remove") continue;
    out[key] = r.existing && r.mode === "keep" ? "" : r.value;
  }
  return Object.keys(out).length ? out : undefined;
}
