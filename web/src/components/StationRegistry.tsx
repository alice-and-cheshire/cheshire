import { useId, useState } from "react";
import { api } from "../api/client";
import type { AdminStation, PendingStation } from "../api/types";
import { Card, Chip, CopyButton, Empty, ErrorBox, RelTime } from "./common";
import { ConfirmPrompt } from "./ConfirmButton";
import { useAction } from "./toast";
import { useNow, usePoll } from "../lib/hooks";
import { fmtCountdown } from "../lib/format";
import { platformLabel } from "../lib/labels";

// The station registry (admin): which speakers the hub lets in and under which name. A speaker without
// a token (new or revoked) asks for pairing itself: it shows a code on its clock and says it,
// and here it is under «Ожидают привязки»: the admin types in the code, the name and the room. The hub gives it the token itself;
// the token is shown only when a station is added by hand or gets a new token that cannot be
// handed over the stream (offline or old firmware). Only its hash is stored. If the registry
// is set by CHESHIRE_STATIONS, that wins and it is read-only here.

function Issued({ what, token, onHide }: { what: string; token: string; onHide: () => void }) {
  return (
    <div className="secret-once" role="status">
      <p><strong>{what}</strong>: токен станции — пропишите его на колонке сейчас, больше хаб его не покажет.
        Колонка с привязкой из UI, если её не трогать, попросит привязку сама.</p>
      <code className="wrap">{token}</code>
      <div className="actions">
        <CopyButton text={token} />
        <button type="button" className="button small" onClick={onHide}>Скрыть</button>
      </div>
    </div>
  );
}

type Confirm = "" | "delete" | "rotate" | "revoke";

const confirmLabel: Record<Exclude<Confirm, "">, string> = { delete: "Убрать", rotate: "Выдать новый", revoke: "Отозвать" };

function Row({ s, i, n, editable, onMove, onChanged, onIssued }: {
  s: AdminStation; i: number; n: number; editable: boolean;
  onMove: (from: number, to: number) => void; onChanged: () => void; onIssued: (what: string, token: string) => void;
}) {
  const [run, busy] = useAction();
  const [edit, setEdit] = useState(false);
  const [name, setName] = useState(s.name);
  const [room, setRoom] = useState(s.room);
  const [confirm, setConfirm] = useState<Confirm>("");
  const label = s.name || s.device_id;
  const act = (what: Exclude<Confirm, "">) => {
    setConfirm("");
    if (what === "delete") {
      void run(() => api.stationDelete({ device_id: s.device_id }), `${label} убрана из реестра`).then((ok) => ok && onChanged());
    } else if (what === "revoke") {
      void run(() => api.stationRevoke({ device_id: s.device_id }), `Токен ${label} отозван: станция попросит привязку`).then((ok) => ok && onChanged());
    } else {
      let token = "";
      void run(async () => { ({ token = "" } = await api.stationRotate({ device_id: s.device_id })); })
        .then((ok) => { if (ok) onIssued(label, token); });
    }
  };
  if (edit) {
    return (
      <tr>
        <td><code>{s.device_id}</code></td>
        <td><input type="text" aria-label="Имя" maxLength={64} value={name} onChange={(e) => setName(e.target.value)} /></td>
        <td><input type="text" aria-label="Комната" maxLength={64} value={room} onChange={(e) => setRoom(e.target.value)} /></td>
        <td className="num">
          <span className="confirm">
            <button type="button" className="button small primary" disabled={busy}
              onClick={() => run(() => api.stationSave({ device_id: s.device_id, name: name.trim(), room: room.trim() }), "Сохранено")
                .then((ok) => { if (ok) { setEdit(false); onChanged(); } })}>
              Сохранить
            </button>
            <button type="button" className="button small" onClick={() => setEdit(false)}>Отмена</button>
          </span>
        </td>
      </tr>
    );
  }
  return (
    <tr>
      <td><code>{s.device_id}</code></td>
      <td>
        {s.name || <span className="muted">—</span>}
        {!s.token && <> <Chip tone="warn" title="Станция войдёт, только когда её привяжут по коду с её часов">токен отозван</Chip></>}
      </td>
      <td>{s.room || <span className="muted">—</span>}</td>
      <td className="num">
        {editable && (confirm ? (
          <ConfirmPrompt confirm={confirmLabel[confirm]} busy={busy} onConfirm={() => act(confirm)} onCancel={() => setConfirm("")} />
        ) : (
          <span className="confirm">
            <button type="button" className="button small" aria-label="Выше" disabled={busy || i === 0} onClick={() => onMove(i, i - 1)}>↑</button>
            <button type="button" className="button small" aria-label="Ниже" disabled={busy || i === n - 1} onClick={() => onMove(i, i + 1)}>↓</button>
            <button type="button" className="button small" onClick={() => setEdit(true)}>Изменить</button>
            <button type="button" className="button small" title="старый токен перестанет подходить, станция отключится; новый покажется здесь один раз (станция с привязкой попросит код на часах)" onClick={() => setConfirm("rotate")}>Новый токен</button>
            {s.token && <button type="button" className="button small" title="станция отключится и войдёт снова только привязкой по коду" onClick={() => setConfirm("revoke")}>Отозвать</button>}
            <button type="button" className="button small" onClick={() => setConfirm("delete")}>Убрать</button>
          </span>
        ))}
      </td>
    </tr>
  );
}

