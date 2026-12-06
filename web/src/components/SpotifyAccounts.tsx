import { useId, useState } from "react";
import { api } from "../api/client";
import type { SpotifyAccount, SpotifyLinkBody } from "../api/types";
import { useAuth } from "../auth";
import { usePoll } from "../lib/hooks";
import {
  accountActions, accountState, assignablePeople, pairingHint, type PersonOption, type Viewer,
} from "../lib/spotifyAccounts";
import { Card, Chip, RelTime } from "./common";
import { ConfirmPrompt } from "./ConfirmButton";
import { useAction } from "./toast";

// Spotify accounts: a table on the Spotify page (the admin sees all, assigns people and
// the default) and a cell in People (their own account: link, connect speakers, unlink).
// Linking navigates to the Spotify login page; the hub brings the browser back to its result page.

export const SPOTIFY_ACCOUNTS_INTERVAL_MS = 5000;

export function useSpotifyAccounts() {
  return usePoll(["spotify", "accounts"], (s) => api.spotifyAccounts(s), SPOTIFY_ACCOUNTS_INTERVAL_MS);
}

export function useViewer(): Viewer {
  const { isAdmin, me } = useAuth();
  return { isAdmin, personId: me?.person_id };
}

/** Start linking: the hub returns a Spotify login URL with a state, and the browser goes there. */
async function startLink(body: SpotifyLinkBody) {
  const r = await api.spotifyLink(body);
  window.location.assign(r.url);
}

function StateChip({ a }: { a: SpotifyAccount }) {
  const st = accountState(a);
  return <Chip tone={st.tone} title={st.hint}>{st.text}</Chip>;
}

/** The account buttons this user is allowed. */
function AccountButtons({ a, onChanged, compact }: { a: SpotifyAccount; onChanged: () => void; compact?: boolean }) {
  const viewer = useViewer();
  const act = accountActions(a, viewer);
  // People shows only what is about this person: the default is assigned on the Spotify page.
  if (compact) act.setDefault = false;
  const [run, busy] = useAction();
  const [confirm, setConfirm] = useState(false);
  if (confirm) {
    return (
      <ConfirmPrompt confirm="Отвязать" busy={busy} onCancel={() => setConfirm(false)}
        onConfirm={() => run(() => api.spotifyAccountDelete({ id: a.id }), `«${a.label}» отвязан`).then((ok) => ok && onChanged())} />
    );
  }
  return (
    <span className="inline-actions">
      {act.pair && (
        <button type="button" className="button small primary" disabled={busy} title={pairingHint(a.device ?? "")}
          onClick={() => run(() => api.spotifyAccountPair({ id: a.id }), `Выберите «${a.device}» в Spotify на телефоне`).then((ok) => ok && onChanged())}>
          Подключить колонки
        </button>
      )}
      {act.setDefault && (
        <button type="button" className="button small" disabled={busy}
          title="на нём играет незнакомый голос и все без своего аккаунта; его колонки — устройства станций, их надо будет выбрать в Spotify заново"
          onClick={() => run(() => api.spotifyAccountSave({ id: a.id, default: true }), `«${a.label}» — по умолчанию`).then((ok) => ok && onChanged())}>
          По умолчанию
        </button>
      )}
      {act.relink && (
        <button type="button" className="button small" disabled={busy} title="войти в тот же аккаунт Spotify ещё раз"
          onClick={() => run(() => startLink({ account_id: a.id }))}>
          Привязать заново
        </button>
      )}
      {act.unlink && <button type="button" className="button small" onClick={() => setConfirm(true)}>Отвязать</button>}
    </span>
  );
}

