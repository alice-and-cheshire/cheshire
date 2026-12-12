import { describe, expect, it } from "vitest";
import type { McpServer } from "../api/mcp";
import type { ProvidersView } from "../api/providers";
import type { SettingKey } from "../api/types";
import { hubInfo, selfTest, spotify, spotifyStream } from "./factories";
import { homeAssistantRow, integrationRows, mcpRow, spotifyRow, toolsText } from "../lib/integrations";
import { providerRows } from "../lib/providerRows";
import { groupSummary, settingsGroups } from "../lib/settingsGroups";

const key = (k: Partial<SettingKey> & { name: string }): SettingKey => ({
  group: "homeassistant", type: "string", doc: "", secret: false, bootstrap: false, set: false, source: "default", readonly: false, ...k,
});
const haKeys = [key({ name: "HASS_URL", set: true, source: "store" }), key({ name: "HASS_TOKEN", secret: true, set: true, source: "store" }),
  key({ name: "MQTT_BROKER", set: true, source: "env", readonly: true })];

const server = (s: Partial<McpServer> & { id: string }): McpServer => ({
  transport: "builtin", builtin: s.id, enabled: true, origin: "builtin", editable: false, state: "ready", tool_status: [], ...s,
});
const tools = (active: number, other = 0) => [
  ...Array.from({ length: active }, (_, i) => ({ name: `t${i}`, exposed: `t${i}`, status: "active" as const })),
  ...Array.from({ length: other }, (_, i) => ({ name: `o${i}`, exposed: `o${i}`, status: "disabled" as const })),
];

describe("Home Assistant", () => {
  it("entities and MQTT in one line", () => {
    const r = homeAssistantRow(hubInfo({ ha_connected: true, mqtt_connected: true, inventory_entities: 83, inventory_at: "2026-12-06T10:00:00Z" }), haKeys, server({ id: "home-assistant" }));
    expect(r).toMatchObject({ status: "ok", summary: "83 сущности · MQTT подключён", href: "#/integrations/home-assistant" });
  });
  it("no address and token means not configured; MQTT without a broker is «без MQTT»", () => {
    expect(homeAssistantRow(undefined, [key({ name: "HASS_URL" })])).toMatchObject({ status: "unset", summary: "нужны адрес и токен" });
    const r = homeAssistantRow(hubInfo({ ha_connected: true, inventory_entities: 1, inventory_at: "2026-12-06T10:00:00Z" }), haKeys.slice(0, 2));
    expect(r.summary).toBe("1 сущность · без MQTT");
  });
  it("an MCP server not answering or HA silent for long is an error with the reason", () => {
    const failing = homeAssistantRow(hubInfo({ ha_connected: true }), haKeys, server({ id: "home-assistant", state: "failing", error: "401" }));
    expect(failing).toMatchObject({ status: "error", detail: "MCP-сервер: 401" });
    expect(homeAssistantRow(hubInfo({ ha_connected: false, mqtt_connected: false }), haKeys).status).toBe("error");
    expect(homeAssistantRow(hubInfo({ ha_connected: false, mqtt_connected: false }), haKeys).summary).toBe("MQTT не подключён");
  });
});

describe("Spotify", () => {
  it("keys → linking → speakers", () => {
    expect(spotifyRow(undefined)).toMatchObject({ status: "unset", summary: "нужны ключи приложения Spotify" });
    expect(spotifyRow(spotify({ configured: true }))).toMatchObject({ status: "unset", summary: "аккаунт не привязан" });
    const r = spotifyRow(spotify({ configured: true, linked: true, streams: [
      spotifyStream({ device_id: "a", running: true, playing: "x" }), spotifyStream({ device_id: "b" }), spotifyStream({ device_id: "c", running: true }),
    ] }));
    expect(r).toMatchObject({ status: "ok", summary: "аккаунт привязан · 3 колонки в Connect · играет на 1" });
  });
  it("several accounts: personal chains are not counted as speakers, but they play", () => {
    const r = spotifyRow(spotify({ configured: true, linked: true, accounts: 3, streams: [
      spotifyStream({ device_id: "a", running: true }), spotifyStream({ device_id: "a", personal: true, running: true, playing: "y", device: "Cheshire · Тася" }),
    ] }));
    expect(r.summary).toBe("3 аккаунта · 1 колонка в Connect · играет на 1");
  });
});

