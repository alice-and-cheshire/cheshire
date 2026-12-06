import { useState } from "react";
import { api } from "../api/client";
import { Empty, ErrorBox, RelTime } from "../components/common";
import { useApp } from "../context";
import { fmtAbs, fmtWhen } from "../lib/format";
import { useNow, usePoll } from "../lib/hooks";
import { href, replaceRoute } from "../lib/router";

const LOGS_REFRESH_MS = 10_000;
const LOGS_LIMIT = 500;

export function LogsPage({ query }: { query: URLSearchParams }) {
  const { stations, stationName } = useApp();
  const device = query.get("station") ?? "";
  const level = query.get("level") === "ERROR" ? "ERROR" : "WARN";
  const [text, setText] = useState("");
  const now = useNow(60_000);
  const poll = usePoll(["logs", device, level], (s) => api.logs({ device_id: device, level, limit: LOGS_LIMIT }, s), LOGS_REFRESH_MS);
  const needle = text.trim().toLowerCase();
  const lines = (poll.data?.lines ?? []).filter((l) => !needle || `${l.process ?? ""} ${l.text}`.toLowerCase().includes(needle));
  const setFilter = (patch: Record<string, string>) =>
    replaceRoute(href(["logs"], { station: device, level: level === "ERROR" ? "ERROR" : undefined, ...patch }));

  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <h1>Логи станций</h1>
          <p className="muted small">
            WARN и ERROR, которые станции переслали хабу; хаб держит последние 2000 строк в памяти.
            {poll.at && <> Обновлено <RelTime at={new Date(poll.at).toISOString()} />.</>}
          </p>
        </div>
      </div>
      <form className="filters" role="search" onSubmit={(e) => e.preventDefault()}>
        <label>
          Станция
          <select value={device} onChange={(e) => setFilter({ station: e.target.value })}>
            <option value="">все</option>
            {stations.map((s) => <option key={s.device_id} value={s.device_id}>{s.name || s.device_id}</option>)}
          </select>
        </label>
        <label>
          Уровень
          <select value={level} onChange={(e) => setFilter({ level: e.target.value === "ERROR" ? "ERROR" : "" })}>
            <option value="WARN">WARN и ERROR</option>
            <option value="ERROR">только ERROR</option>
          </select>
        </label>
        <label className="grow">
          Текст
          <input type="search" placeholder="процесс или сообщение" value={text} onChange={(e) => setText(e.target.value)} />
        </label>
      </form>
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!poll.data && poll.loading && <Empty>Загружаю логи…</Empty>}
      {poll.data && lines.length === 0 && <Empty>{needle || device || level === "ERROR" ? "Под фильтр ничего не попало." : "Станции не присылали предупреждений."}</Empty>}
      {lines.length > 0 && (
        <ol className="log-list">
          {lines.map((l, i) => (
            <li key={`${l.at}-${l.device_id}-${i}`} className={`log-line lvl-${l.level === "ERROR" ? "bad" : "warn"}`}>
              <time dateTime={l.at} title={`${fmtAbs(l.at)} (Берлин)`}>{fmtWhen(l.at, now, true)}</time>
              <span className={`level ${l.level === "ERROR" ? "error" : "warn"}`}>{l.level ?? "?"}</span>
              <span className="log-station">{stationName(l.device_id, l.station)}</span>
              {l.process && <code className="log-proc">{l.process}</code>}
              <span className="log-text">{l.text}</span>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}
