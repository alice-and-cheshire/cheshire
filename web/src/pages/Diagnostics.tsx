import { useMemo } from "react";
import { api } from "../api/client";
import type { AudioStats, Counters, Station, Telemetry } from "../api/types";
import { Card, Empty, ErrorBox, RelTime } from "../components/common";
import { DisplayForm } from "../components/controls";
import { LineChart, type ChartSeries } from "../components/LineChart";
import { ModelChips, StateIndicator } from "../components/StationCard";
import { useApp } from "../context";
import { fmtAbs, fmtBytes, fmtDuration, fmtNum } from "../lib/format";
import { fmtMicHealth } from "../lib/health";
import { usePoll } from "../lib/hooks";
import { hasDisplay, platformLabel } from "../lib/labels";
import { href } from "../lib/router";
import { frame } from "../lib/series";

export const RANGES = [
  { minutes: 15, label: "15 мин" },
  { minutes: 60, label: "1 ч" },
  { minutes: 360, label: "6 ч" },
  { minutes: 1440, label: "24 ч" },
] as const;
const HISTORY_REFRESH_MS = 30_000;

function Charts({ st, minutes }: { st: Station; minutes: number }) {
  const poll = usePoll(["history", st.device_id, minutes], (s) => api.history(st.device_id, minutes, s), HISTORY_REFRESH_MS);
  const to = poll.at ?? 0; // charts exist only with data, and with data there is an answer time
  const from = to - minutes * 60_000;
  const charts = useMemo(() => {
    if (!poll.data) return null;
    const f = frame(poll.data.points);
    const s = (label: string, values: ChartSeries["values"], slot: 1 | 2 | 3, agg?: ChartSeries["agg"]): ChartSeries => ({ label, values, slot, agg });
    const MB = 1 / 2 ** 20;
    const list = [
      { title: "Wi‑Fi RSSI, dBm", series: [s("RSSI", f.pick("wifi_rssi_dbm"), 1)], fmt: (v: number) => fmtNum(v, 0), warn: -67 },
      { title: "Wi‑Fi скорость, Мбит/с", series: [s("TX", f.pick("wifi_tx_mbps"), 1), s("RX", f.pick("wifi_rx_mbps"), 2)], yMin: 0 },
      { title: "TX ретраи / сбои в минуту", series: [s("ретраи", f.rate("wifi_tx_retries"), 1), s("сбои", f.rate("wifi_tx_failed"), 2)], yMin: 0 },
      { title: "CPU, %", series: [s("CPU", f.pick("cpu_percent"), 1, "max")], yMin: 0, warn: 70, fmt: (v: number) => fmtNum(v, 0) },
      { title: "Load average", series: [s("load", f.pick("cpu_load"), 1)], yMin: 0 },
      { title: "Температура SoC, °C", series: [s("SoC", f.pick("soc_temp_c"), 1)], warn: 65 },
      { title: "Доступная память, МБ", series: [s("память", f.pick("mem_available_bytes", MB), 1)], yMin: 0, fmt: (v: number) => fmtNum(v, 0) },
      { title: "Микрофон: RMS / шум / AEC", series: [s("mic", f.pick("mic_rms"), 1, "max"), s("шум", f.pick("noise_floor"), 2), s("AEC", f.pick("aec_rms"), 3)], yMin: 0, fmt: (v: number) => fmtNum(v, 0) },
      { title: "Тик audiod, макс. мс", series: [s("тик", f.pick("tick_max_ms"), 1, "max")], yMin: 0, warn: 80, fmt: (v: number) => fmtNum(v, 0) },
      { title: "Xruns / потерянные куски в минуту", series: [s("xruns", f.rate("xruns"), 1, "max"), s("потери", f.rate("lost_chunks"), 2, "max")], yMin: 0, fmt: (v: number) => fmtNum(v, 2) },
    ];
    if (st.platform === "cucumber" || f.pick("illuminance_lux").some((v) => v !== null)) {
      list.push({ title: "Освещённость, лк", series: [s("лк", f.pick("illuminance_lux"), 1)], yMin: 0, fmt: (v: number) => fmtNum(v, 0) });
    }
    return { times: f.times, list, count: poll.data.points.length };
  }, [poll.data, st.platform]);

  return (
    <section aria-label="Графики">
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!charts && poll.loading && <Empty>Загружаю историю…</Empty>}
      {charts && charts.count === 0 && <Empty>Хаб не накопил снимков за этот период (история — в памяти хаба, до 24 ч).</Empty>}
      {charts && charts.count > 0 && (
        <div className="chart-grid">
          {charts.list.map((c) => (
            <LineChart key={c.title} title={c.title} times={charts.times} series={c.series} from={from} to={to} fmt={c.fmt} yMin={c.yMin} warn={c.warn} />
          ))}
        </div>
      )}
    </section>
  );
}

