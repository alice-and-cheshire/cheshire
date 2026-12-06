import { useId, useState } from "react";
import { api } from "../api/client";
import { useAuth } from "../auth";
import type { SpotifyAccount, VoiceProfile } from "../api/types";
import { Card, Chip, Empty, ErrorBox, RelTime } from "../components/common";
import { ConfirmButton } from "../components/ConfirmButton";
import { PersonSpotify, useSpotifyAccounts } from "../components/SpotifyAccounts";
import { useAction } from "../components/toast";
import { useApp } from "../context";
import { plural } from "../lib/format";
import { usePoll } from "../lib/hooks";

// People: the voices the hub recognises by voiceprint. The API has no voiceprints, only the name, the number
// of utterances and what the person asked to be remembered about themselves. Enrolment runs on a station: it asks
// to say a phrase and listens to three utterances in a row. The "child" flag turns on child mode for the turns
// of this voice; «Забыть» deletes the voice together with the memory and the marks of its reminders. The Spotify
// column is the person's account: music requested by their voice plays from it (a member links their own).

const VOICES_INTERVAL_MS = 3000;

function Facts({ p, onChanged }: { p: VoiceProfile; onChanged: () => void }) {
  const [run, busy] = useAction();
  const facts = p.facts ?? [];
  if (facts.length === 0) {
    return <p className="muted small">Ничего не просил(а) запомнить. Голосом: «Алиса, запомни, что я не ем мясо».</p>;
  }
  return (
    <div className="facts">
      <ul aria-label={`Что помню о ${p.name}`}>
        {facts.map((f) => (
          <li key={f.id}>
            <span>{f.text}</span>
            {f.created_at && <span className="muted small"><RelTime at={f.created_at} /></span>}
            <button type="button" className="button small" disabled={busy}
              onClick={() => run(() => api.voiceMemoryDelete({ id: p.id, fact_id: f.id }), "Забыто").then((ok) => ok && onChanged())}>
              Забыть
            </button>
          </li>
        ))}
      </ul>
      {facts.length > 1 && (
        <button type="button" className="button small danger" disabled={busy}
          onClick={() => run(() => api.voiceMemoryDelete({ id: p.id, all: true }), `Память о ${p.name} стёрта`).then((ok) => ok && onChanged())}>
          Забыть всё о {p.name}
        </button>
      )}
    </div>
  );
}

/** Spotify accounts for the Spotify column; undefined means music is not set up and there is no column. */
interface SpotifyColumn {
  accounts: SpotifyAccount[];
  refresh: () => void;
}

function ProfileRow({ p, onChanged, spotify }: { p: VoiceProfile; onChanged: () => void; spotify?: SpotifyColumn }) {
  const { isAdmin } = useAuth();
  // Only the admin turns child mode off (the hub answers 403): a member can only turn it on.
  const locked = Boolean(p.child) && !isAdmin;
  const [run, busy] = useAction();
  const [open, setOpen] = useState(false);
  const facts = p.facts?.length ?? 0;
  return (
    <>
      <tr>
        <td>
          <strong>{p.name}</strong>
          {p.child && <> <Chip tone="accent" title="ходы этого голоса — в детском режиме">ребёнок</Chip></>}
          {!p.model && <> <Chip tone="warn" title="записан до 2026-11-29: колонки теперь считают отпечаток иначе, и этот профиль никого не узнаёт — запишите голос заново">старая запись</Chip></>}
        </td>
        <td className="num">{p.samples ?? "—"}</td>
        <td>{p.last_seen ? <RelTime at={p.last_seen} /> : <span className="muted">—</span>}</td>
        <td className="num">
          <button type="button" className="button small" aria-expanded={open} onClick={() => setOpen(!open)}
            title="что человек просил о себе запомнить">
            {facts} {plural(facts, ["факт", "факта", "фактов"])}
          </button>
        </td>
        <td>
          <label className="check" title={locked ? "детский режим выключает администратор"
            : "детский режим: проще ответы, поиск без взрослых тем, без покупок и замков"}>
            <input type="checkbox" checked={Boolean(p.child)} disabled={busy || locked}
              onChange={(e) => {
                const child = e.currentTarget.checked;
                void run(() => api.voiceChild({ id: p.id, child }), child ? `${p.name}: детский режим` : `${p.name}: взрослый`).then((ok) => ok && onChanged());
              }} />
            ребёнок
          </label>
        </td>
        {spotify && <td><PersonSpotify personId={p.id} accounts={spotify.accounts} onChanged={spotify.refresh} /></td>}
        <td className="num">
          <ConfirmButton confirm="Удалить" busy={busy} title="удалить голос, всё, что человек просил запомнить, и метки его напоминаний"
            onConfirm={() => run(() => api.voiceDelete({ id: p.id }), `«${p.name}» забыт(а): голос и память`).then((ok) => ok && onChanged())}>
            Забыть
          </ConfirmButton>
        </td>
      </tr>
      {open && (
        <tr className="facts-row">
          <td colSpan={spotify ? 7 : 6}><Facts p={p} onChanged={onChanged} /></td>
        </tr>
      )}
    </>
  );
}

