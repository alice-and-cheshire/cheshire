import { useState } from "react";
import { ApiError, api, turnAudioURL } from "../api/client";
import type { Timings, ToolCall, Turn } from "../api/types";
import { Card, Chip, CopyButton, Empty, ErrorBox, Prop, RelTime } from "../components/common";
import { useApp } from "../context";
import { fmtAbs, fmtBytes, fmtMs, fmtNum } from "../lib/format";
import { usePoll } from "../lib/hooks";
import { childModeLabel, fallbackLabel, routeLabel, routeTone, startLabel, traitsLabel } from "../lib/labels";
import { href } from "../lib/router";
import { waterfall } from "../lib/waterfall";
import { ReportTurnButton } from "./Reports";
import { turnsBackHref } from "./Turns";

function Waterfall({ timings }: { timings: Timings }) {
  const w = waterfall(timings);
  if (!w.rows.length) return <p className="muted">Хаб не сообщил тайминги.</p>;
  const pos = (ms: number) => `${((ms - w.from) / (w.to - w.from)) * 100}%`;
  return (
    <div className="waterfall" role="table" aria-label="Тайминги хода">
      {w.rows.map((r) => (
        <div key={r.key} className="wf-row" role="row">
          <span className="wf-label" role="rowheader">{r.label}</span>
          <span className="wf-track" role="cell">
            {r.kind === "bar" ? (
              <span className={`wf-bar wf-${r.key}`} style={{ left: pos(r.start), width: `calc(${pos(r.end)} - ${pos(r.start)})` }} />
            ) : (
              <span className={`wf-mark wf-${r.key}`} style={{ left: pos(r.end) }} />
            )}
            <span className="wf-zero" style={{ left: pos(0) }} />
          </span>
          <span className="wf-value num" role="cell">{fmtMs(r.value)}</span>
        </div>
      ))}
      <p className="muted small">Ноль — конец фразы (сработал детектор конца речи); слева — сама фраза.</p>
    </div>
  );
}

function pretty(v: unknown): string {
  if (typeof v === "string") {
    try {
      return JSON.stringify(JSON.parse(v), null, 2);
    } catch {
      return v;
    }
  }
  return JSON.stringify(v, null, 2);
}

function ToolRow({ tool }: { tool: ToolCall }) {
  return (
    <details className={`tool${tool.error ? " failed" : ""}`}>
      <summary>
        <code>{tool.name}</code>
        <span className="num muted">{fmtMs(tool.ms)}</span>
        {tool.error && <span className="error-text">{tool.error}</span>}
      </summary>
      <div className="tool-body">
        <div>
          <h4>Аргументы</h4>
          <pre>{tool.args === undefined ? "—" : pretty(tool.args)}</pre>
        </div>
        <div>
          <h4>Результат</h4>
          <pre>{tool.result ? pretty(tool.result) : "—"}</pre>
        </div>
      </div>
    </details>
  );
}

function Audio({ turn }: { turn: Turn }) {
  const [failed, setFailed] = useState(false);
  if (!turn.has_audio) return <p className="muted">Записи нет: хаб хранит аудио только последних 50 ходов, в журнал оно не пишется.</p>;
  if (failed) return <p className="muted">Запись уже вытеснена из памяти хаба.</p>;
  return (
    <div>
      <audio controls preload="none" src={turnAudioURL(turn.id)} onError={() => setFailed(true)} />
      {turn.audio_bytes !== undefined && <p className="muted small">{fmtBytes(turn.audio_bytes)}, Ogg — то, что услышал распознаватель.</p>}
    </div>
  );
}