type Row = [string, string];

function telemetryRows(t: Telemetry): Row[] {
  const a: Partial<AudioStats> = t.audio ?? {}; // firmware without the audio engine
  const n = (v: number | undefined, d = 0, u = "") => fmtNum(v, d, u);
  const rows: Row[] = [
    ["Снимок", fmtAbs(t.at)],
    ["Wi‑Fi RSSI", n(t.wifi_rssi_dbm, 0, "dBm")],
    ["Wi‑Fi TX / RX", `${n(t.wifi_tx_mbps, 1)} / ${n(t.wifi_rx_mbps, 1)} Мбит/с`],
    ["TX ретраи / сбои", `${n(t.wifi_tx_retries)} / ${n(t.wifi_tx_failed)}`],
    ["Температура SoC", n(t.soc_temp_c, 1, "°C")],
    ["CPU / load", `${n(t.cpu_percent, 0, "%")} / ${n(t.cpu_load, 2)}`],
    ["Память доступна", fmtBytes(t.mem_available_bytes)],
    ["/data свободно", `${fmtBytes(t.data_free_bytes)} из ${fmtBytes(t.data_total_bytes)}`],
    ["Uptime cheshired / системы", `${fmtDuration(t.uptime_seconds)} / ${fmtDuration(t.system_uptime_seconds)}`],
    ["Освещённость", t.illuminance_present === false ? "нет датчика" : n(t.illuminance_lux, 0, "лк")],
    ["Переподключения к хабу", n(t.hub_reconnects)],
    ["Рестарты audiod", n(t.audiod_restarts)],
    ["Потери uplink / логов", `${n(t.uplink_dropped)} / ${n(t.logs_dropped)}`],
  ];
  if (t.audio) {
    rows.push(
      ["Audio запущен", fmtAbs(a.started_at)],
      ["Куски в секунду", n(a.chunks_per_sec, 1)],
      ["Xruns / потеряно / backlog max", `${n(a.xruns)} / ${n(a.lost_chunks)} / ${n(a.backlog_max)}`],
      ["Тик avg / max", `${n(a.tick_avg_ms, 1)} / ${n(a.tick_max_ms, 1)} мс`],
      ["VQE / spotter / stopword", `${n(a.vqe_ms, 1)} / ${n(a.spotter_ms, 1)} / ${n(a.stopword_ms, 1)} мс`],
      ["RMS mic / speaker / AEC / шум", `${n(a.mic_rms)} / ${n(a.speaker_rms)} / ${n(a.aec_rms)} / ${n(a.noise_floor)}`],
      ["Микрофоны", a.mic_health ? `${fmtMicHealth(a.mic_health)} · ${a.mic_health.map((x) => fmtNum(x, 2)).join(" · ")}` : "—"],
      ["Несущая / heals", `${a.carrier_alive === undefined ? "—" : a.carrier_alive ? "жива" : "нет"} / ${n(a.heals)}`],
      ["Spotter отправлено / сброшено", `${n(a.spotter_submitted)} / ${n(a.spotter_dropped)}`],
      ["Stopword отправлено / сброшено", `${n(a.stopword_submitted)} / ${n(a.stopword_dropped)}`],
      ["Emit сброшено", n(a.emit_dropped)],
      ["Перебивания", n(a.interruptions)],
      ["Потоки: активные / снятые", `${n(a.active_streams)} / ${n(a.streams_reaped)}`],
      ["Воспроизведение: ошибки / underruns", `${n(a.playback_errors)} / ${n(a.playback_underruns)}`],
      ["RNNT: декодов / сбоев / последний", `${n(a.rnnt_decodes)} / ${n(a.rnnt_failures)} / ${n(a.rnnt_last_ms, 0, "мс")}`],
      ["Последний DoA", n(a.doa_last_deg, 0, "°")],
      ["Отпечаток: всего / сбоев / последний", `${n(a.voiceprints)} / ${n(a.voiceprint_failures)} / ${n(a.voiceprint_last_ms, 0, "мс")}`],
      ["Возраст и пол: оценок / сбоев", `${n(a.speaker_traits)} / ${n(a.speaker_traits_failures)}`],
      ["Контр-активация: оценок / сбоев / последняя", `${n(a.ca_scores)} / ${n(a.ca_failures)} / ${n(a.ca_last_score, 2)}`],
      ["Шумодав: ходов / сбоев / тик", `${n(a.nr_turns)} / ${n(a.nr_failures)} / ${n(a.nr_tick_ms, 1, "мс")}`],
      ["Ультразвук 18-23 / 23-30 / 30-45 кГц", a.ultrasound_band_db?.length
        ? `${a.ultrasound_band_db.map((x) => fmtNum(x, 0)).join(" / ")} дБ · ${a.ultrasound_peak_hz ? `пик ${fmtNum(a.ultrasound_peak_hz / 1000, 1)} кГц` : "без тона"} · окон с тоном ${n(a.ultrasound_tone_windows)}`
        : "—"],
    );
  }
  return rows;
}