/** A station waiting for pairing: what it said about itself, how long the code lives, the approval form. */
function PendingRow({ p, known, onPaired }: { p: PendingStation; known?: AdminStation; onPaired: () => void }) {
  const [run, busy] = useAction();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [name, setName] = useState(known?.name ?? "");
  const [room, setRoom] = useState(known?.room ?? "");
  const now = useNow(1000);
  const id = useId();
  const left = Date.parse(p.expires_at) - now;
  const what = [p.model, p.platform && platformLabel(p.platform), p.firmware && `прошивка ${p.firmware}`].filter(Boolean).join(" · ");
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = { device_id: p.device_id, code: code.replace(/\D/g, ""), name: name.trim(), room: room.trim() };
    if (await run(() => api.stationPair(body), `${body.name || p.device_id} привязана: станция подключается`)) {
      setOpen(false);
      onPaired();
    }
  };
  return (
    <li className="pending-station">
      <div className="row">
        <code>{p.device_id}</code>
        <Chip tone={p.known ? "warn" : "info"} title={p.known ? "станция уже в реестре: привязка выдаст ей новый токен" : undefined}>
          {p.known ? (p.has_token ? "в реестре" : "в реестре, без токена") : "новая"}
        </Chip>
        {p.has_token && (
          <Chip tone="bad" title="У станции с этим id действующий токен: заявку, скорее всего, подала не она. Одобрение заменит её токен, и она потеряет связь.">
            {p.online ? "станция с этим id на связи" : "у станции с этим id действующий токен"}
          </Chip>
        )}
        {what && <span className="muted small">{what}</span>}
        {p.peer && <span className="muted small">{p.peer}</span>}
        <span className="muted small">пришла <RelTime at={p.since} />, код ещё {fmtCountdown(left)}</span>
        {!open && <button type="button" className="button small primary" onClick={() => setOpen(true)}>Привязать</button>}
      </div>
      {open && (
        <form className="row" onSubmit={submit}>
          <label className="field" htmlFor={`${id}-c`}>Код с часов станции
            <input id={`${id}-c`} type="text" inputMode="numeric" autoComplete="one-time-code" required pattern="\d{3}-?\d{3}" maxLength={7}
              placeholder="123-456" value={code} onChange={(e) => setCode(e.target.value)} />
          </label>
          <label className="field" htmlFor={`${id}-n`}>Имя
            <input id={`${id}-n`} type="text" maxLength={64} placeholder="Кухня" value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="field" htmlFor={`${id}-r`}>Комната
            <input id={`${id}-r`} type="text" maxLength={64} placeholder="kitchen" value={room} onChange={(e) => setRoom(e.target.value)} />
          </label>
          {p.has_token && (
            <label className="field" htmlFor={`${id}-x`}>
              <span><input id={`${id}-x`} type="checkbox" required /> Код на часах именно этой станции: её прежний токен перестанет подходить</span>
            </label>
          )}
          <span className="confirm">
            <button className="button small primary" type="submit" disabled={busy}>Одобрить</button>
            <button type="button" className="button small" onClick={() => setOpen(false)}>Отмена</button>
          </span>
        </form>
      )}
    </li>
  );
}