export function TurnDetailPage({ id }: { id: string }) {
  const { stationName } = useApp();
  const poll = usePoll(["turn", id], (s) => api.turn(id, s), 0);
  const t = poll.data;
  const back = (
    <a className="back" href={turnsBackHref()}>
      ← Разговоры
    </a>
  );
  if (!t) {
    const notFound = poll.error instanceof ApiError && poll.error.status === 404;
    return (
      <div className="page">
        {back}
        {poll.loading && <Empty>Загружаю ход…</Empty>}
        {notFound && <Empty>Ход {id} не найден — возможно, он был только в памяти хаба и вытеснен.</Empty>}
        {poll.error && !notFound && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      </div>
    );
  }
  const tone = routeTone(t.route, t.error);
  const hidden = t.private ? <span className="muted">личное — не сохраняется</span> : null;
  const cleaned = !t.private && (t.stt_text ?? "") !== (t.text ?? "");
  return (
    <div className="page turn-detail">
      {back}
      <div className="page-heading">
        <div>
          <h1>
            {stationName(t.device_id, t.station)} · <RelTime at={t.at} />
          </h1>
          <p className="muted small">
            {fmtAbs(t.at)} (Берлин) · {t.room && <>{t.room} · </>}прошивка {t.firmware ?? "—"} · <code>{t.id}</code>
          </p>
        </div>
        <div className="chips">
          <Chip tone={tone === "bad" ? "bad" : tone === "muted" ? "muted" : "info"}>{routeLabel(t.route)}</Chip>
          {t.outcome && <Chip tone={t.outcome === "ok" ? "ok" : "muted"}>{t.outcome}</Chip>}
          {t.child_mode && <Chip tone="accent" title={childModeLabel(t.child_mode)}>детский режим</Chip>}
          {t.private && <Chip tone="muted" title="ход про память о человеке: текст, ответ и запись не сохраняются">личное</Chip>}
          <Chip>{fmtMs(t.timings?.total_ms)}</Chip>
        </div>
      </div>

      <div className="detail-grid">
        <Card title="Разговор" className="span-2">
          <div className="bubbles">
            <div className="bubble heard">
              <small>Услышано (STT{t.stt_backend ? `, ${t.stt_backend}` : ""})</small>
              {hidden ?? (t.stt_text || <span className="muted">∅ ничего не распознано</span>)}
            </div>
            {cleaned && (
              <div className="bubble cleaned">
                <small>Агенту (после чистки wake word)</small>
                {t.text || <span className="muted">∅</span>}
              </div>
            )}
            <div className="bubble answer">
              <small>Ответ</small>
              {hidden ?? (t.answer || <span className="muted">—</span>)}
            </div>
            {t.error && (
              <div className="bubble error" role="alert">
                <small>Ошибка</small>
                {t.error}
              </div>
            )}
          </div>
        </Card>

        <Card title="Тайминги" className="span-2">
          <Waterfall timings={t.timings ?? {}} />
        </Card>

        <Card title="Начало и конец">
          <dl className="props">
            <Prop label="Старт">{startLabel(t.start)}</Prop>
            <Prop label="Wake word">{t.wake_word ?? "—"}</Prop>
            <Prop label="Направление (DoA)">{t.doa_deg !== undefined ? `${fmtNum(t.doa_deg, 0)}°` : "—"}</Prop>
            <Prop label="Перебивание">{t.barge_in ? "да" : "нет"}</Prop>
            <Prop label="Конец">{t.end_reason ?? "—"}{t.end_detector && <span className="muted"> · {t.end_detector}</span>}</Prop>
            <Prop label="Продолжение">{t.followup ? `да, глубина ${t.followup_depth ?? 1}` : "нет"}</Prop>
            <Prop label="Кто говорил" title="узнавание по отпечатку голоса: сходство с лучшим профилем">
              {t.speaker ?? <span className="muted">{t.speaker_score !== undefined ? "не узнан" : "—"}</span>}
              {t.speaker_score !== undefined && <span className="muted"> · {fmtNum(t.speaker_score, 2)}</span>}
            </Prop>
            {t.traits && (
              <Prop label="Возраст и пол" title={`классификатор колонки по отпечатку этой реплики${t.traits.model ? ` (${t.traits.model})` : ""}`}>
                {traitsLabel(t.traits)}
                <span className="muted"> · ребёнок {fmtNum(t.traits.child_score, 2)} · женщина {fmtNum(t.traits.female_score, 2)}</span>
              </Prop>
            )}
            {t.child_mode && <Prop label="Детский режим" level="warn">{childModeLabel(t.child_mode)}</Prop>}
            {t.ca_score !== undefined && (
              <Prop label="Контр-активация" title="громкость и близость слова вызова; спор колонок решает она">{fmtNum(t.ca_score, 2)}</Prop>
            )}
            {t.speech_enhancement && (
              <Prop label="Шумодав" title="чем колонка обработала звук хода">{t.speech_enhancement}</Prop>
            )}
            {t.ultrasound && (
              <Prop label="Ультразвук" title="полосы 18-23, 23-30, 30-45 кГц относительно 2-8 кГц, последний отчёт станции">
                {(t.ultrasound.band_db ?? []).map((x) => fmtNum(x, 0)).join(" / ")} дБ
                <span className="muted"> · {t.ultrasound.peak_hz ? `пик ${fmtNum(t.ultrasound.peak_hz / 1000, 1)} кГц` : "без тона"}</span>
              </Prop>
            )}
            {t.tts_fallback && <Prop label="Без синтеза" level="warn">{fallbackLabel(t.tts_fallback)}</Prop>}
            {t.light && <Prop label="Свет">{t.light}</Prop>}
            {t.mood && <Prop label="Настроение">{t.mood}</Prop>}
          </dl>
        </Card>

        <Card title="Модели">
          <dl className="props">
            <Prop label="STT"><code className="wrap">{t.stt_model ?? t.stt_backend ?? "—"}</code></Prop>
            <Prop label="LLM">{t.model ?? "—"}{t.effort && <span className="muted"> · effort {t.effort}</span>}</Prop>
            {t.tokens && (
              <Prop label="Токены" title="вход (из них из кэша) / выход">
                {fmtNum(t.tokens.input, 0)}
                {t.tokens.cached !== undefined && <span className="muted"> ({fmtNum(t.tokens.cached, 0)} кэш)</span>} / {fmtNum(t.tokens.output, 0)}
              </Prop>
            )}
            {t.trace_id && (
              <Prop label="Trace ID">
                <code className="wrap">{t.trace_id}</code> <CopyButton text={t.trace_id} />
              </Prop>
            )}
          </dl>
        </Card>

        <Card title={`Инструменты${t.tools?.length ? ` · ${t.tools.length}` : ""}`} className="span-2">
          {t.tools?.length ? t.tools.map((x, i) => <ToolRow key={`${x.name}-${i}`} tool={x} />) : <p className="muted">Инструменты не вызывались.</p>}
        </Card>

        <Card title="Запись" className="span-2">
          <Audio turn={t} />
        </Card>
      </div>
      <p className="small">
        <a href={href(["turns"], { station: t.device_id })}>Все ходы станции {stationName(t.device_id, t.station)}</a>
      </p>
      {/* A private turn (personal memory) never goes into a report. */}
      {!t.private && <ReportTurnButton turnId={t.id} />}
    </div>
  );
}
