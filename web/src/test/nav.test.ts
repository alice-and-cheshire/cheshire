import { describe, expect, it } from "vitest";
import { breadcrumbs, integrationHref, integrationPage, providerPage, settingsPage } from "../lib/nav";
import { parseHash } from "../lib/router";

// Deep links: an address after a reload opens the same page as navigating from the index.
const page = (hash: string) => parseHash(hash).parts;

describe("integrations", () => {
  it("the index, a page for each, a new server", () => {
    expect(integrationPage(page("#/integrations"))).toEqual({ page: "index" });
    expect(integrationPage(page("#/integrations/home-assistant"))).toEqual({ page: "home-assistant" });
    expect(integrationPage(page("#/integrations/spotify"))).toEqual({ page: "spotify" });
    expect(integrationPage(page("#/integrations/github"))).toEqual({ page: "github" });
    expect(integrationPage(page("#/integrations/new"))).toEqual({ page: "new" });
    expect(integrationPage(page("#/integrations/mcp/github"))).toEqual({ page: "mcp", id: "github" });
  });
  it("an MCP server named like a page does not clash with it", () => {
    expect(integrationPage(page(integrationHref.mcp("new")))).toEqual({ page: "mcp", id: "new" });
    expect(integrationPage(page(integrationHref.mcp("spotify")))).toEqual({ page: "mcp", id: "spotify" });
  });
  it("extra parts in the address mean no such page", () => {
    expect(integrationPage(page("#/integrations/mcp"))).toEqual({ page: "unknown" });
    expect(integrationPage(page("#/integrations/mcp/a/b"))).toEqual({ page: "unknown" });
    expect(integrationPage(page("#/integrations/github/x"))).toEqual({ page: "unknown" });
  });
  it("index links parse back", () => {
    expect(integrationHref.homeAssistant()).toBe("#/integrations/home-assistant");
    expect(integrationHref.add()).toBe("#/integrations/new");
    expect(page(integrationHref.mcp("files"))).toEqual(["integrations", "mcp", "files"]);
  });
});

describe("providers and settings", () => {
  it("the provider kind comes from the address, an unknown one is no such page", () => {
    expect(providerPage(page("#/providers"))).toEqual({ page: "index" });
    expect(providerPage(page("#/providers/stt"))).toEqual({ page: "kind", kind: "stt" });
    expect(providerPage(page("#/providers/search"))).toEqual({ page: "kind", kind: "search" });
    expect(providerPage(page("#/providers/gpu"))).toEqual({ page: "unknown" });
  });
  it("a settings group is any catalog name, the page checks it", () => {
    expect(settingsPage(page("#/settings"))).toEqual({ page: "index" });
    expect(settingsPage(page("#/settings/voice"))).toEqual({ page: "group", group: "voice" });
    expect(settingsPage(page("#/settings/voice/x"))).toEqual({ page: "unknown" });
    expect(settingsPage(page("#/settings/%3Cb%3E"))).toEqual({ page: "unknown" });
  });
});

describe("breadcrumbs", () => {
  it("the section as a link, the page as text", () => {
    expect(breadcrumbs(page("#/integrations/home-assistant"))).toEqual([
      { label: "Интеграции", href: "#/integrations" },
      { label: "Home Assistant" },
    ]);
    expect(breadcrumbs(page("#/integrations/new"))).toEqual([{ label: "Интеграции", href: "#/integrations" }, { label: "Новый MCP-сервер" }]);
    expect(breadcrumbs(page("#/providers/tts"))).toEqual([{ label: "Провайдеры", href: "#/providers" }, { label: "Синтез (TTS)" }]);
  });
  it("the page name if it is known: server, group", () => {
    expect(breadcrumbs(page("#/integrations/mcp/github"), "GitHub")).toEqual([{ label: "Интеграции", href: "#/integrations" }, { label: "GitHub" }]);
    expect(breadcrumbs(page("#/integrations/mcp/github"))).toEqual([{ label: "Интеграции", href: "#/integrations" }, { label: "github" }]);
    expect(breadcrumbs(page("#/settings/voice"), "Голос")[1]).toEqual({ label: "Голос" });
  });
  it("an index and other sections have no crumbs", () => {
    expect(breadcrumbs(page("#/integrations"))).toEqual([]);
    expect(breadcrumbs(page("#/turns/01JD"))).toEqual([]);
    expect(breadcrumbs([])).toEqual([]);
  });
});