function AddForm({ onAdded }: { onAdded: (what: string, token?: string) => void }) {
  const [deviceId, setDeviceId] = useState("");
  const [name, setName] = useState("");
  const [room, setRoom] = useState("");
  const [token, setToken] = useState("");
  const [run, busy] = useAction();
  const id = useId();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    let issued: string | undefined;
    const body = { device_id: deviceId.trim(), name: name.trim(), room: room.trim(), token: token.trim() || undefined };
    if (await run(async () => { issued = (await api.stationSave(body)).token; }, `${body.name || body.device_id} в реестре`)) {
      onAdded(body.name || body.device_id, issued);
      setDeviceId("");
      setName("");
      setRoom("");
      setToken("");
    }
  };
  return (
    <form className="station-add" onSubmit={submit}>
      <h3>Добавить станцию вручную</h3>
      <p className="muted small">Колонку с привязкой из UI достаточно включить без токена: она появится выше, в «Ожидают привязки».
        Вручную — для старой прошивки: токен потом прописывают на колонке.</p>
      <div className="row">
        <label className="field" htmlFor={`${id}-i`}>device_id
          <input id={`${id}-i`} type="text" spellCheck={false} required placeholder="STATION-1" value={deviceId} onChange={(e) => setDeviceId(e.target.value)} />
        </label>
        <label className="field" htmlFor={`${id}-n`}>Имя
          <input id={`${id}-n`} type="text" maxLength={64} placeholder="Кухня" value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="field" htmlFor={`${id}-r`}>Комната
          <input id={`${id}-r`} type="text" maxLength={64} placeholder="kitchen" value={room} onChange={(e) => setRoom(e.target.value)} />
        </label>
        <label className="field" htmlFor={`${id}-t`}>Токен (пусто — придумает хаб)
          <input id={`${id}-t`} type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} />
        </label>
      </div>
      <div>
        <button className="button primary" type="submit" disabled={busy || !deviceId.trim()}>Добавить</button>
      </div>
    </form>
  );
}

/** pendingPoll is how often to re-read the registry: a station switched on without a token appears by itself. */
const pendingPoll = 5000;

export function StationRegistry() {
  const poll = usePoll(["admin", "stations"], (s) => api.adminStations(s), pendingPoll);
  const [run, busy] = useAction();
  const [issued, setIssued] = useState<{ what: string; token: string }>();
  const reg = poll.data;
  const list = reg?.stations ?? [];
  const pending = reg?.pending ?? [];
  const move = (from: number, to: number) => {
    const ids = list.map((s) => s.device_id);
    const [x] = ids.splice(from, 1);
    if (x === undefined) return;
    ids.splice(to, 0, x);
    void run(() => api.stationOrder({ device_ids: ids })).then((ok) => ok && poll.refresh());
  };
  return (
    <Card title="Реестр станций" extra={reg && <Chip tone={reg.editable ? "muted" : "warn"}>{reg.editable ? `${list.length}` : "задан CHESHIRE_STATIONS"}</Chip>}>
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {reg && !reg.editable && (
        <p className="muted small">Реестр задан переменной CHESHIRE_STATIONS и правится в деплое; привязка из UI с ним не работает.
          Когда переменную уберут, хаб возьмёт копию, сохранённую при первом старте.</p>
      )}
      {pending.length > 0 && (
        <section className="pending-stations" aria-label="Ожидают привязки">
          <h3>Ожидают привязки <Chip tone="accent">{pending.length}</Chip></h3>
          <p className="muted small">Код — на часах станции и голосом (кнопка действия повторяет его). Код живёт 10 минут; истёк —
            станция покажет новый.</p>
          <ul className="pending-list">
            {pending.map((p) => (
              <PendingRow key={p.device_id} p={p} known={list.find((s) => s.device_id === p.device_id)} onPaired={poll.refresh} />
            ))}
          </ul>
        </section>
      )}
      {issued && <Issued what={issued.what} token={issued.token} onHide={() => setIssued(undefined)} />}
      {reg && list.length === 0 && pending.length === 0 && <Empty>Станций нет: включите колонку без токена или добавьте её ниже.</Empty>}
      {list.length > 0 && (
        <div className="scroll-x">
          <table className="table compact" aria-busy={busy}>
            <thead><tr><th>device_id</th><th>Имя</th><th>Комната</th><th /></tr></thead>
            <tbody>
              {list.map((s, i) => (
                <Row key={s.device_id} s={s} i={i} n={list.length} editable={Boolean(reg?.editable)} onMove={move} onChanged={poll.refresh}
                  onIssued={(what, token) => { setIssued({ what, token }); poll.refresh(); }} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      {reg?.editable && <AddForm onAdded={(what, token) => { if (token) setIssued({ what, token }); poll.refresh(); }} />}
    </Card>
  );
}