describe("MCP servers", () => {
  it("tools «N из M»", () => {
    expect(toolsText(8, 8)).toBe("8 из 8 инструментов");
    expect(toolsText(1, 1)).toBe("1 из 1 инструмента");
    expect(mcpRow(server({ id: "gh", title: "GitHub", origin: "store", tool_status: tools(7, 1) }))).toMatchObject({
      title: "GitHub", kind: "MCP · из UI", status: "ok", summary: "7 из 8 инструментов", href: "#/integrations/mcp/gh",
    });
  });
  it("error, off, not effective", () => {
    expect(mcpRow(server({ id: "f", state: "failing", error: "connection refused" }))).toMatchObject({ status: "error", summary: "connection refused" });
    expect(mcpRow(server({ id: "t", state: "disabled", enable_key: "CHESHIRE_MCP_CALC" })).status).toBe("off");
    expect(mcpRow(server({ id: "w", shadowed: true })).status).toBe("off");
    expect(mcpRow(server({ id: "c", state: "connecting" })).status).toBe("pending");
  });
  it("index: HA, Spotify and GitHub first, the HA MCP server inside HA, not as a separate row", () => {
    const rows = integrationRows({
      hub: hubInfo({ ha_connected: true }), spotify: spotify({ configured: true, linked: true }), keys: haKeys,
      servers: [server({ id: "home-assistant", transport: "http" }), server({ id: "weather" }), server({ id: "home-assistant", origin: "store", shadowed: true })],
    });
    expect(rows.map((r) => `${r.id}:${r.status}`)).toEqual(["home-assistant:ok", "spotify:ok", "github:unset", "weather:ok", "home-assistant:off"]);
  });
});

describe("providers", () => {
  const view: ProvidersView = {
    writable: true, restart_required: false,
    running: { llm: { provider: "anthropic", model: "claude-haiku-5-5" }, stt: { provider: "openai", missing: "STT_URL" }, tts: { provider: "stream", url: "ws://tts" } },
    settings: [
      { key: "TAVILY_API_KEY", kind: "search", type: "string", doc: "", secret: true, set: true, source: "env" },
      { key: "TAVILY_SEARCH_DEPTH", kind: "search", type: "string", doc: "", default: "fast", set: false },
      { key: "ALICE_MAX_SEARCHES", kind: "search", type: "int", doc: "", default: "3", value: "5", set: true, source: "store" },
    ],
  };
  it("the choice and state of each kind", () => {
    const rows = providerRows(view, selfTest({ at: "2026-12-05T00:00:00Z", llm_ok: true, tts_ok: false }));
    expect(rows.map((r) => [r.kind, r.choice, r.status])).toEqual([
      ["llm", "anthropic · claude-haiku-5-5", "ok"],
      ["stt", "не задано: STT_URL", "unset"],
      ["tts", "stream · ws://tts", "error"],
      ["search", "Tavily · глубина fast · до 5 за ход", "ok"],
    ]);
    expect(rows[0]!.href).toBe("#/providers/llm");
  });
  it("search is off without a key", () => {
    const off = { ...view, settings: [{ ...view.settings[0]!, set: false }] };
    expect(providerRows(off)[3]).toMatchObject({ status: "off", choice: "без ключа Tavily" });
  });
});

describe("settings groups", () => {
  it("catalog order, «Станции» always, an unknown group at the end", () => {
    const g = settingsGroups([key({ name: "X", group: "zzz" }), key({ name: "A", group: "voice" }), key({ name: "B", group: "home", source: "store", set: true })]);
    expect(g.map((x) => x.id)).toEqual(["home", "stations", "voice", "zzz"]);
    expect(g[0]!.href).toBe("#/settings/home");
  });
  it("summary: how many, stored here, from the environment", () => {
    const [home] = settingsGroups([
      key({ name: "A", group: "home", source: "store", set: true }), key({ name: "B", group: "home", source: "store", set: true }),
      key({ name: "C", group: "home", source: "env", set: true }), key({ name: "D", group: "home" }), key({ name: "E", group: "home" }),
    ]);
    expect(groupSummary(home!)).toBe("5 настроек · 2 сохранены здесь · 1 из окружения");
  });
});
