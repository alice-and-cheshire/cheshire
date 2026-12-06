import type { ProviderKind, ProviderSelfTest, ProvidersView } from "../api/providers";
import type { Status } from "./integrations";
import { href } from "./router";
import { PROVIDER_KINDS, PROVIDER_TITLES, type ProviderPageKind } from "./nav";

// The Providers index: what currently handles the model, recognition, synthesis and search, and
// how it is doing according to the hub's last self-test.

export interface ProviderRow {
  kind: ProviderPageKind;
  href: string;
  title: string;
  /** What is chosen now: provider and model. */
  choice: string;
  status: Status;
  detail?: string;
}

const HEALTH: Record<ProviderKind, (st: ProviderSelfTest) => boolean | undefined> = {
  llm: (st) => st.llm_ok, stt: (st) => st.stt_ok, tts: (st) => st.tts_ok,
};

/** The search key's value: typed on the page or from the environment; a secret is only "set". */
function setting(view: ProvidersView, key: string) {
  return view.settings.find((s) => s.key === key);
}

export function providerRow(kind: ProviderPageKind, view: ProvidersView, st?: ProviderSelfTest): ProviderRow {
  const base = { kind, href: href(["providers", kind]), title: PROVIDER_TITLES[kind] };
  if (kind === "search") {
    if (!setting(view, "TAVILY_API_KEY")?.set) return { ...base, choice: "без ключа Tavily", status: "off" };
    const depth = setting(view, "TAVILY_SEARCH_DEPTH");
    const max = setting(view, "ALICE_MAX_SEARCHES");
    const n = max?.value || max?.default;
    return { ...base, choice: ["Tavily", `глубина ${depth?.value || depth?.default || "по умолчанию"}`, n && `до ${n} за ход`].filter(Boolean).join(" · "), status: "ok" };
  }
  const info = view.running[kind];
  if (info.missing) return { ...base, choice: `не задано: ${info.missing}`, status: "unset" };
  const extra = "model" in info && info.model ? info.model : "voice" in info && info.voice ? `голос ${info.voice}` : "url" in info ? info.url : undefined;
  const choice = [info.provider, extra].filter(Boolean).join(" · ");
  const ok = st ? HEALTH[kind](st) : undefined;
  return { ...base, choice, status: ok === false ? "error" : "ok", detail: ok === false ? "последняя самопроверка не прошла" : undefined };
}

export function providerRows(view: ProvidersView, st?: ProviderSelfTest): ProviderRow[] {
  return PROVIDER_KINDS.map((k) => providerRow(k, view, st));
}
