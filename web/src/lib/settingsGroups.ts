import type { SettingKey } from "../api/types";
import { plural } from "./format";
import { href } from "./router";
import { SETTINGS_GROUPS } from "./settingText";

// The Settings index: the catalog groups in their order, each with how many keys it has and
// where their values come from. A group without keys is not shown, except Stations: it also has the registry.

export interface SettingsGroup {
  id: string;
  title: string;
  hint: string;
  href: string;
  keys: SettingKey[];
}

export function settingsGroups(keys: SettingKey[]): SettingsGroup[] {
  const by = new Map<string, SettingKey[]>();
  for (const k of keys) by.set(k.group, [...(by.get(k.group) ?? []), k]);
  const known = SETTINGS_GROUPS.filter((g) => by.has(g.id) || g.id === "stations")
    .map((g) => ({ ...g, href: href(["settings", g.id]), keys: by.get(g.id) ?? [] }));
  const other = [...by.keys()].filter((id) => !SETTINGS_GROUPS.some((g) => g.id === id)).sort()
    .map((id) => ({ id, title: id, hint: "", href: href(["settings", id]), keys: by.get(id)! }));
  return [...known, ...other];
}

/** «5 настроек · 2 сохранены здесь · 1 из окружения». */
export function groupSummary(g: SettingsGroup): string {
  const n = g.keys.length;
  const stored = g.keys.filter((k) => k.source === "store").length;
  const env = g.keys.filter((k) => k.source === "env").length;
  const parts: string[] = [];
  if (g.id === "stations") parts.push("реестр колонок");
  if (n) parts.push(`${n} ${plural(n, ["настройка", "настройки", "настроек"])}`);
  if (stored) parts.push(`${stored} ${plural(stored, ["сохранена", "сохранены", "сохранено"])} здесь`);
  if (env) parts.push(`${env} из окружения`);
  return parts.join(" · ");
}