/** The account's person: a choice for the admin, a name for everyone else. */
function PersonCell({ a, people, accounts, onChanged }: {
  a: SpotifyAccount; people: PersonOption[]; accounts: SpotifyAccount[]; onChanged: () => void;
}) {
  const viewer = useViewer();
  const [run, busy] = useAction();
  if (!accountActions(a, viewer).assign) return <>{a.person_name ?? <span className="muted">—</span>}</>;
  const options = assignablePeople(people, accounts, a.person_id);
  return (
    <select className="person-select" aria-label={`Человек аккаунта ${a.label}`} value={a.person_id ?? ""} disabled={busy}
      onChange={(e) => {
        const person_id = e.currentTarget.value;
        void run(() => api.spotifyAccountSave({ id: a.id, person_id }), "Сохранено").then((ok) => ok && onChanged());
      }}>
      <option value="">ни к кому</option>
      {options.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
    </select>
  );
}

/** A new link: for whom, and whether to make it the default account (admin only). */
function LinkForm({ people, accounts }: { people: PersonOption[]; accounts: SpotifyAccount[] }) {
  const viewer = useViewer();
  const [person, setPerson] = useState("");
  const [def, setDef] = useState(false);
  const [run, busy] = useAction();
  const id = useId();
  const options = assignablePeople(people, accounts);
  const first = accounts.length === 0;
  return (
    <form className="stack" onSubmit={(e) => {
      e.preventDefault();
      void run(() => startLink({ person_id: person || undefined, default: viewer.isAdmin && (def || first) }));
    }}>
      <label htmlFor={`${id}-p`}>Чей аккаунт</label>
      <select id={`${id}-p`} value={person} onChange={(e) => setPerson(e.currentTarget.value)}>
        <option value="">ничей (общий)</option>
        {options.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>
      {!first && (
        <label className="check" title="на нём играет незнакомый голос и все без своего аккаунта">
          <input type="checkbox" checked={def} onChange={(e) => setDef(e.currentTarget.checked)} />
          Сделать аккаунтом по умолчанию
        </label>
      )}
      <p className="muted small">
        Spotify спросит, в какой аккаунт войти: войдите в тот, который привязываете. Голос человека хаб узнаёт по профилю
        в «Людях»; незнакомый голос и люди без своего аккаунта слушают аккаунт по умолчанию.
      </p>
      <div><button className="button primary" type="submit" disabled={busy}>Привязать аккаунт</button></div>
    </form>
  );
}

/** The «Аккаунты» card on the Spotify page. */
export function AccountsCard({ people }: { people: PersonOption[] }) {
  const poll = useSpotifyAccounts();
  const accounts = poll.data?.accounts ?? [];
  const [adding, setAdding] = useState(false);
  return (
    <Card title="Аккаунты" extra={
      <span className="inline-actions">
        <Chip tone="muted">{accounts.length}</Chip>
        {poll.data?.configured && (
          <button type="button" className={`button small${accounts.length ? "" : " primary"}`} onClick={() => setAdding(!adding)}>
            {adding ? "Отмена" : "Привязать аккаунт"}
          </button>
        )}
      </span>
    }>
      {adding && <LinkForm people={people} accounts={accounts} />}
      {poll.error && !poll.data && <p className="muted small">Аккаунты не загрузились: {poll.error.message}</p>}
      {accounts.length === 0 ? (
        !adding && <p className="muted small">{poll.data?.configured === false ? "Музыка выключена: нет ключей приложения." : "Ни одного аккаунта: привяжите первый, он станет аккаунтом по умолчанию."}</p>
      ) : (
        <div className="scroll-x">
          <table className="table compact">
            <thead><tr><th>Аккаунт</th><th>Человек</th><th>Колонки</th><th>Токен</th><th /></tr></thead>
            <tbody>
              {accounts.map((a) => (
                <tr key={a.id}>
                  <td>
                    <strong>{a.label}</strong>
                    {a.default && <> <Chip tone="accent" title="незнакомый голос и люди без своего аккаунта">по умолчанию</Chip></>}
                    {a.device && <div className="muted small">{a.device}</div>}
                  </td>
                  <td><PersonCell a={a} people={people} accounts={accounts} onChanged={poll.refresh} /></td>
                  <td><StateChip a={a} /></td>
                  <td className="small">{a.updated_at ? <RelTime at={a.updated_at} /> : <span className="muted">—</span>}</td>
                  <td className="num"><AccountButtons a={a} onChanged={poll.refresh} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}

/** A person's Spotify in People: their account or a link button. */
export function PersonSpotify({ personId, accounts, onChanged }: {
  personId: string; accounts: SpotifyAccount[]; onChanged: () => void;
}) {
  const viewer = useViewer();
  const [run, busy] = useAction();
  const a = accounts.find((x) => x.person_id === personId);
  if (!a) {
    if (!viewer.isAdmin && viewer.personId !== personId) return <span className="muted">—</span>;
    return (
      <button type="button" className="button small" disabled={busy} title="войти в свой аккаунт Spotify: музыка по вашему голосу будет играть с него"
        onClick={() => run(() => startLink({ person_id: personId }))}>
        Привязать Spotify
      </button>
    );
  }
  return (
    <div className="stack-sm">
      <span><strong>{a.label}</strong> <StateChip a={a} /></span>
      <AccountButtons a={a} onChanged={onChanged} compact />
    </div>
  );
}
