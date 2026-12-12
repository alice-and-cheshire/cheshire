import { Card, Chip, Empty, ErrorBox } from "../../components/common";
import { NavList, PageHeader } from "../../components/PageHeader";
import { RestartBar } from "../../components/RestartBar";
import { useApp } from "../../context";
import { plural } from "../../lib/format";
import { integrationRows, isHomeAssistantServer } from "../../lib/integrations";
import { integrationHref } from "../../lib/nav";
import { useIntegrationSettings, useMcpServers } from "./data";

// The Integrations index: Home Assistant, Spotify, GitHub and the MCP servers as rows; each opens
// its own page. No settings here, only the state and the gist in one line.

export function IntegrationsIndex() {
  const { overview } = useApp();
  const mcp = useMcpServers();
  const settings = useIntegrationSettings();
  const v = mcp.data;
  const rows = integrationRows({ hub: overview?.hub, spotify: overview?.spotify, keys: settings.keys, servers: v?.servers });
  const [services, servers] = [rows.slice(0, 3), rows.slice(3)];
  const on = (v?.servers ?? []).filter((s) => s.enabled && !s.shadowed && !isHomeAssistantServer(s)).length;
  return (
    <div className="page">
      <PageHeader title="Интеграции"
        sub={v && (
          <>
            {on} {plural(on, ["MCP-сервер включён", "MCP-сервера включены", "MCP-серверов включено"])} · у модели {v.active.length}{" "}
            {plural(v.active.length, ["инструмент", "инструмента", "инструментов"])} из MCP. Таймеры, будильники, музыка, интерком и
            умный дом по списку устройств — инструменты самого хаба.
          </>
        )}
        actions={v?.editable && <a className="button primary" href={integrationHref.add()}>Добавить MCP-сервер</a>} />
      {settings.restart && <RestartBar pending />}
      {settings.error && !settings.data && <ErrorBox error={settings.error} onRetry={settings.refresh} />}
      <Card title="Сервисы">
        <NavList label="Сервисы" items={services.map((r) => ({ ...r, key: r.id }))} />
      </Card>
      <Card title="MCP-серверы" extra={v && <Chip tone="muted">{servers.length}</Chip>} className="section-gap">
        {!v && mcp.error && <ErrorBox error={mcp.error} onRetry={mcp.refresh} />}
        {!v && !mcp.error && <Empty>Загружаю серверы…</Empty>}
        {v && <NavList label="MCP-серверы" items={servers.map((r) => ({ ...r, key: `${r.kind}/${r.id}` }))} />}
        {v && !v.editable && (
          <p className="muted small">
            У хаба нет хранилища: реестр только читается. Внешние серверы задаются JSON-массивом в{" "}
            <code>CHESHIRE_MCP_SERVERS</code> (docs/mcp.md).
          </p>
        )}
      </Card>
    </div>
  );
}
