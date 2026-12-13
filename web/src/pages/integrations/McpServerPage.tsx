import { useCallback, useState } from "react";
import { api } from "../../api/client";
import { mcpApi, ORIGIN_LABEL, STATE_LABEL, toInput, type McpServer, type McpTestResult } from "../../api/mcp";
import type { SettingKey, SettingsSaveBody } from "../../api/types";
import { Card, Chip, Empty, ErrorBox, Prop, RelTime } from "../../components/common";
import { ConfirmButton } from "../../components/ConfirmButton";
import { PageHeader } from "../../components/PageHeader";
import { RestartBar } from "../../components/RestartBar";
import { SettingsSection } from "../../components/SettingField";
import { useAction } from "../../components/toast";
import { usePoll } from "../../lib/hooks";
import { isHomeAssistantServer, mcpRow } from "../../lib/integrations";
import { breadcrumbs, integrationHref } from "../../lib/nav";
import { navigate } from "../../lib/router";
import { settingLabel } from "../../lib/settingText";
import { ServerForm } from "./McpForm";
import { ServerTools, TestResult } from "./McpTools";
import { useKeys, useMcpServers } from "./data";

// The page of one MCP server: where it goes, the state and the last error, tools with
// switches, a test. One added in the UI can also be edited, switched off and deleted; a built-in one has
// its enable setting (as on Settings: it takes effect after a restart) and its settings;
// one from the environment is read-only.

const TONE = { ready: "ok", connecting: "warn", failing: "bad", disabled: "muted" } as const;
const TRANSPORT: Record<string, string> = { http: "HTTP (Streamable HTTP)", stdio: "stdio — команда на машине хаба", builtin: "встроенный, в процессе хаба" };

/** The settings of the built-in servers besides the switch: edited next to it. The calculator has none;
 * weather, transport and the rest are external servers with their own setting (docs/mcp.md). */
const BUILTIN_SETTINGS: Record<string, string[]> = {};

function settingsSaved(cleared?: string[]) {
  return cleared?.length ? `Сохранено; стёрты: ${cleared.join(", ")}. Заработает после перезапуска хаба` : "Сохранено: заработает после перезапуска хаба";
}

/** The switch of a built-in server: a hub setting, takes effect after a restart. */
function BuiltinSwitch({ s, keys, refresh }: { s: McpServer; keys?: SettingKey[]; refresh: () => void }) {
  const [run, busy] = useAction();
  const k = keys?.find((x) => x.name === s.enable_key);
  if (!s.enable_key) return null;
  if (!k) return <p className="muted small">Включается настройкой <code>{s.enable_key}</code>.</p>;
  const want = (k.value ?? k.default ?? "false") === "true";
  const differs = want !== s.enabled;
  return (
    <div className="builtin-switch">
      <label className={`check${k.readonly ? " disabled" : ""}`}>
        <input type="checkbox" checked={want} disabled={busy || k.readonly}
          onChange={(e) => {
            const on = e.currentTarget.checked;
            void run(async () => { await api.settingsSave({ values: { [k.name]: on ? "true" : "false" } }); refresh(); },
              `${settingLabel(k.name)}: ${on ? "включится" : "выключится"} после перезапуска хаба`);
          }} />
        Сервер включён
      </label>
      <span className="field-meta"><code>{k.name}</code><span>{k.source === "env" ? "из окружения — только чтение" : k.source === "store" ? "сохранено" : `по умолчанию: ${k.default ?? "—"}`}</span></span>
      {differs && <p className="small"><Chip tone="warn">после перезапуска</Chip> Хаб работает с прежним значением: {s.enabled ? "включён" : "выключен"}.</p>}
    </div>
  );
}

function Facts({ s }: { s: McpServer }) {
  const names = (m?: Record<string, { set: boolean }>) => Object.entries(m ?? {}).map(([k, v]) => `${k}${v.set ? "" : " (пусто)"}`).join(", ");
  return (
    <dl className="props">
      <Prop label="Откуда">{ORIGIN_LABEL[s.origin]}{s.origin === "env" && <span className="muted small"> · CHESHIRE_MCP_SERVERS, правится в деплое</span>}</Prop>
      <Prop label="Подключение">{TRANSPORT[s.transport] ?? s.transport}</Prop>
      {s.url && <Prop label="URL"><code className="wrap">{s.url}</code></Prop>}
      {s.command && <Prop label="Команда"><code className="wrap">{[s.command, ...(s.args ?? [])].join(" ")}</code></Prop>}
      {s.builtin && <Prop label="Встроенный"><code>{s.builtin}</code></Prop>}
      {s.headers && <Prop label="Заголовки">{names(s.headers)} <span className="muted small">· значения не показываются</span></Prop>}
      {s.env && <Prop label="Окружение">{names(s.env)} <span className="muted small">· значения не показываются</span></Prop>}
      {s.tool_prefix && <Prop label="Приставка"><code>{s.tool_prefix}</code></Prop>}
      {s.tools?.length ? <Prop label="Только инструменты">{s.tools.join(", ")}</Prop> : null}
      {s.private_tools?.length ? <Prop label="Личные">{s.private_tools.join(", ")}</Prop> : null}
      {s.arg_defaults && Object.keys(s.arg_defaults).length ? (
        <Prop label="Аргументы по умолчанию">
          {Object.entries(s.arg_defaults).map(([tool, args]) => (
            <div key={tool} className="small"><code>{tool}</code>: <code className="wrap">{JSON.stringify(args)}</code></div>
          ))}
        </Prop>
      ) : null}
      <Prop label="Контекст хода">{s.send_turn_context ? (s.share_person ? "станция, комната и кто говорит" : "станция и комната") : "не передаётся"}</Prop>
      {s.timeout_ms ? <Prop label="Потолок вызова">{s.timeout_ms.toLocaleString("ru-RU")} мс</Prop> : null}
      <Prop label="Состояние" level={s.state === "failing" ? "bad" : undefined}>
        <Chip tone={TONE[s.state]}>{STATE_LABEL[s.state]}</Chip>
        {s.since && s.state !== "disabled" && <span className="muted small"> с <RelTime at={s.since} /></span>}
      </Prop>
      {s.error && <Prop label="Последняя ошибка" level="bad"><span className="small">{s.error}</span></Prop>}
      {s.listed_at && <Prop label="Список инструментов"><span className="small">обновлён <RelTime at={s.listed_at} /></span></Prop>}
    </dl>
  );
}

