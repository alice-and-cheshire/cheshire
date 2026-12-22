import { useState } from "react";
import { mcpApi, STATE_LABEL, target, type McpTestResult } from "../../api/mcp";
import { Card, Chip, Empty, ErrorBox, Prop, RelTime } from "../../components/common";
import { PageHeader } from "../../components/PageHeader";
import { RestartBar } from "../../components/RestartBar";
import { SettingsSection } from "../../components/SettingField";
import { useAction } from "../../components/toast";
import { useApp } from "../../context";
import { plural } from "../../lib/format";
import { homeAssistantRow, isHomeAssistantServer } from "../../lib/integrations";
import { breadcrumbs } from "../../lib/nav";
import { ServerTools, TestResult } from "./McpTools";
import { useIntegrationSettings, useKeys, useMcpServers } from "./data";

// Home Assistant: the link (REST, its MCP server, MQTT), address and token, the MQTT broker and the tools
// of the HA MCP server with switches. The hub applies the address and token to the MCP server at once, the rest
// after a restart.

const CONNECTION = ["HASS_URL", "HASS_TOKEN"];
const MQTT = ["MQTT_BROKER", "MQTT_USERNAME", "MQTT_PASSWORD"];
const AUTOMATIONS = ["CHESHIRE_HA_AUTOMATIONS"];
const TONE = { ready: "ok", connecting: "warn", failing: "bad", disabled: "muted" } as const;

export function HomeAssistantPage() {
  const { overview } = useApp();
  const hub = overview?.hub;
  const mcp = useMcpServers();
  const settings = useIntegrationSettings();
  const connection = useKeys(settings.pick, CONNECTION);
  const mqtt = useKeys(settings.pick, MQTT);
  const automations = useKeys(settings.pick, AUTOMATIONS);
  const server = mcp.data?.servers.find(isHomeAssistantServer);
  const row = homeAssistantRow(hub, settings.keys, server);
  const [run, busy] = useAction();
  const [test, setTest] = useState<McpTestResult>();
  const save = async (body: Parameters<typeof settings.save>[0]) => {
    const msg = await settings.save(body);
    mcp.refresh(); // the HA MCP server reconnects with the new address or token
    return msg;
  };
  const mqttOn = Boolean(mqtt.find((k) => k.name === "MQTT_BROKER")?.set);
  const n = hub?.inventory_entities;
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["integrations", "home-assistant"])} title="Home Assistant" status={row.status}
        sub="Умный дом: устройства и сцены, MCP-сервер Assist API, списки дел, MQTT-обнаружение колонок."
        actions={server && (
          <button type="button" className="button" disabled={busy}
            onClick={() => void run(async () => setTest(await mcpApi.test({ id: server.id })))}>
            {busy ? "Проверяю…" : "Проверить"}
          </button>
        )} />
      {settings.data && (
        <RestartBar pending={settings.restart} idle="Адрес и токен действуют сразу для MCP-сервера; устройства в промпте и MQTT хаб читает при старте." />
      )}
      {settings.error && !settings.data && <ErrorBox error={settings.error} onRetry={settings.refresh} />}
      <div className="page-grid">
        <Card title="Состояние">
          <dl className="props">
            <Prop label="REST API" level={hub?.ha_connected === false ? "bad" : undefined}>
              {hub?.ha_connected === undefined ? <span className="muted">—</span>
                : <Chip tone={hub.ha_connected ? "ok" : "bad"}>{hub.ha_connected ? "на связи" : "нет связи"}</Chip>}
              {hub?.inventory_at && <span className="muted small"> устройства прочитаны <RelTime at={hub.inventory_at} /></span>}
            </Prop>
            <Prop label="Сущности">{n === undefined ? <span className="muted">—</span> : `${n} ${plural(n, ["сущность", "сущности", "сущностей"])}`}</Prop>
            <Prop label="MCP-сервер" level={server?.state === "failing" ? "bad" : undefined}>
              {server ? <>
                <Chip tone={TONE[server.state]} title={server.error}>{STATE_LABEL[server.state]}</Chip>{" "}
                <span className="muted small">{target(server)}</span>
                {server.error && <div className="error-text small">{server.error}</div>}
              </> : <span className="muted">нет — нужны адрес и токен</span>}
            </Prop>
            <Prop label="MQTT" level={mqttOn && hub?.mqtt_connected === false ? "warn" : undefined}>
              {!mqttOn ? <span className="muted">выключен</span>
                : <Chip tone={hub?.mqtt_connected ? "ok" : "warn"}>{hub?.mqtt_connected ? "подключён" : "не подключён"}</Chip>}
            </Prop>
          </dl>
          {test && <TestResult r={test} />}
        </Card>
        {settings.data ? (
          <div className="stack-lg">
            <SettingsSection title="Подключение" keys={connection} save={save}
              hint="Сменили адрес — введите токен заново: сохранённый на новый адрес не уходит." />
            <SettingsSection title="MQTT" keys={mqtt} save={save}
              hint="Через брокер Home Assistant находит колонки как устройства. Применится после перезапуска хаба." />
            <SettingsSection title="Автоматизации" keys={automations} save={save}
              hint="Только свои: id cheshire_…, в описании «Создано Cheshire». Не в детском режиме, замки и двери — только узнанному взрослому." />
          </div>
        ) : !settings.error && <Empty>Загружаю настройки…</Empty>}
      </div>
      <Card title="Инструменты MCP" className="section-gap"
        extra={server && <Chip tone="muted">{server.tool_status.filter((t) => t.status === "active").length} у модели</Chip>}>
        <p className="muted small">
          Инструменты Assist API: модель управляет устройствами через них. Инструменты сателлита Assist хаб прячет сам; остальные
          можно выключить по одному — модель перестанет их видеть сразу, без переподключения.
        </p>
        {mcp.error && !mcp.data && <ErrorBox error={mcp.error} onRetry={mcp.refresh} />}
        {server ? <ServerTools server={server} switches={mcp.data?.tool_switches} onChanged={mcp.update} />
          : mcp.data && <p className="muted small">MCP-сервера нет, пока не заданы адрес и токен.</p>}
      </Card>
    </div>
  );
}
