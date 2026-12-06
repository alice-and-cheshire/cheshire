import { useId, useState } from "react";
import { api } from "../api/client";
import type { Hub, SelfTest, Spotify, Station } from "../api/types";
import { useAuth } from "../auth";
import { fmtAbs, fmtMs, fmtNum } from "../lib/format";
import { Card, Chip, Prop, RelTime } from "./common";
import { useAction } from "./toast";

/** "Say through the stations": an empty choice means all online stations (the same in the API). */
export function AnnounceCard({ stations }: { stations: Station[] }) {
  const [text, setText] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [chime, setChime] = useState(true);
  const [run, busy] = useAction();
  const id = useId();
  const online = stations.filter((s) => s.online !== false);
  // A station that went offline quietly drops out of the choice instead of being sent to.
  const targets = picked.filter((p) => online.some((s) => s.device_id === p));
  const toggle = (d: string) => setPicked((p) => (p.includes(d) ? p.filter((x) => x !== d) : [...p, d]));
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const t = text.trim();
    if (!t) return;
    const where = targets.length ? targets.map((d) => stations.find((s) => s.device_id === d)?.name ?? d).join(", ") : "все станции";
    if (await run(() => api.announce({ text: t, device_ids: targets, chime }), `Сказано: ${where}`)) setText("");
  };
  return (
    <Card title="Сказать через станции" extra={<Chip tone="info">TTS</Chip>}>
      <form className="stack" onSubmit={submit}>
        <fieldset className="targets">
          <legend>Куда</legend>
          <label className="check">
            <input type="checkbox" checked={targets.length === 0} onChange={() => setPicked([])} />
            все в сети ({online.length})
          </label>
          {stations.map((s) => (
            <label key={s.device_id} className={`check${s.online === false ? " disabled" : ""}`}>
              <input type="checkbox" disabled={s.online === false} checked={targets.includes(s.device_id)} onChange={() => toggle(s.device_id)} />
              {s.name || s.device_id}
            </label>
          ))}
        </fieldset>
        <label htmlFor={id}>Текст</label>
        <textarea id={id} rows={3} maxLength={1000} placeholder="Например: ужин готов" value={text} onChange={(e) => setText(e.target.value)} />
        <label className="check">
          <input type="checkbox" checked={chime} onChange={(e) => setChime(e.target.checked)} />
          звук уведомления перед текстом
        </label>
        <div>
          <button className="button primary" type="submit" disabled={busy || !text.trim() || online.length === 0}>
            Произнести
          </button>
        </div>
      </form>
    </Card>
  );
}

