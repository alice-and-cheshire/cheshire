import { providersApi, type ProviderSelfTest } from "../api/providers";
import { Card, Empty, ErrorBox } from "../components/common";
import { NavList, PageHeader } from "../components/PageHeader";
import { RestartBar } from "../components/RestartBar";
import { useApp } from "../context";
import { usePoll } from "../lib/hooks";
import { breadcrumbs, providerPage } from "../lib/nav";
import { providerRows } from "../lib/providerRows";
import { ProviderPage } from "./providers/ProviderPage";

// Providers (admin, docs/providers.md): model, recognition, synthesis and web search,
// an index with a row for each and a page for each (#/providers/<kind>). The values are the hub's
// environment over the store: what the environment sets is read-only here (to move it into the database:
// cheshire-hub settings import-env). API keys are write-only. The hub reads settings at start.

export function ProvidersPage({ parts }: { parts: string[] }) {
  const poll = usePoll(["providers"], (s) => providersApi.get(s), 0);
  const { overview } = useApp();
  const st = overview?.hub?.selftest as ProviderSelfTest | undefined;
  const view = poll.data;
  const p = providerPage(parts);
  const trail = breadcrumbs(parts);

  if (p.page === "unknown") {
    return (
      <div className="page">
        <PageHeader trail={trail} title="Нет такой страницы" />
        <Empty>Такого провайдера нет. <a href="#/providers">К провайдерам</a></Empty>
      </div>
    );
  }
  if (!view) {
    return (
      <div className="page">
        <PageHeader trail={trail} title={p.page === "kind" ? trail[trail.length - 1]!.label : "Провайдеры"} />
        {poll.error ? <ErrorBox error={poll.error} onRetry={poll.refresh} /> : <Empty>Загружаю…</Empty>}
      </div>
    );
  }
  if (p.page === "kind") return <ProviderPage kind={p.kind} view={view} st={st} onSaved={poll.refresh} />;

  const rows = providerRows(view, st);
  const missing = rows.filter((r) => r.status === "unset" && r.kind !== "search");
  return (
    <div className="page">
      <PageHeader title="Провайдеры" sub="Кто отвечает на ходы, распознаёт и синтезирует речь, и где агент ищет свежее." />
      {missing.length > 0 && (
        <div className="banner" role="alert">
          <span>
            <strong>Не настроено</strong>: {missing.map((r) => r.title.toLowerCase()).join(", ")}. Пока провайдера нет, колонки отвечают
            запасными фразами.
          </span>
        </div>
      )}
      {view.restart_required && <RestartBar pending />}
      {view.error && <ErrorBox error={new Error(`Сохранённые настройки не разбираются: ${view.error}`)} />}
      <Card>
        <NavList label="Провайдеры" items={rows.map((r) => ({ key: r.kind, href: r.href, title: r.title, summary: r.choice, status: r.status, detail: r.detail }))} />
      </Card>
      {!view.writable && (
        <p className="muted small">
          Хранилища настроек нет: здесь можно посмотреть и проверить провайдеров, а менять — переменными окружения хаба (docs/providers.md).
        </p>
      )}
    </div>
  );
}
