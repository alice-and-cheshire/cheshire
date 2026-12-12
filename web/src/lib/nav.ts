import { href } from "./router";

// The admin's nested pages: Integrations, Providers and Settings are an index and
// a page per item. This file says which address opens what and the path to it (breadcrumbs);
// the pages only draw. The address is the only navigation state: reload and Back
// just work.

export interface Crumb {
  label: string;
  /** Absent on the last crumb: that is the current page. */
  href?: string;
}

/**
 * A page of the Integrations section. MCP servers are under `mcp/<id>`: a server id is any name of
 * [a-z0-9-], and without the prefix a server named "new" or "spotify" would clash with the pages next to it.
 */
export type IntegrationPage =
  | { page: "index" }
  | { page: "new" }
  | { page: "home-assistant" }
  | { page: "spotify" }
  | { page: "github" }
  | { page: "mcp"; id: string }
  | { page: "unknown" };

export const HOME_ASSISTANT = "home-assistant";
export const SPOTIFY = "spotify";
export const GITHUB = "github";

export function integrationPage(parts: string[]): IntegrationPage {
  const [, a, b, ...rest] = parts;
  if (rest.length) return { page: "unknown" };
  if (a === undefined) return { page: "index" };
  if (a === "new" && b === undefined) return { page: "new" };
  if (a === HOME_ASSISTANT && b === undefined) return { page: "home-assistant" };
  if (a === SPOTIFY && b === undefined) return { page: "spotify" };
  if (a === GITHUB && b === undefined) return { page: "github" };
  if (a === "mcp" && b) return { page: "mcp", id: b };
  return { page: "unknown" };
}

export const integrationHref = {
  index: () => href(["integrations"]),
  add: () => href(["integrations", "new"]),
  homeAssistant: () => href(["integrations", HOME_ASSISTANT]),
  spotify: () => href(["integrations", SPOTIFY]),
  github: () => href(["integrations", GITHUB]),
  mcp: (id: string) => href(["integrations", "mcp", id]),
};

/** The kinds of Providers: each has its own page. */
export const PROVIDER_KINDS = ["llm", "stt", "tts", "search"] as const;
export type ProviderPageKind = (typeof PROVIDER_KINDS)[number];

export const PROVIDER_TITLES: Record<ProviderPageKind, string> = {
  llm: "Модель (LLM)",
  stt: "Распознавание (STT)",
  tts: "Синтез (TTS)",
  search: "Веб-поиск",
};

export type ProviderPage = { page: "index" } | { page: "kind"; kind: ProviderPageKind } | { page: "unknown" };

export function providerPage(parts: string[]): ProviderPage {
  const [, kind, ...rest] = parts;
  if (kind === undefined) return { page: "index" };
  if (rest.length || !(PROVIDER_KINDS as readonly string[]).includes(kind)) return { page: "unknown" };
  return { page: "kind", kind: kind as ProviderPageKind };
}

export type SettingsPage = { page: "index" } | { page: "group"; group: string } | { page: "unknown" };

/** The page checks the group: the list of groups comes from the hub. */
export function settingsPage(parts: string[]): SettingsPage {
  const [, group, ...rest] = parts;
  if (group === undefined) return { page: "index" };
  if (rest.length || !/^[a-z0-9_-]+$/.test(group)) return { page: "unknown" };
  return { page: "group", group };
}

const SECTION_TITLES: Record<string, string> = { integrations: "Интеграции", providers: "Провайдеры", settings: "Настройки" };

/**
 * The breadcrumbs of a nested page: the section, then the page itself. label is the page's label
 * (server or group name); without it, taken from the address. A section index needs no crumbs.
 */
export function breadcrumbs(parts: string[], label?: string): Crumb[] {
  const [section, ...rest] = parts;
  const title = section ? SECTION_TITLES[section] : undefined;
  if (!section || !title || rest.length === 0) return [];
  let own = label;
  if (!own) {
    if (section === "integrations") {
      const p = integrationPage(parts);
      own = p.page === "new" ? "Новый MCP-сервер" : p.page === "home-assistant" ? "Home Assistant" : p.page === "spotify" ? "Spotify"
        : p.page === "github" ? "GitHub" : p.page === "mcp" ? p.id : rest.join("/");
    } else if (section === "providers") {
      const p = providerPage(parts);
      own = p.page === "kind" ? PROVIDER_TITLES[p.kind] : rest.join("/");
    } else {
      own = rest.join("/");
    }
  }
  return [{ label: title, href: href([section]) }, { label: own }];
}

/** Sections with nested pages: they set the tab title themselves and scroll to the top on navigation. */
export const NESTED_SECTIONS = new Set(Object.keys(SECTION_TITLES));