function CounterTable({ title, counters }: { title: string; counters?: Counters }) {
  const entries = Object.entries(counters ?? {}).sort((a, b) => b[1] - a[1]);
  return (
    <div className="counter-table">
      <h3>{title}</h3>
      {entries.length === 0 ? (
        <p className="muted small">—</p>
      ) : (
        <table className="table compact">
          <tbody>
            {entries.map(([k, v]) => (
              <tr key={k}><td>{k}</td><td className="num">{fmtNum(v, 0)}</td></tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

function TelemetryCard({ st }: { st: Station }) {
  const t = st.telemetry;
  if (!t) return <Card title="Телеметрия"><p className="muted">Станция ещё не присылала телеметрию.</p></Card>;
  const a = t.audio;
  return (
    <>
      <Card title="Телеметрия" extra={<span className="muted small">снимок <RelTime at={t.at} /></span>}>
        <table className="table kv">
          <tbody>
            {telemetryRows(t).map(([k, v]) => (
              <tr key={k}><th scope="row">{k}</th><td>{v}</td></tr>
            ))}
          </tbody>
        </table>
      </Card>
      <Card title="Процессы">
        {t.processes?.length ? (
          <div className="scroll-x">
            <table className="table">
              <thead><tr><th>Процесс</th><th className="num">RSS</th><th className="num">CPU</th><th className="num">Потоки</th><th className="num">Uptime</th></tr></thead>
              <tbody>
                {t.processes.map((p) => (
                  <tr key={p.name}>
                    <td><code>{p.name}</code></td>
                    <td className="num">{fmtBytes(p.rss_bytes)}</td>
                    <td className="num">{fmtNum(p.cpu_percent, 1, "%")}</td>
                    <td className="num">{fmtNum(p.threads, 0)}</td>
                    <td className="num">{fmtDuration(p.uptime_seconds)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : <p className="muted">—</p>}
      </Card>
      {a && (
        <Card title="Счётчики audiod" className="span-2">
          <div className="counter-grid">
            <CounterTable title="Wake" counters={a.wakes} />
            <CounterTable title="Первая ступень wake" counters={a.wake_subhits} />
            <CounterTable title="Конец хода" counters={a.turn_ends} />
            <CounterTable title="Голосовые команды" counters={a.voice_commands} />
            <CounterTable title="Сбои" counters={a.faults} />
            <CounterTable title="Отклонённые wake" counters={a.wake_rejections} />
          </div>
        </Card>
      )}
    </>
  );
}

export function DiagnosticsPage({ deviceId, query }: { deviceId?: string; query: URLSearchParams }) {
  const { stations, overview, error, refresh } = useApp();
  const minutes = Number(query.get("m")) || 60;
  const st = stations.find((s) => s.device_id === deviceId) ?? stations[0];
  return (
    <div className="page">
      <div className="page-heading">
        <h1>Диагностика</h1>
      </div>
      {!overview && error && <ErrorBox error={error} onRetry={refresh} />}
      {overview && !st && <Empty>Нет станций для диагностики.</Empty>}
      {st && (
        <>
          <div className="toolbar">
            <nav className="segmented" aria-label="Станция">
              {stations.map((s) => (
                <a key={s.device_id} href={href(["diag", s.device_id], { m: String(minutes) })} aria-current={s.device_id === st.device_id ? "page" : undefined}>
                  {s.name || s.device_id}
                </a>
              ))}
            </nav>
            <nav className="segmented" aria-label="Период">
              {RANGES.map((r) => (
                <a key={r.minutes} href={href(["diag", st.device_id], { m: String(r.minutes) })} aria-current={r.minutes === minutes ? "true" : undefined}>
                  {r.label}
                </a>
              ))}
            </nav>
          </div>
          <div className="diag-head">
            <StateIndicator state={st.state} online={st.online} />
            <span className="muted small">{platformLabel(st.platform)} · <code>{st.device_id}</code> · прошивка {st.firmware ?? "—"}</span>
          </div>
          <Charts key={`${st.device_id}-${minutes}`} st={st} minutes={minutes} />
          <div className="detail-grid">
            <TelemetryCard st={st} />
            {st.models && st.models.length > 0 && (
              <Card title="Модели" className="span-2"><ModelChips models={st.models} /></Card>
            )}
            {hasDisplay(st.platform) && (
              <Card title="Дисплей"><DisplayForm key={st.device_id} station={st} /></Card>
            )}
          </div>
        </>
      )}
    </div>
  );
}
