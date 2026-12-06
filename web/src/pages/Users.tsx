import { useId, useState } from "react";
import { api } from "../api/client";
import type { PersonRef, Role, UserRow } from "../api/types";
import { Card, Chip, Empty, ErrorBox, RelTime } from "../components/common";
import { ConfirmPrompt } from "../components/ConfirmButton";
import { useAction } from "../components/toast";
import { usePoll } from "../lib/hooks";

// Users (admin): who logs in to the UI, with which role, and which person
// (voice profile) they are linked to. A member sees and edits the voice and memory only of their own person.
// At least one enabled admin always remains: the hub will not let the last one go.

const ROLE_LABEL: Record<Role, string> = { admin: "администратор", member: "участник" };

interface Draft {
  id?: string;
  username: string;
  display_name: string;
  role: Role;
  person_id: string;
  disabled: boolean;
  password: string;
}

const EMPTY: Draft = { username: "", display_name: "", role: "member", person_id: "", disabled: false, password: "" };

function draftOf(u: UserRow): Draft {
  return { id: u.id, username: u.username, display_name: u.display_name, role: u.role, person_id: u.person_id ?? "",
    disabled: u.disabled, password: "" };
}

function UserForm({ draft, people, password, onDone }: { draft: Draft; people: PersonRef[]; password: boolean; onDone: () => void }) {
  const [d, setD] = useState(draft);
  const [run, busy] = useAction();
  const id = useId();
  const editing = Boolean(d.id);
  const set = <K extends keyof Draft>(k: K, v: Draft[K]) => setD((x) => ({ ...x, [k]: v }));
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const body = { ...d, username: d.username.trim(), display_name: d.display_name.trim() };
    if (await run(() => api.userSave(body), editing ? `«${body.username}» сохранён` : `«${body.username}» заведён`)) onDone();
  };
  return (
    <form className="stack" onSubmit={submit}>
      <label htmlFor={`${id}-u`}>Имя для входа</label>
      <input id={`${id}-u`} type="text" autoCapitalize="none" spellCheck={false} maxLength={64} required
        value={d.username} onChange={(e) => set("username", e.target.value)} />
      <label htmlFor={`${id}-d`}>Как показывать</label>
      <input id={`${id}-d`} type="text" maxLength={100} value={d.display_name} onChange={(e) => set("display_name", e.target.value)} />
      <label htmlFor={`${id}-r`}>Роль</label>
      <select id={`${id}-r`} value={d.role} onChange={(e) => set("role", e.target.value as Role)}>
        <option value="member">участник — станции, свой голос и память</option>
        <option value="admin">администратор — всё</option>
      </select>
      <label htmlFor={`${id}-p`}>Человек (профиль голоса)</label>
      <select id={`${id}-p`} value={d.person_id} onChange={(e) => set("person_id", e.target.value)}>
        <option value="">— не связан —</option>
        {people.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>
      {password && (
        <>
          <label htmlFor={`${id}-w`}>{editing ? "Новый пароль (пусто — не менять)" : "Пароль (пусто — только вход через провайдера)"}</label>
          <input id={`${id}-w`} type="password" autoComplete="new-password" value={d.password} onChange={(e) => set("password", e.target.value)} />
        </>
      )}
      <label className="check">
        <input type="checkbox" checked={d.disabled} onChange={(e) => set("disabled", e.currentTarget.checked)} />
        Отключён (входы и токены не действуют)
      </label>
      <div className="actions">
        <button className="button primary" type="submit" disabled={busy || !d.username.trim() || (d.password !== "" && d.password.length < 8)}>
          {editing ? "Сохранить" : "Завести"}
        </button>
        <button className="button" type="button" onClick={onDone}>Отмена</button>
      </div>
    </form>
  );
}

function UserRowView({ u, people, onEdit, onChanged }: { u: UserRow; people: PersonRef[]; onEdit: () => void; onChanged: () => void }) {
  const [run, busy] = useAction();
  const [confirm, setConfirm] = useState(false);
  const person = people.find((p) => p.id === u.person_id);
  return (
    <tr className={u.disabled ? "muted" : undefined}>
      <td>
        <strong>{u.display_name || u.username}</strong>
        {u.display_name && <span className="muted small"> {u.username}</span>}
        {u.self && <> <Chip tone="info">вы</Chip></>}
        {u.disabled && <> <Chip tone="warn">отключён</Chip></>}
      </td>
      <td>{ROLE_LABEL[u.role]}</td>
      <td>{person ? person.name : <span className="muted">—</span>}</td>
      <td>
        <span className="chips-inline">
          {u.password && <Chip tone="muted">пароль</Chip>}
          {u.oidc.map((o) => <Chip key={o.issuer} tone="muted" title={o.issuer}>OIDC{o.email ? `: ${o.email}` : ""}</Chip>)}
        </span>
      </td>
      <td><RelTime at={u.created_at} /></td>
      <td className="num">
        {confirm ? (
          <ConfirmPrompt confirm="Удалить" busy={busy} onCancel={() => setConfirm(false)}
            onConfirm={() => run(() => api.userDelete({ id: u.id }), `«${u.username}» удалён`).then((ok) => ok && onChanged())} />
        ) : (
          <span className="confirm">
            <button type="button" className="button small" onClick={onEdit}>Изменить</button>
            {!u.self && <button type="button" className="button small" onClick={() => setConfirm(true)}>Удалить</button>}
          </span>
        )}
      </td>
    </tr>
  );
}

export function UsersPage() {
  const poll = usePoll(["users"], (s) => api.users(s), 0);
  const [draft, setDraft] = useState<Draft>();
  const [formKey, setFormKey] = useState(0);
  const users = poll.data?.users ?? [];
  const people = poll.data?.people ?? [];
  const edit = (d: Draft) => {
    setDraft(d);
    setFormKey((k) => k + 1);
  };
  const done = () => {
    setDraft(undefined);
    poll.refresh();
  };
  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <h1>Пользователи</h1>
          <p className="muted small">
            Участник управляет станциями и видит только своего человека; администратор — всё.
            {poll.data?.oidc && " Вход через провайдера заводит пользователя сам, роль берётся из его ролей у провайдера."}
          </p>
        </div>
        <button type="button" className="button primary" onClick={() => edit(EMPTY)}>Завести пользователя</button>
      </div>
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!poll.data && poll.loading && <Empty>Загружаю…</Empty>}
      {poll.data && (
        <div className="lower-grid people-grid">
          <Card title="Все" extra={<Chip tone="muted">{users.length}</Chip>}>
            <div className="scroll-x">
              <table className="table compact">
                <thead><tr><th>Пользователь</th><th>Роль</th><th>Человек</th><th>Вход</th><th>Заведён</th><th /></tr></thead>
                <tbody>
                  {users.map((u) => (
                    <UserRowView key={u.id} u={u} people={people} onEdit={() => edit(draftOf(u))} onChanged={poll.refresh} />
                  ))}
                </tbody>
              </table>
            </div>
          </Card>
          {draft && (
            <Card title={draft.id ? `Изменить «${draft.username}»` : "Новый пользователь"}>
              <UserForm key={formKey} draft={draft} people={people} password={poll.data.password_login} onDone={done} />
            </Card>
          )}
        </div>
      )}
    </div>
  );
}
