import { Card, Empty, ErrorBox } from "../../components/common";
import { PageHeader } from "../../components/PageHeader";
import { breadcrumbs, integrationHref } from "../../lib/nav";
import { navigate } from "../../lib/router";
import { ServerForm } from "./McpForm";
import { useMcpServers } from "./data";

// «Добавить MCP-сервер»: its own page; after saving, to the new server's page.

export function AddServerPage() {
  const mcp = useMcpServers();
  const v = mcp.data;
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["integrations", "new"])} title="Новый MCP-сервер"
        sub="Сервер, из которого модель берёт инструменты: свой по HTTP, команда на машине хаба (если разрешено в деплое) или встроенный ещё раз под другой приставкой." />
      {!v && mcp.error && <ErrorBox error={mcp.error} onRetry={mcp.refresh} />}
      {!v && !mcp.error && <Empty>Загружаю…</Empty>}
      {v && (
        <Card className="narrow">
          {v.editable ? (
            <ServerForm builtins={v.builtins} onSaved={(_, id) => navigate(integrationHref.mcp(id))} />
          ) : (
            <p className="muted small">
              У хаба нет хранилища: реестр только читается. Внешние серверы задаются JSON-массивом в{" "}
              <code>CHESHIRE_MCP_SERVERS</code> (docs/mcp.md).
            </p>
          )}
        </Card>
      )}
    </div>
  );
}
