import type { SettingKey, SettingsSaveBody, SettingType } from "../api/types";

// Settings forms on every page (Settings, Integrations, Providers): what to send to the hub
// and which keys live where. Secrets are write-only: a set secret has no field, it has the actions
// «Заменить» (a field appears) and «Стереть» (goes into unset); a read-only key (environment,
// another page) is never sent: the hub would answer 409.

/**
 * A form field: shared by the keys of /ui/api/settings and /ui/api/providers (SettingKey fits as
 * is, ProviderSetting through providerField).
 */
export interface FieldSpec {
  name: string;
  type: SettingType | string;
  options?: string[];
  default?: string;
  doc?: string;
  secret: boolean;
  set: boolean;
  /** Absent for secrets. */
  value?: string;
  source: "env" | "store" | "default" | string;
  readonly: boolean;
  stored_too?: boolean;
  broken?: boolean;
  /** The environment variable name, if it is not name (the key's legacy name). */
  env_name?: string;
  managed_by?: string;
  env_only?: boolean;
  bootstrap?: boolean;
}

/** What is done with a set secret: keep, enter a new one, clear. */
export type SecretMode = "keep" | "replace" | "clear";
export type SecretAction = "replace" | "clear" | "cancel";

export interface FormState {
  values: Record<string, string>;
  /** Only for secrets with an action chosen; absent means "keep". */
  secrets: Record<string, SecretMode>;
}

/** The fields' initial values: non-secret ones as saved, secrets empty. */
export function initialValues(keys: FieldSpec[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const k of keys) out[k.name] = !k.secret && k.source === "store" ? k.value ?? "" : "";
  return out;
}

export function initialForm(keys: FieldSpec[]): FormState {
  return { values: initialValues(keys), secrets: {} };
}

export function secretMode(f: FormState, name: string): SecretMode {
  return f.secrets[name] ?? "keep";
}

/** An action on a secret: what was typed is forgotten on any action, «Отмена» goes back to "keep". */
export function secretAction(f: FormState, name: string, action: SecretAction): FormState {
  const secrets = { ...f.secrets };
  if (action === "cancel") delete secrets[name];
  else secrets[name] = action;
  return { values: { ...f.values, [name]: "" }, secrets };
}

/**
 * A form edit: a non-secret value if it differs from the saved one (empty means unset), a secret
 * only if typed in, "clear" goes into unset. Read-only ones (environment, another page) are skipped.
 */
export function buildSettingsSave(keys: FieldSpec[], form: Record<string, string>, clear: Set<string>): SettingsSaveBody {
  const values: Record<string, string> = {};
  const unset: string[] = [];
  for (const k of keys) {
    if (k.readonly) continue;
    const raw = form[k.name] ?? "";
    if (k.secret) {
      if (clear.has(k.name)) {
        if (k.set) unset.push(k.name);
      } else if (raw.trim() !== "") values[k.name] = raw;
      continue;
    }
    const v = raw.trim();
    const saved = k.source === "store" ? (k.value ?? "").trim() : "";
    if (v === saved) continue;
    if (v === "") {
      if (k.source === "store") unset.push(k.name);
    } else values[k.name] = v;
  }
  return unset.length ? { values, unset } : { values };
}

/** The same from the form state with actions on secrets. */
export function buildSave(keys: FieldSpec[], f: FormState): SettingsSaveBody {
  const clear = new Set(Object.entries(f.secrets).filter(([, m]) => m === "clear").map(([k]) => k));
  return buildSettingsSave(keys, f.values, clear);
}

/** Is there anything to save. */
export function hasSettingsChanges(b: SettingsSaveBody): boolean {
  return changeCount(b) > 0;
}

/** How many keys will change: for «не сохранено (2)». */
export function changeCount(b: SettingsSaveBody): number {
  return Object.keys(b.values).length + (b.unset?.length ?? 0);
}

/** The pages the settings groups moved to: Settings shows a link instead of them. */
export const MOVED_TO: Record<string, { href: string; title: string }> = {
  providers: { href: "#/providers", title: "Провайдеры" },
  integrations: { href: "#/integrations", title: "Интеграции" },
};

/** The keys the Settings page shows itself: without the ones that moved to their own pages. */
export function settingsPageKeys(keys: SettingKey[]): SettingKey[] {
  return keys.filter((k) => !(k.managed_by && k.managed_by in MOVED_TO));
}

/** The label of the save result: what was applied at once, what waits for a restart. */
export function savedMessage(r: { applied: string[]; restart_required: boolean }, live: Record<string, string>): string {
  const now = r.applied.map((a) => live[a] ?? a);
  const parts = ["Сохранено"];
  if (now.length) parts.push(`сразу: ${now.join(", ")}`);
  if (r.restart_required) parts.push(now.length ? "остальное — после перезапуска хаба" : "применится после перезапуска хаба");
  return parts.join("; ");
}

/** Where the value comes from, as one quiet line by the field. */
export function sourceText(k: FieldSpec): string {
  if (k.broken) return "в базе, но не расшифровывается ключом хаба";
  if (k.source === "env") {
    const env = k.env_name && k.env_name !== k.name ? ` (${k.env_name})` : "";
    return k.stored_too ? `из окружения${env} — только чтение; в базе есть своё, заработает без переменной` : `из окружения${env} — только чтение`;
  }
  if (k.source === "store") return "сохранено";
  if (k.bootstrap || k.env_only) return "только окружение деплоя";
  return k.default ? `по умолчанию: ${k.default}` : "по умолчанию";
}