export function McpServerPage({ id }: { id: string }) {
  const mcp = useMcpServers();
  const all = mcp.data?.servers.filter((s) => s.id === id) ?? [];
  const s = all.find((x) => !x.shadowed);
  const shadowed = all.filter((x) => x.shadowed);
  const builtin = s?.origin === "builtin" && s.transport === "builtin";
  const settings = usePoll(["settings", builtin], (sig) => (builtin ? api.settings(sig) : Promise.resolve(null)), 0);
  const keys = settings.data?.keys;
  const pick = useCallback((names: string[]) =>
    names.map((n) => keys?.find((k) => k.name === n)).filter((k): k is SettingKey => Boolean(k)), [keys]);
  const related = useKeys(pick, BUILTIN_SETTINGS[s?.builtin ?? ""] ?? []);
  const [run, busy] = useAction();
  const [test, setTest] = useState<McpTestResult>();
  const title = s?.title || id;
  const trail = breadcrumbs(["integrations", "mcp", id], title);

  if (!mcp.data) {
    return (
      <div className="page">
        <PageHeader trail={trail} title={title} />
        {mcp.error ? <ErrorBox error={mcp.error} onRetry={mcp.refresh} /> : <Empty>Загружаю сервер…</Empty>}
      </div>
    );
  }
  if (!s) {
    return (
      <div className="page">
        <PageHeader trail={trail} title={id} />
        <Empty>Такого MCP-сервера нет. <a href={integrationHref.index()}>К интеграциям</a></Empty>
      </div>
    );
  }
  const row = mcpRow(s);
  const saveSettings = async (body: SettingsSaveBody) => {
    const r = await api.settingsSave(body);
    settings.refresh();
    return settingsSaved(r.cleared);
  };
  const toggle = () => run(async () => mcp.update(await mcpApi.save({ ...toInput(s), enabled: !s.enabled })),
    s.enabled ? `${s.id}: выключен` : `${s.id}: включён`);
  const remove = async () => {
    if (await run(() => mcpApi.remove(s.id), `${s.id}: удалён`)) navigate(integrationHref.index());
  };
  return (
    <div className="page">
      <PageHeader trail={trail} title={title} status={row.status}
        sub={<>{row.kind}{s.title && <> · <code>{s.id}</code></>}</>}
        actions={<>
          <button type="button" className="button" disabled={busy}
            onClick={() => void run(async () => setTest(await mcpApi.test({ id: s.id })))}>{busy ? "Проверяю…" : "Проверить"}</button>
          {s.editable && <button type="button" className="button" disabled={busy} onClick={() => void toggle()}>{s.enabled ? "Выключить" : "Включить"}</button>}
          {s.editable && (
            <ConfirmButton confirm="Удалить насовсем" busy={busy} small={false} tone="danger" onConfirm={remove}>Удалить</ConfirmButton>
          )}
        </>} />
      {builtin && settings.data?.restart_pending && <RestartBar pending />}
      {isHomeAssistantServer(s) && (
        <p className="small">Это MCP-сервер Home Assistant: адрес и токен — на <a href={integrationHref.homeAssistant()}>странице Home Assistant</a>.</p>
      )}
      {shadowed.map((x) => (
        <p key={x.origin} className="small"><Chip tone="warn">не действует</Chip> Запись «{ORIGIN_LABEL[x.origin]}» с тем же id отброшена: место старше выигрывает.</p>
      ))}
      <div className="page-grid">
        <div className="stack-lg">
          <Card title="Подключение">
            <Facts s={s} />
            {builtin && <BuiltinSwitch s={s} keys={settings.data?.keys} refresh={settings.refresh} />}
            {test && <TestResult r={test} />}
          </Card>
          {builtin && related.length > 0 && <SettingsSection title="Настройки сервера" keys={related} save={saveSettings} />}
        </div>
        <Card title="Инструменты" extra={row.status === "ok" && <Chip tone="muted">{row.summary}</Chip>}>
          <ServerTools server={s} switches={mcp.data.tool_switches} onChanged={mcp.update} />
        </Card>
      </div>
      {s.editable && (
        <Card title="Изменить" className="section-gap narrow">
          <ServerForm key={s.id} builtins={mcp.data.builtins} editing={s}
            onSaved={(v) => mcp.update(v)} />
        </Card>
      )}
    </div>
  );
}
