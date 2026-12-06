import { api } from "../../api/client";
import { Card, Chip, Empty, ErrorBox } from "../../components/common";
import { PageHeader } from "../../components/PageHeader";
import { RestartBar } from "../../components/RestartBar";
import { SettingsSection } from "../../components/SettingField";
import { AccountsCard } from "../../components/SpotifyAccounts";
import { useApp } from "../../context";
import { usePoll } from "../../lib/hooks";
import { spotifyRow } from "../../lib/integrations";
import { breadcrumbs } from "../../lib/nav";
import { useIntegrationSettings, useKeys } from "./data";

// Spotify: accounts (people may have their own, one is the default), the Soloist chains in Spotify
// Connect and their stream (from the hub overview), the app keys and Soloist's. The hub reads the keys at start:
// after a change, a restart, then linking. The linking callback is the hub's public URL
// (CHESHIRE_PUBLIC_URL, the Settings page) + /spotify/callback.

const APP = ["SPOTIFY_CLIENT_ID", "SPOTIFY_CLIENT_SECRET"];
const SOLOIST = ["SOLOIST_API_KEY"];

const fmtCount = (n?: number) => (n === undefined ? "—" : n.toLocaleString("ru-RU"));

export function SpotifyPage() {
  const { overview, stationName } = useApp();
  const sp = overview?.spotify;
  const settings = useIntegrationSettings();
  const app = useKeys(settings.pick, APP);
  const soloist = useKeys(settings.pick, SOLOIST);
  const row = spotifyRow(sp);
  const streams = sp?.streams ?? [];
  // People, to choose whose account it is (names from People).
  const voices = usePoll(["voices"], (sig) => api.voices(sig), 0);
  const people = (voices.data?.profiles ?? []).map((p) => ({ id: p.id, name: p.name }));
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["integrations", "spotify"])} title="Spotify" status={row.status}
        sub="Музыка на станциях: колонки видны в Spotify Connect, звук идёт через Soloist (нужен Premium). Узнанный голос слушает свой аккаунт, остальные — аккаунт по умолчанию." />
      {settings.data && <RestartBar pending={settings.restart} idle="Ключи Spotify и Soloist хаб читает при старте: после правки — перезапуск, затем привязка." />}
      {settings.error && !settings.data && <ErrorBox error={settings.error} onRetry={settings.refresh} />}
      {!sp?.configured ? (
        <Card title="Аккаунты"><p className="muted small">Музыка выключена: нет ключей приложения Spotify, публичного адреса хаба (CHESHIRE_PUBLIC_URL) или Soloist в образе.</p></Card>
      ) : <AccountsCard people={people} />}
      <div className="page-grid">
        <div className="stack-lg">
          <Card title="Колонки в Connect" extra={<Chip tone="muted">{streams.length}</Chip>}>
            {streams.length === 0 ? <p className="muted small">Колонок в Spotify Connect нет{sp?.linked ? "" : ": сначала привяжите аккаунт"}.</p> : (
              <div className="scroll-x">
                <table className="table compact">
                  <thead><tr><th>Устройство</th><th>Станция</th><th>Soloist</th><th>Сейчас</th><th className="num">Кадры</th><th className="num">Перезапуски</th></tr></thead>
                  <tbody>
                    {streams.map((s) => (
                      <tr key={`${s.device_id}/${s.account_id ?? ""}/${s.personal ? "p" : "s"}`}>
                        <td className="small">{s.device || stationName(s.device_id)}{s.personal && <> <Chip tone="muted" title="личное устройство аккаунта: играет туда, где попросили">личное</Chip></>}</td>
                        <td>{s.device_id ? <a href={`#/diag/${encodeURIComponent(s.device_id)}`}>{stationName(s.device_id)}</a> : <span className="muted">—</span>}</td>
                        <td><Chip tone={s.running ? "ok" : "muted"}>{s.running ? "поток идёт" : "ждёт"}</Chip></td>
                        <td className="small">{s.playing || <span className="muted">—</span>}</td>
                        <td className="num" title="отправлено / потеряно">
                          {fmtCount(s.frames_sent)}
                          {(s.frames_dropped ?? 0) > 0 && <span className="muted"> / {fmtCount(s.frames_dropped)}</span>}
                        </td>
                        <td className={`num${(s.restarts ?? 0) > 0 ? " lvl-warn" : ""}`}>{fmtCount(s.restarts)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        </div>
        {settings.data ? (
          <div className="stack-lg">
            <SettingsSection title="Приложение Spotify" keys={app} save={settings.save}
              hint={`Ключи из Spotify Developer Dashboard. В Redirect URIs приложения — публичный адрес хаба (CHESHIRE_PUBLIC_URL, «Настройки» → «Вход») + /spotify/callback, обычно ${location.origin}/spotify/callback.`} />
            <SettingsSection title="Soloist" keys={soloist} save={settings.save} />
          </div>
        ) : !settings.error && <Empty>Загружаю настройки…</Empty>}
      </div>
    </div>
  );
}
