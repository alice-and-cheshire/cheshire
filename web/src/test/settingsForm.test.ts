import { describe, expect, it } from "vitest";
import { Client, type Transport } from "../api/client";
import type { SettingKey } from "../api/types";
import {
  buildSave, buildSettingsSave, changeCount, hasSettingsChanges, initialForm, initialValues, savedMessage, secretAction, secretMode,
  settingsPageKeys, sourceText,
} from "../lib/settingsForm";
import { emptyPair, pairRows, pairsToMap } from "../lib/pairs";
import { settingHelp, settingLabel } from "../lib/settingText";
import hubCards from "../components/HubCards.tsx?raw";

const key = (k: Partial<SettingKey> & { name: string }): SettingKey => ({
  group: "homeassistant", type: "string", doc: "", secret: false, bootstrap: false, set: false, source: "default", readonly: false, ...k,
});

const keys: SettingKey[] = [
  key({ name: "HASS_URL", type: "url", set: true, source: "store", value: "http://ha.example.lan:8123" }),
  key({ name: "HASS_TOKEN", secret: true, set: true, source: "store" }),
  key({ name: "MQTT_BROKER", type: "url", set: true, source: "env", value: "tcp://mqtt.example.lan:1883", readonly: true, stored_too: true }),
  key({ name: "MQTT_PASSWORD", secret: true, set: true, source: "env", readonly: true }),
  key({ name: "MQTT_USERNAME" }),
];

describe("buildSettingsSave", () => {
  it("an untouched form gives nothing", () => {
    const form = initialValues(keys);
    expect(form).toEqual({ HASS_URL: "http://ha.example.lan:8123", HASS_TOKEN: "", MQTT_BROKER: "", MQTT_PASSWORD: "", MQTT_USERNAME: "" });
    expect(hasSettingsChanges(buildSettingsSave(keys, form, new Set()))).toBe(false);
  });
  it("changed values, a typed secret as is, an empty stored value is unset", () => {
    const b = buildSettingsSave(keys, { HASS_URL: "", HASS_TOKEN: " tok ", MQTT_USERNAME: " hub " }, new Set());
    expect(b).toEqual({ values: { HASS_TOKEN: " tok ", MQTT_USERNAME: "hub" }, unset: ["HASS_URL"] });
  });
  it("a secret is cleared only by the checkbox; environment keys are never sent", () => {
    const b = buildSettingsSave(keys, { ...initialValues(keys), MQTT_BROKER: "tcp://evil.example:1883", MQTT_PASSWORD: "x" },
      new Set(["HASS_TOKEN", "MQTT_PASSWORD"]));
    expect(b).toEqual({ values: {}, unset: ["HASS_TOKEN"] });
  });
});

describe("the Settings page", () => {
  it("without the provider and integration keys, the station registry stays", () => {
    const all = [
      key({ name: "WEATHER_CITY", group: "home" }),
      key({ name: "HASS_URL", managed_by: "integrations", readonly: true }),
      key({ name: "TAVILY_API_KEY", group: "llm", managed_by: "providers", readonly: true }),
      key({ name: "CHESHIRE_STATIONS", group: "stations", managed_by: "stations", readonly: true }),
    ];
    expect(settingsPageKeys(all).map((k) => k.name)).toEqual(["WEATHER_CITY", "CHESHIRE_STATIONS"]);
  });
});

describe("savedMessage", () => {
  const live = { "home-assistant": "MCP-сервер Home Assistant переподключён" };
  it("at once and after a restart", () => {
    expect(savedMessage({ applied: ["home-assistant"], restart_required: true }, live))
      .toBe("Сохранено; сразу: MCP-сервер Home Assistant переподключён; остальное — после перезапуска хаба");
    expect(savedMessage({ applied: [], restart_required: true }, live)).toBe("Сохранено; применится после перезапуска хаба");
    expect(savedMessage({ applied: [], restart_required: false }, live)).toBe("Сохранено");
  });
});

