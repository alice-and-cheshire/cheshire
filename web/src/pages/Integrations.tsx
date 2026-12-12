import { Empty } from "../components/common";
import { PageHeader } from "../components/PageHeader";
import { breadcrumbs, integrationHref, integrationPage } from "../lib/nav";
import { AddServerPage } from "./integrations/AddServerPage";
import { GitHubPage } from "./integrations/GitHubPage";
import { HomeAssistantPage } from "./integrations/HomeAssistantPage";
import { IntegrationsIndex } from "./integrations/IntegrationsIndex";
import { McpServerPage } from "./integrations/McpServerPage";
import { SpotifyPage } from "./integrations/SpotifyPage";

// Integrations (admin, docs/ui-api.md, docs/mcp.md): an index and a page for each
// integration: Home Assistant, Spotify, GitHub (problem reports), each MCP server, «Добавить MCP-сервер». Which one is decided by
// the address (lib/nav.ts).

export function IntegrationsPage({ parts }: { parts: string[] }) {
  const p = integrationPage(parts);
  switch (p.page) {
    case "index": return <IntegrationsIndex />;
    case "new": return <AddServerPage />;
    case "home-assistant": return <HomeAssistantPage />;
    case "spotify": return <SpotifyPage />;
    case "github": return <GitHubPage />;
    case "mcp": return <McpServerPage key={p.id} id={p.id} />;
  }
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(parts)} title="Нет такой страницы" />
      <Empty>Такой интеграции нет. <a href={integrationHref.index()}>К интеграциям</a></Empty>
    </div>
  );
}
