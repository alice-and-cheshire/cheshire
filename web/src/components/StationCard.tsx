import { useState } from "react";
import { api } from "../api/client";
import type { Model, Ringing, SpotifyStream, Station, Timer } from "../api/types";
import { DASH, fmtAbs, fmtCountdown, fmtMs, fmtNum } from "../lib/format";
import { modelLevel, stationHealth } from "../lib/health";
import { useNow } from "../lib/hooks";
import {
  hasDisplay, modelStateLabel, noiseLabel, platformLabel, routeLabel, stateLabel, timerKindLabel, updateStateLabel, weekdaysLabel,
} from "../lib/labels";
import { href } from "../lib/router";
import { Chip, RelTime } from "./common";
import { DisplayForm, VolumeControl } from "./controls";
import { useAction } from "./toast";

export function StateIndicator({ state, online }: { state?: string; online?: boolean }) {
  const s = online === false ? "offline" : state ?? "unknown";
  return (
    <span className={`state state-${s}`}>
      <span className="state-dot" aria-hidden="true" />
      {online === false ? "не в сети" : stateLabel(state)}
    </span>
  );
}

function Timers({ timers }: { timers: Timer[] }) {
  const now = useNow(1000);
  const sorted = [...timers].sort((a, b) => Date.parse(a.fires_at) - Date.parse(b.fires_at));
  return (
    <ul className="timers" aria-label="Таймеры">
      {sorted.map((t) => {
        const left = Date.parse(t.fires_at) - now;
        return (
          <li key={t.id} className={left < 60_000 ? "soon" : undefined}>
            <span className="timer-kind">{timerKindLabel(t.kind)}</span>
            {t.label && <span className="timer-label">«{t.label}»</span>}
            {t.owner && <span className="muted small" title="поставил(а) узнанным голосом">· {t.owner}</span>}
            {t.weekdays && t.weekdays.length > 0 && <span className="muted small">{weekdaysLabel(t.weekdays)}</span>}
            <span className="timer-left" title={`${fmtAbs(t.fires_at)} (Берлин)`}>
              {t.ringing ? "звонит" : left > 0 ? fmtCountdown(left) : "звенит"}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** What is ringing on the station: stop and snooze right from the UI. */
function RingingRow({ ringing, deviceId, name, busy, act }: {
  ringing: Ringing[];
  deviceId: string;
  name: string;
  busy: boolean;
  act: (fn: () => Promise<unknown>, ok: string) => void;
}) {
  const first = ringing[0]!;
  const what = `${timerKindLabel(first.kind)}${first.label ? ` «${first.label}»` : ""}`;
  return (
    <div className="ringing-row" role="alert">
      <span className="ringing-dot" aria-hidden="true" />
      <span>
        Звонит: <strong>{what}</strong>
        {first.owner && <span className="muted"> · {first.owner}</span>}
        {ringing.length > 1 && <span className="muted"> и ещё {ringing.length - 1}</span>}
        {first.snoozed && <span className="muted"> · после «отложить»</span>}
        {first.since && <> · <RelTime at={first.since} /></>}
      </span>
      <span className="ringing-actions">
        <button type="button" className="button small danger" disabled={busy}
          onClick={() => act(() => api.alarm({ device_id: deviceId, action: "stop" }), `${name}: звонок остановлен`)}>
          Стоп
        </button>
        <button type="button" className="button small" disabled={busy}
          onClick={() => act(() => api.alarm({ device_id: deviceId, action: "snooze" }), `${name}: отложено на 9 минут`)}>
          Отложить
        </button>
      </span>
    </div>
  );
}

export function ModelChips({ models }: { models: Model[] }) {
  return (
    <div className="chips" aria-label="Модели">
      {models.map((m) => (
        <Chip key={m.name} tone={modelLevel(m) === "ok" ? "ok" : modelLevel(m) === "bad" ? "bad" : "muted"} title={[m.family, modelStateLabel(m.state), m.detail].filter(Boolean).join(" · ")}>
          {m.name}
          {m.state !== "active" && <span className="chip-note">· {modelStateLabel(m.state)}</span>}
        </Chip>
      ))}
    </div>
  );
}

export function StationCard({ station: st, bundleVersion, stream, onChanged }: {
  station: Station;
  bundleVersion?: string;
  stream?: SpotifyStream;
  onChanged: () => void;
}) {
  const [showDisplay, setShowDisplay] = useState(false);
  const [run, busy] = useAction();
  const name = st.name || st.device_id;
  const online = st.online !== false;
  // Numbers the station did not send take no space as a tile with a dash.
  const health = stationHealth(st.telemetry).filter((h) => h.value !== DASH);
  const updatePending = st.update_state && st.update_state !== "idle";

  const act = (fn: () => Promise<unknown>, ok: string) => run(fn, ok).then((done) => done && onChanged());

  return (
    <article className={`card station-card${online ? "" : " offline"}`} aria-labelledby={`st-${st.device_id}`}>
      <header className="station-head">
        <div>
          <h2 id={`st-${st.device_id}`}>{name}</h2>
          <div className="sub">
            <span className="platform">{platformLabel(st.platform)}</span>
            {st.room && <span>{st.room}</span>}
          </div>
        </div>
        <StateIndicator state={st.state} online={st.online} />
      </header>

      <div className="station-meta">
        {online ? (
          <span>подключена <RelTime at={st.connected_since} /></span>
        ) : (
          <span>последний снимок <RelTime at={st.telemetry?.at ?? st.connected_since} /></span>
        )}
        <span title={st.boot_id ? `boot ${st.boot_id}` : undefined}>
          прошивка <strong>{st.firmware || "—"}</strong>
        </span>
        {st.muted && <Chip tone="warn">микрофон выключен</Chip>}
        {st.dnd?.on && <Chip tone="info" title={`громкость не выше ${st.dnd.volume_cap ?? 25}`}>не беспокоить</Chip>}
      </div>

      {st.ringing && st.ringing.length > 0 && (
        <RingingRow ringing={st.ringing} deviceId={st.device_id} name={name} busy={busy || !online} act={act} />
      )}

      {st.outdated && (
        <div className="update-row">
          <span>
            Есть прошивка <strong>{bundleVersion || "новее"}</strong>
            {updatePending && <> · {updateStateLabel(st.update_state)}</>}
            {st.update_offered_at && <> · <RelTime at={st.update_offered_at} prefix={updatePending ? "" : "предложено"} /></>}
          </span>
          <button type="button" className="button small primary" disabled={busy || !online}
            onClick={() => act(() => api.update({ device_id: st.device_id }), `${name}: обновление предложено`)}>
            Обновить
          </button>
        </div>
      )}

      <VolumeControl station={st} onSent={onChanged} />

      {st.dnd && (
        <label className="check dnd-toggle" title="уведомления и объявления молчат, громкость не выше потолка; будильники звучат">
          <input type="checkbox" checked={Boolean(st.dnd.on)} disabled={busy || !online}
            onChange={(e) => {
              const on = e.currentTarget.checked;
              act(() => api.dnd({ device_id: st.device_id, on }), `${name}: «не беспокоить» ${on ? "включён" : "выключен"}`);
            }} />
          Не беспокоить
          {st.dnd.schedule && <span className="muted small"> · по расписанию {st.dnd.schedule}</span>}
        </label>
      )}

      <div className="actions">
        <button type="button" className="button danger" disabled={busy || !online}
          onClick={() => act(() => api.stop({ device_id: st.device_id }), `${name}: остановлено`)}>
          Стоп
        </button>
        <button type="button" className="button" disabled={busy || !online || st.muted}
          title={st.muted ? "микрофон выключен на станции" : "открыть микрофон без wake word"}
          onClick={() => act(() => api.listen({ device_id: st.device_id }), `${name}: слушает`)}>
          Слушать
        </button>
        {hasDisplay(st.platform) && (
          <button type="button" className="button" aria-expanded={showDisplay} onClick={() => setShowDisplay((v) => !v)}>
            Показать текст
          </button>
        )}
      </div>
      {showDisplay && hasDisplay(st.platform) && <DisplayForm station={st} compact />}

      {(st.noise || st.sleep_at) && (
        <div className="media-row">
          {st.noise && <span><span className="np-label">шум</span> {noiseLabel(st.noise)}</span>}
          {st.sleep_at && <span>выключится <RelTime at={st.sleep_at} /></span>}
          {st.noise && (
            <button type="button" className="button small" disabled={busy || !online}
              onClick={() => act(() => api.noise({ device_id: st.device_id, color: "" }), `${name}: шум выключен`)}>
              Выключить шум
            </button>
          )}
          {st.sleep_at && (
            <button type="button" className="button small" disabled={busy || !online}
              onClick={() => act(() => api.sleep({ device_id: st.device_id, minutes: 0 }), `${name}: таймер сна снят`)}>
              Снять таймер сна
            </button>
          )}
        </div>
      )}

      {stream?.running && stream.playing && (
        <div className="now-playing" title="Spotify">
          <span className="np-label">Spotify</span> {stream.playing}
        </div>
      )}

      {st.last_turn && (
        <a className="last-turn" href={href(["turns", st.last_turn.id])}>
          <span>последний ход</span>
          <RelTime at={st.last_turn.at} />
          <span>{routeLabel(st.last_turn.route)}</span>
          <strong>{fmtMs(st.last_turn.total_ms)}</strong>
        </a>
      )}

      {st.timers && st.timers.length > 0 && <Timers timers={st.timers} />}

      {health.length > 0 ? (
        <dl className="health">
          {health.map((h) => (
            <div key={h.key} className={`health-item lvl-${h.level}`} title={h.hint}>
              <dt>{h.label}</dt>
              <dd>{h.value}</dd>
            </div>
          ))}
          <div className="health-item" title="TX retries / failed с запуска станции">
            <dt>TX ретраи</dt>
            <dd>{fmtNum(st.telemetry?.wifi_tx_retries, 0)} / {fmtNum(st.telemetry?.wifi_tx_failed, 0)}</dd>
          </div>
        </dl>
      ) : (
        <p className="muted small">Телеметрия ещё не приходила.</p>
      )}
      {st.telemetry?.at && (
        <p className="muted small">
          снимок <RelTime at={st.telemetry.at} /> · <a href={href(["diag", st.device_id])}>диагностика</a>
        </p>
      )}

      {st.wake_words && st.wake_words.length > 0 && (
        <div className="chips" aria-label="Wake words">
          <span className="chips-label">wake</span>
          {st.wake_words.map((w) => <Chip key={w} tone="accent">{w}</Chip>)}
        </div>
      )}
      {st.models && st.models.length > 0 && <ModelChips models={st.models} />}
    </article>
  );
}