describe("Client: integration settings", () => {
  it("paths and POST JSON", async () => {
    const calls: { url: string; init: RequestInit }[] = [];
    const t: Transport = async (url, init) => {
      calls.push({ url, init });
      return new Response(JSON.stringify({ ok: true, keys: [], applied: [], restart_required: false }), { status: 200 });
    };
    const c = new Client(t);
    await c.integrationSettings();
    await c.integrationSettingsSave({ values: { MQTT_USERNAME: "hub" }, unset: ["MQTT_PASSWORD"] });
    expect(calls.map((x) => `${x.init.method ?? "GET"} ${x.url}`)).toEqual([
      "GET /ui/api/integrations/settings",
      "POST /ui/api/integrations/settings/save",
    ]);
    expect((calls[1]!.init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    expect(JSON.parse(String(calls[1]!.init.body))).toEqual({ values: { MQTT_USERNAME: "hub" }, unset: ["MQTT_PASSWORD"] });
  });
});

describe("hub card", () => {
  it("does not link to pages the hub does not have", () => {
    expect(hubCards).not.toMatch(/href="\/(debug|display|spotify)\/"/);
    expect(hubCards).toContain('href="#/turns"');
    expect(hubCards).toContain('href="/metrics"');
  });
});

describe("actions on a secret", () => {
  it("a set one: «Заменить» gives a new value, «Отмена» keeps it", () => {
    let f = initialForm(keys);
    expect(secretMode(f, "HASS_TOKEN")).toBe("keep");
    f = secretAction(f, "HASS_TOKEN", "replace");
    f = { ...f, values: { ...f.values, HASS_TOKEN: "new-token" } };
    expect(buildSave(keys, f)).toEqual({ values: { HASS_TOKEN: "new-token" } });
    f = secretAction(f, "HASS_TOKEN", "cancel");
    expect(secretMode(f, "HASS_TOKEN")).toBe("keep");
    expect(hasSettingsChanges(buildSave(keys, f))).toBe(false);
  });
  it("«Стереть» goes into unset and the typed value is forgotten; an environment key is not cleared", () => {
    let f = secretAction({ ...initialForm(keys), values: { ...initialValues(keys), HASS_TOKEN: "typed" } }, "HASS_TOKEN", "clear");
    f = secretAction(f, "MQTT_PASSWORD", "clear");
    expect(f.values.HASS_TOKEN).toBe("");
    expect(buildSave(keys, f)).toEqual({ values: {}, unset: ["HASS_TOKEN"] });
    expect(changeCount(buildSave(keys, f))).toBe(1);
  });
  it("an unset secret: the typed value goes as is", () => {
    const k = [key({ name: "MQTT_PASSWORD", secret: true })];
    expect(buildSave(k, { values: { MQTT_PASSWORD: "p" }, secrets: {} })).toEqual({ values: { MQTT_PASSWORD: "p" } });
  });
});

describe("field labels", () => {
  it("in Russian, the variable name separately; without an entry, the name and Doc", () => {
    expect(settingLabel("HASS_TOKEN")).toBe("Долгоживущий токен");
    expect(settingHelp("MQTT_USERNAME", "MQTT user name.")).toBeUndefined();
    expect(settingLabel("SOMETHING_NEW")).toBe("SOMETHING_NEW");
    expect(settingHelp("SOMETHING_NEW", "English doc.")).toBe("English doc.");
  });
  it("the value's source as a quiet line", () => {
    expect(sourceText(keys[0]!)).toBe("сохранено");
    expect(sourceText(keys[2]!)).toMatch(/^из окружения — только чтение; в базе есть своё/);
    expect(sourceText(key({ name: "X", default: "5" }))).toBe("по умолчанию: 5");
    expect(sourceText({ ...key({ name: "STT_URL", source: "env", readonly: true }), env_name: "SPEACHES_URL" })).toBe("из окружения (SPEACHES_URL) — только чтение");
  });
});

describe("MCP server headers and environment", () => {
  it("keep is an empty value, replace a new one, remove no key, a new one as typed", () => {
    const rows = pairRows({ Authorization: { set: true }, "X-Team": { set: true }, "X-Old": { set: true } });
    expect(rows.map((r) => r.key)).toEqual(["Authorization", "X-Old", "X-Team"]);
    rows[0] = { ...rows[0]!, mode: "replace", value: "Bearer new" };
    rows[1] = { ...rows[1]!, mode: "remove" };
    rows.push({ ...emptyPair(), key: " X-New ", value: "1" }, emptyPair());
    expect(pairsToMap(rows)).toEqual({ Authorization: "Bearer new", "X-Team": "", "X-New": "1" });
    expect(pairsToMap([])).toBeUndefined();
  });
});
