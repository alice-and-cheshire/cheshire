import { useMemo } from "react";
import { api } from "../api/client";
import type { SettingKey, SettingsSaveBody } from "../api/types";
import { Card, Empty, ErrorBox } from "../components/common";
import { NavList, PageHeader } from "../components/PageHeader";
import { RestartBar } from "../components/RestartBar";
import { SettingsSection } from "../components/SettingField";
import { StationRegistry } from "../components/StationRegistry";
import { useToast } from "../components/toast";
import { usePoll } from "../lib/hooks";
import { breadcrumbs, settingsPage } from "../lib/nav";
import { settingsPageKeys } from "../lib/settingsForm";
import { groupSummary, settingsGroups } from "../lib/settingsGroups";
import { SETTINGS_GROUPS } from "../lib/settingText";

// Settings (admin): an index of groups and a page per group (#/settings/<group>). The hub
// reads settings at start: what is saved takes effect after a restart (the bar at the top). A key from
// the environment wins over the database and is read-only here; the hub never returns secret values.
// The model, speech and search are on Providers, Home Assistant and Spotify on Integrations.

function GroupPage({ group, keys, restart, database, onSaved }: {
  group: string; keys: SettingKey[]; restart: boolean; database?: string; onSaved: () => void;
}) {
  const toast = useToast();
  const meta = SETTINGS_GROUPS.find((g) => g.id === group);
  const title = meta?.title ?? group;
  const save = async (body: SettingsSaveBody) => {
    const r = await api.settingsSave(body);
    // The address changed: the stored secret does not move to it, it has to be entered again.
    if (r.cleared?.length) toast(`Адрес сменился, секреты стёрты: ${r.cleared.join(", ")} — введите заново`, "error");
    onSaved();
    return "Сохранено: заработает после перезапуска хаба";
  };
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["settings", group], title)} title={title} sub={meta?.hint} />
      <RestartBar pending={restart} />
      {group === "stations" && <StationRegistry />}
      {keys.length > 0 && (
        <div className={group === "stations" ? "section-gap narrow" : "narrow"}>
          <SettingsSection title={group === "stations" ? "Настройки станций" : "Настройки"} keys={keys} save={save}
            hint={group === "bootstrap" ? <>Задаются только окружением деплоя: они нужны до того, как хаб откроет базу{database && <> (<code>{database}</code>)</>}.</> : undefined} />
        </div>
      )}
    </div>
  );
}

export function SettingsPage({ parts }: { parts: string[] }) {
  const poll = usePoll(["settings"], (s) => api.settings(s), 0);
  const p = settingsPage(parts);
  const keys = useMemo(() => settingsPageKeys(poll.data?.keys ?? []), [poll.data]);
  const groups = useMemo(() => settingsGroups(keys), [keys]);

  if (p.page === "group") {
    const g = groups.find((x) => x.id === p.group);
    if (!poll.data) {
      return (
        <div className="page">
          <PageHeader trail={breadcrumbs(parts)} title={SETTINGS_GROUPS.find((x) => x.id === p.group)?.title ?? p.group} />
          {poll.error ? <ErrorBox error={poll.error} onRetry={poll.refresh} /> : <Empty>Загружаю настройки…</Empty>}
        </div>
      );
    }
    if (g || p.group === "stations") {
      return <GroupPage key={p.group} group={p.group} keys={g?.keys ?? []} restart={poll.data.restart_pending}
        database={poll.data.database} onSaved={poll.refresh} />;
    }
  }
  if (p.page !== "index") {
    return (
      <div className="page">
        <PageHeader trail={breadcrumbs(parts)} title="Нет такой страницы" />
        <Empty>Такой группы настроек нет. <a href="#/settings">К настройкам</a></Empty>
      </div>
    );
  }
  return (
    <div className="page">
      <PageHeader title="Настройки" sub={poll.data && <>База: <code>{poll.data.database}</code></>} />
      {poll.data?.restart_pending && <RestartBar pending />}
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!poll.data && poll.loading && <Empty>Загружаю настройки…</Empty>}
      {poll.data && (
        <Card>
          <NavList label="Группы настроек" items={groups.map((g) => ({ key: g.id, href: g.href, title: g.title, kind: g.hint, summary: groupSummary(g) }))} />
        </Card>
      )}
      <Card title="На своих страницах" className="section-gap">
        <NavList label="Другие страницы" items={[
          { key: "providers", href: "#/providers", title: "Провайдеры", summary: "Модель, распознавание, синтез и веб-поиск" },
          { key: "integrations", href: "#/integrations", title: "Интеграции", summary: "Home Assistant и MQTT, Spotify, MCP-серверы" },
        ]} />
      </Card>
    </div>
  );
}
