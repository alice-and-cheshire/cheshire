import { Card, Empty, ErrorBox, Prop } from "../../components/common";
import { PageHeader } from "../../components/PageHeader";
import { SettingsSection } from "../../components/SettingField";
import { usePoll } from "../../lib/hooks";
import { breadcrumbs } from "../../lib/nav";
import { githubRow, reportsSummary } from "../../lib/reports";
import { reportsApi } from "../../api/reports";
import { useIntegrationSettings, useKeys } from "./data";

// GitHub: where complaints go («Алиса, пожалуйся разработчикам…», «Сообщить о проблеме» on a turn page).
// The hub reads these keys at every report: a saved token works for the next complaint, no restart.

const TOKEN = ["CHESHIRE_GITHUB_TOKEN"];
const ISSUES = ["CHESHIRE_ISSUES_REPO", "CHESHIRE_ISSUES_LABELS", "CHESHIRE_ISSUES_REVIEW"];

export function GitHubPage() {
  const settings = useIntegrationSettings();
  const token = useKeys(settings.pick, TOKEN);
  const issues = useKeys(settings.pick, ISSUES);
  const list = usePoll(["reports"], (s) => reportsApi.list(s), 0);
  const row = githubRow(settings.keys);
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["integrations", "github"])} title="GitHub" status={row.status}
        sub="Жалобы на работу колонок («Алиса, пожалуйся разработчикам, что…») хаб превращает в задачи (issues) проекта на GitHub: собирает последние разговоры этой колонки, убирает личное и просит модель описать проблему по-английски." />
      {settings.error && !settings.data && <ErrorBox error={settings.error} onRetry={settings.refresh} />}
      <div className="page-grid">
        <Card title="Что уходит на GitHub">
          <dl className="props">
            <Prop label="Сейчас">{row.summary}</Prop>
            <Prop label="Жалобы">{list.data ? <a href="#/reports">{reportsSummary(list.data.reports)}</a> : <span className="muted">—</span>}</Prop>
          </dl>
          <p className="muted small">
            Задача публичная. Перед отправкой хаб заменяет имена людей и пользователей, названия колонок, комнат и устройств
            Home Assistant на метки (person-1, room-1, light.entity-1), убирает адреса, телефоны, почту, IP, ссылки и ключи — и
            делает это ещё раз над текстом модели. Личные разговоры (память о человеке) не попадают в жалобу совсем.
          </p>
        </Card>
        {settings.data ? (
          <div className="stack-lg">
            <SettingsSection title="Токен" keys={token} save={settings.save}
              hint={<>Fine-grained personal access token: Repository access — только репозиторий задач, Permissions → Repository →
                Issues: Read and write (Metadata: Read добавится сам). Он работает для репозитория своего аккаунта или организации;
                для чужого публичного (по умолчанию — сам проект Cheshire) нужен classic token со scope <code>public_repo</code>.
                Без токена жалобы не принимаются. Действует сразу, без перезапуска.</>} />
            <SettingsSection title="Задачи" keys={issues} save={settings.save}
              hint="Метки, которых нет в репозитории или которые токену нельзя ставить, хаб отбрасывает. С проверкой жалоба ждёт на странице «Жалобы», пока администратор её не прочтёт и не отправит." />
          </div>
        ) : !settings.error && <Empty>Загружаю настройки…</Empty>}
      </div>
    </div>
  );
}