function EnrollForm({ onStarted, profiles }: { onStarted: () => void; profiles: VoiceProfile[] }) {
  const { stations } = useApp();
  const online = stations.filter((s) => s.online !== false);
  const [name, setName] = useState("");
  const [rewrite, setRewrite] = useState(false);
  const known = profiles.some((p) => p.name.toLowerCase() === name.trim().toLowerCase());
  const [device, setDevice] = useState("");
  const [run, busy] = useAction();
  const id = useId();
  const target = online.some((s) => s.device_id === device) ? device : online[0]?.device_id ?? "";
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const n = name.trim();
    if (!n || !target) return;
    const where = stations.find((s) => s.device_id === target)?.name ?? target;
    if (await run(() => api.voiceEnroll({ device_id: target, name: n, rewrite: known && rewrite }), `${where}: говорите, ${n}`)) {
      setName("");
      onStarted();
    }
  };
  return (
    <form className="stack" onSubmit={submit}>
      <label htmlFor={`${id}-n`}>Имя</label>
      <input id={`${id}-n`} type="text" maxLength={40} placeholder="Например: Глаша" value={name} onChange={(e) => setName(e.target.value)} />
      <label htmlFor={`${id}-s`}>Станция</label>
      <select id={`${id}-s`} value={target} onChange={(e) => setDevice(e.target.value)} disabled={online.length === 0}>
        {online.map((s) => <option key={s.device_id} value={s.device_id}>{s.name || s.device_id}</option>)}
      </select>
      {known && (
        <label className="check" title="после обновления прошивки отпечатки считаются иначе: старое среднее только мешает">
          <input type="checkbox" checked={rewrite} onChange={(e) => setRewrite(e.currentTarget.checked)} />
          Записать голос заново (память и флаг «ребёнок» останутся)
        </label>
      )}
      <p className="muted small">
        Станция попросит сказать фразу и выслушает три реплики. Голосом то же: «Алиса, запомни мой голос, меня зовут Глаша»
        («перезапиши мой голос…» — заново). Новое имя создаёт профиль, существующее — дополняет его.
      </p>
      <div>
        <button className="button primary" type="submit" disabled={busy || !name.trim() || !target}>Записать голос</button>
      </div>
    </form>
  );
}

export function PeoplePage() {
  const poll = usePoll(["voices"], (s) => api.voices(s), VOICES_INTERVAL_MS);
  const [run, busy] = useAction();
  const v = poll.data;
  const profiles = v?.profiles ?? [];
  const enrollments = v?.enrollments ?? [];
  const sp = useSpotifyAccounts();
  const spotify = sp.data?.configured ? { accounts: sp.data.accounts, refresh: sp.refresh } : undefined;
  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <h1>Люди</h1>
          {v && (
            <p className="muted small">
              {profiles.length} {plural(profiles.length, ["голос", "голоса", "голосов"])} · узнаю при сходстве от {v.threshold ?? 0.6}
              {v.margin !== undefined && <> и отрыве {v.margin}</>}
              {" · "}
              {v.child_by_voice === false
                ? "детский режим — только по флагу профиля"
                : <>незнакомый голос — детский режим, если классификатор уверен от {v.child_score ?? 0.8}</>}
            </p>
          )}
        </div>
      </div>
      {!v && poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!v && poll.loading && <Empty>Загружаю голоса…</Empty>}
      {v && (
        <div className="lower-grid people-grid">
          <Card title="Голоса" extra={<Chip tone="muted">{profiles.length}</Chip>}>
            {profiles.length === 0 ? (
              <p className="muted">Пока ни одного. Запишите голос справа или скажите станции «запомни мой голос».</p>
            ) : (
              <table className="table compact">
                <thead><tr><th>Имя</th><th className="num">Реплик</th><th>Узнан(а)</th><th className="num">Память</th><th>Режим</th>{spotify && <th>Spotify</th>}<th /></tr></thead>
                <tbody>{profiles.map((p) => <ProfileRow key={p.id} p={p} onChanged={poll.refresh} spotify={spotify} />)}</tbody>
              </table>
            )}
          </Card>
          <Card title="Записать голос">
            {enrollments.length > 0 && (
              <ul className="enrollments" aria-label="Идёт запись">
                {enrollments.map((e) => (
                  <li key={e.device_id}>
                    <span className="ringing-dot" aria-hidden="true" />
                    <span><strong>{e.name}</strong> на станции {e.station ?? e.device_id}: {e.samples ?? 0} из {e.needed ?? v.samples_needed ?? 3}</span>
                    <button type="button" className="button small" disabled={busy}
                      onClick={() => run(() => api.voiceCancel({ device_id: e.device_id }), "Запись отменена").then((ok) => ok && poll.refresh())}>
                      Отменить
                    </button>
                  </li>
                ))}
              </ul>
            )}
            <EnrollForm onStarted={poll.refresh} profiles={profiles} />
          </Card>
        </div>
      )}
    </div>
  );
}
