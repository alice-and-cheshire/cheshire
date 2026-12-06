import { api, type Client } from "./client";
import { buildSettingsSave, type FieldSpec } from "../lib/settingsForm";
import type { SelfTest, SettingsSaveBody } from "./types";

// The providers page (docs/providers.md, "UI and its API"): model, recognition,
// synthesis. API keys are write-only: the hub answers "set", not the value.

export type ProviderKind = "llm" | "stt" | "tts";
/** The kind of a setting on the page: providers and web search (search has no check and no "Now"). */
export type SettingKind = ProviderKind | "search";

export interface LLMInfo {
  provider: string;
  model?: string;
  effort?: string;
  base_url?: string;
  model_key?: string;
  api_key_key?: string;
  missing?: string;
}

export interface STTInfo {
  provider: string;
  url?: string;
  model?: string;
  language?: string;
  prompt?: "builtin" | "off" | "custom" | string;
  has_key?: boolean;
  missing?: string;
}

export interface TTSInfo {
  provider: string;
  url?: string;
  voice?: string;
  model?: string;
  sample_rate?: number;
  language?: string;
  has_key?: boolean;
  missing?: string;
}

export interface ProviderInfo {
  llm: LLMInfo;
  stt: STTInfo;
  tts: TTSInfo;
}

export interface ProviderSetting {
  key: string;
  kind: SettingKind;
  legacy?: boolean;
  type: string;
  options?: string[];
  default?: string;
  doc: string;
  secret?: boolean;
  set: boolean;
  value?: string;
  source?: "env" | "store" | string;
  env_name?: string;
  read_only?: boolean;
  /** Set by the environment, and the database already has its own value: it takes effect once the variable is removed. */
  stored_too?: boolean;
}

export interface ProvidersView {
  writable: boolean;
  running: ProviderInfo;
  configured?: ProviderInfo;
  error?: string;
  restart_required: boolean;
  settings: ProviderSetting[];
}

export interface ProviderChange {
  kind?: SettingKind;
  values?: Record<string, string>;
  clear?: string[];
}

export interface TestStep {
  name: "check" | "generate" | "tts" | "stt" | string;
  ok: boolean;
  ms: number;
  detail?: string;
  error?: string;
}

export interface TestResult {
  kind: ProviderKind;
  provider: string;
  ok: boolean;
  steps: TestStep[];
  warning?: string;
}

export interface SaveResult {
  ok: boolean;
  restart_required: boolean;
  cleared?: string[];
  configured: ProviderInfo;
}

/** The hub's self-test with the provider fields (overview.hub.selftest). */
/** The self-test with providers: the same fields as the overview's self-test (one struct in Go). */
export type ProviderSelfTest = SelfTest;

/** A providers key as a field of the shared settings form. */
export function providerField(s: ProviderSetting): FieldSpec {
  return {
    name: s.key, type: s.type, options: s.options, default: s.default, doc: s.doc, secret: Boolean(s.secret), set: s.set,
    value: s.value, source: s.source ?? (s.set ? "store" : "default"), readonly: Boolean(s.read_only), stored_too: s.stored_too,
    env_name: s.env_name,
  };
}

/** The form fields of one kind: without the legacy names (they only have "clear"). */
export function kindFields(settings: ProviderSetting[], kind: SettingKind): FieldSpec[] {
  return settings.filter((s) => s.kind === kind && !s.legacy).map(providerField);
}

/** The shared form's save body → a providers edit: cleared values go to clear. */
export function toProviderChange(kind: SettingKind, body: SettingsSaveBody): ProviderChange {
  const out: ProviderChange = { kind };
  if (Object.keys(body.values).length > 0) out.values = body.values;
  if (body.unset?.length) out.clear = body.unset;
  return out;
}

/**
 * What to send from the form of one kind: a non-secret value if it differs from what is set
 * (empty means clear), a secret only if typed in, "clear" as a separate list. Keys from the
 * environment are not sent: they are read-only in the UI.
 */
export function buildChange(settings: ProviderSetting[], kind: SettingKind, form: Record<string, string>, clear: Set<string>): ProviderChange {
  return toProviderChange(kind, buildSettingsSave(kindFields(settings, kind), form, clear));
}

/** Clear the stored value of a legacy name (the page has no field for it, only "clear"). */
export function clearLegacy(s: ProviderSetting): ProviderChange {
  return { kind: s.kind, clear: [s.key] };
}

/** Is there anything to save. */
export function hasChanges(c: ProviderChange): boolean {
  return Object.keys(c.values ?? {}).length > 0 || (c.clear?.length ?? 0) > 0;
}

// A provider check is synthesis and recognition or a model answer: longer than the usual 10 s.
const TEST_TIMEOUT_MS = 60_000;

/** The providers section on top of the shared client: the same timeout, cancellation and logout on 401. */
export class ProvidersClient {
  constructor(private readonly c: Client) {}

  get(signal?: AbortSignal) {
    return this.c.request<ProvidersView>("/ui/api/providers", {}, signal);
  }
  test(body: ProviderChange) { return this.c.postJSON<TestResult>("/ui/api/providers/test", body, TEST_TIMEOUT_MS); }
  save(body: ProviderChange) { return this.c.postJSON<SaveResult>("/ui/api/providers/save", body); }
}

export const providersApi = new ProvidersClient(api);
