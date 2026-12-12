import { ORIGIN_LABEL, target, toolCounts, type McpServer, type McpState } from "../api/mcp";
import type { Hub, SettingKey, Spotify } from "../api/types";
import { plural } from "./format";
import { HOME_ASSISTANT, integrationHref } from "./nav";
import { githubRow } from "./reports";

// The Integrations index: each integration as one row: what it is, what state it is in and
// the gist in two or three words. Computed from what the pages read anyway (the hub overview, the integration
// keys, the MCP registry); there is no separate request to the hub.

/** The state of an index row and of an integration page. */
export type Status = "ok" | "error" | "off" | "unset" | "pending";

export const STATUS_LABEL: Record<Status, string> = {
  ok: "работает", error: "ошибка", off: "выключен", unset: "не настроен", pending: "подключается",
};

export const STATUS_TONE: Record<Status, "ok" | "bad" | "muted" | "warn"> = {
  ok: "ok", error: "bad", off: "muted", unset: "warn", pending: "warn",
};

export interface IntegrationRow {
  id: string;
  href: string;
  title: string;
  kind: string;
  status: Status;
  summary: string;
  /** A hint for the state (the error text). */
  detail?: string;
}

const MCP_STATUS: Record<McpState, Status> = { ready: "ok", connecting: "pending", failing: "error", disabled: "off" };

/** The built-in record of the Home Assistant MCP server: part of the HA page, not a separate row. */
export function isHomeAssistantServer(s: Pick<McpServer, "id" | "origin">): boolean {
  return s.id === HOME_ASSISTANT && s.origin === "builtin";
}

const isSet = (keys: SettingKey[] | undefined, name: string) => Boolean(keys?.find((k) => k.name === name)?.set);

export function toolsText(active: number, total: number): string {
  return `${active} из ${total} ${plural(total, ["инструмента", "инструментов", "инструментов"])}`;
}

/**
 * Home Assistant: not configured without an address and a token; an error when the hub has not heard HA for long or its
 * MCP server does not answer. Keys not loaded (undefined): judge by the overview.
 */
export function homeAssistantRow(hub: Hub | undefined, keys: SettingKey[] | undefined, server?: McpServer): IntegrationRow {
  const row = { id: HOME_ASSISTANT, href: integrationHref.homeAssistant(), title: "Home Assistant", kind: "умный дом" };
  const configured = keys ? isSet(keys, "HASS_URL") && isSet(keys, "HASS_TOKEN") : Boolean(server || hub?.ha_connected);
  if (!configured) return { ...row, status: "unset", summary: "нужны адрес и токен" };
  const parts: string[] = [];
  // The entity count, once the HA inventory has been read (inventory_at): before that the hub sends 0.
  const n = hub?.inventory_entities ?? 0;
  if (hub?.inventory_at) parts.push(`${n} ${plural(n, ["сущность", "сущности", "сущностей"])}`);
  const mqttOn = keys ? isSet(keys, "MQTT_BROKER") : hub?.mqtt_connected !== undefined;
  parts.push(!mqttOn ? "без MQTT" : hub?.mqtt_connected ? "MQTT подключён" : "MQTT не подключён");
  let status: Status = "ok";
  let detail: string | undefined;
  if (server?.state === "failing") {
    status = "error";
    detail = server.error ? `MCP-сервер: ${server.error}` : "MCP-сервер не отвечает";
  } else if (hub && hub.ha_connected === false) {
    status = "error";
    detail = "хаб давно не получал данных от Home Assistant";
  } else if (server?.state === "connecting") status = "pending";
  return { ...row, status, summary: parts.join(" · "), detail };
}

/** Spotify: app keys → linked accounts → speakers in Connect (personal chains separately). */
export function spotifyRow(sp: Spotify | undefined): IntegrationRow {
  const row = { id: "spotify", href: integrationHref.spotify(), title: "Spotify", kind: "музыка" };
  if (!sp?.configured) return { ...row, status: "unset", summary: "нужны ключи приложения Spotify" };
  if (!sp.linked) return { ...row, status: "unset", summary: "аккаунт не привязан" };
  const all = sp.streams ?? [];
  const streams = all.filter((s) => !s.personal);
  const n = sp.accounts ?? 1;
  const parts = [n > 1 ? `${n} ${plural(n, ["аккаунт", "аккаунта", "аккаунтов"])}` : "аккаунт привязан",
    `${streams.length} ${plural(streams.length, ["колонка", "колонки", "колонок"])} в Connect`];
  const playing = all.filter((s) => s.running && s.playing).length;
  if (playing) parts.push(`играет на ${playing}`);
  return { ...row, status: "ok", summary: parts.join(" · ") };
}

/** An MCP server: the registry state; in short, the tools, an error or where it goes. */
export function mcpRow(s: McpServer): IntegrationRow {
  const { active, total } = toolCounts(s);
  const status: Status = s.shadowed ? "off" : MCP_STATUS[s.state];
  let summary: string;
  if (s.shadowed) summary = "не действует: id занят записью старшего места";
  else if (status === "ok") summary = total > 0 ? toolsText(active, total) : "инструментов нет";
  else if (status === "error") summary = s.error ? s.error.slice(0, 120) : "не отвечает";
  else if (status === "off" && s.enable_key) summary = "включается здесь или в настройках";
  else summary = target(s);
  return {
    id: s.id, href: integrationHref.mcp(s.id), title: s.title || s.id, kind: `MCP · ${ORIGIN_LABEL[s.origin]}`,
    status, summary, detail: s.error,
  };
}

/** Index rows: Home Assistant, Spotify, GitHub, then the MCP servers in registry order. */
export function integrationRows(args: {
  hub?: Hub; spotify?: Spotify; keys?: SettingKey[]; servers?: McpServer[];
}): IntegrationRow[] {
  const servers = args.servers ?? [];
  const ha = servers.find(isHomeAssistantServer);
  return [
    homeAssistantRow(args.hub, args.keys, ha),
    spotifyRow(args.spotify),
    githubRow(args.keys),
    ...servers.filter((s) => !isHomeAssistantServer(s)).map(mcpRow),
  ];
}