export function SpotifyCard({ spotify, stationName }: { spotify?: Spotify; stationName: (id?: string) => string }) {
  const s: Partial<Spotify> = spotify ?? {}; // before the first overview
  const { isAdmin } = useAuth();
  const badge = !s.configured ? <Chip tone="muted">не настроен</Chip> : s.linked ? <Chip tone="ok">привязан</Chip> : <Chip tone="warn">нужен вход</Chip>;
  return (
    <Card title="Spotify" extra={badge}>
      {!s.configured && <p className="muted">OAuth-параметры хаба не заданы.</p>}
      {s.configured && !s.linked && <p>Войдите в Spotify, чтобы включать музыку на станциях.</p>}
      {s.linked && s.updated_at && (
        <p className="muted small">
          токен обновлён <RelTime at={s.updated_at} />
        </p>
      )}
      {s.streams && s.streams.length > 0 && (
        <table className="table compact">
          <thead>
            <tr><th>Станция</th><th>Играет</th><th className="num">Кадры</th><th className="num">Потери</th><th className="num">Рестарты</th></tr>
          </thead>
          <tbody>
            {s.streams.map((x) => (
              <tr key={x.device_id}>
                <td>{stationName(x.device_id)}</td>
                <td>{x.running ? x.playing || <span className="muted">поток открыт</span> : <span className="muted">стоит</span>}</td>
                <td className="num">{fmtNum(x.frames_sent, 0)}</td>
                <td className={`num${(x.frames_dropped ?? 0) > 0 ? " lvl-warn" : ""}`}>{fmtNum(x.frames_dropped, 0)}</td>
                <td className={`num${(x.restarts ?? 0) > 0 ? " lvl-warn" : ""}`}>{fmtNum(x.restarts, 0)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="actions">
        {isAdmin && <a className="button" href="#/integrations" title="ключи приложения Spotify и Soloist">Настройки</a>}
        {isAdmin && s.configured && !s.linked && <a className="button primary" href="/spotify/login">Привязать аккаунт</a>}
      </div>
    </Card>
  );
}

/** The TTS → STT self-test: the result per stage and what was recognised. */
function SelfTestProp({ st }: { st?: SelfTest }) {
  if (!st) return <Prop label="Самопроверка"><span className="muted">ещё не было</span></Prop>;
  const stage = (ok: boolean | undefined, label: string, ms?: number) => (
    <Chip tone={ok ? "ok" : "bad"} title={ms !== undefined ? fmtMs(ms) : undefined}>{label}</Chip>
  );
  return (
    <Prop label="Самопроверка" level={st.ok ? undefined : "bad"} title={st.heard ? `распознано: «${st.heard}»` : st.error}>
      <span className="selftest">
        {stage(st.tts_ok, "TTS", st.tts_ms)}
        {stage(st.stt_ok, "STT", st.stt_ms)}
        {stage(st.roundtrip_ok, "сходится")}
        <RelTime at={st.at} />
      </span>
      {st.error && <span className="error-text small"> {st.error}</span>}
    </Prop>
  );
}

const yesNo = (v?: boolean) => (v === undefined ? <span className="muted">—</span> : v ? <Chip tone="ok">подключён</Chip> : <Chip tone="bad">нет связи</Chip>);

export function HubCard({ hub }: { hub?: Hub }) {
  const h: Partial<Hub> = hub ?? {}; // before the first overview
  const { isAdmin } = useAuth();
  return (
    <Card title="Хаб" extra={h.version ? <Chip>{h.version}</Chip> : undefined}>
      <dl className="props">
        <Prop label="Запущен"><RelTime at={h.started_at} /></Prop>
        <Prop label="Прошивка в OTA" level={h.bundle_version === "" ? "warn" : undefined}>
          {h.bundle_version === "" ? "манифест недоступен" : h.bundle_version ?? "—"}
        </Prop>
        <Prop label="STT"><code>{h.stt_model ?? "—"}</code></Prop>
        <Prop label="TTS"><code className="wrap">{h.tts_url ?? "—"}</code></Prop>
        <Prop label="LLM">{h.llm_model ?? "—"}{h.llm_effort && <span className="muted"> · effort {h.llm_effort}</span>}</Prop>
        <Prop label="MQTT">{yesNo(h.mqtt_connected)}</Prop>
        <Prop label="Home Assistant">
          {yesNo(h.ha_connected)}
          {h.inventory_entities !== undefined && (
            <span className="muted" title={h.inventory_at ? `инвентарь ${fmtAbs(h.inventory_at)}` : undefined}> · {h.inventory_entities} сущностей</span>
          )}
        </Prop>
        <SelfTestProp st={h.selftest} />
        {h.phrase_cache && (
          <Prop label="Кэш фраз" level={(h.phrase_cache.cached ?? 0) < (h.phrase_cache.total ?? 0) ? "warn" : undefined}
            title="фиксированные фразы на случай, когда синтез лежит">
            {fmtNum(h.phrase_cache.cached, 0)} из {fmtNum(h.phrase_cache.total, 0)}
            {h.phrase_cache.warmed_at && <span className="muted"> · <RelTime at={h.phrase_cache.warmed_at} prefix="прогрет" /></span>}
          </Prop>
        )}
        {h.tts_fallbacks && (
          <Prop label="Без синтеза" level={(h.tts_fallbacks.earcon ?? 0) + (h.tts_fallbacks.generic ?? 0) > 0 ? "warn" : undefined}
            title="с запуска хаба: та же фраза из кэша / общая фраза со звуком ошибки / только звук ошибки">
            {fmtNum(h.tts_fallbacks.cached ?? 0, 0)} кэш · {fmtNum(h.tts_fallbacks.generic ?? 0, 0)} общая · {fmtNum(h.tts_fallbacks.earcon ?? 0, 0)} звук
          </Prop>
        )}
        <Prop label="Журнал ходов" level={h.turn_store === "memory" ? "warn" : undefined} title={h.turn_store === "memory" ? "база не ответила: последние 200 ходов в памяти" : undefined}>
          {h.turn_store === "database" ? "база хаба" : h.turn_store === "memory" ? "память хаба" : h.turn_store ?? "—"}
        </Prop>
      </dl>
      <div className="actions">
        <a className="button" href="/metrics">/metrics</a>
        {isAdmin && <a className="button" href="#/turns" title="аудио, распознанный текст и этапы каждого хода">Разговоры: аудио и распознавание</a>}
      </div>
    </Card>
  );
}
