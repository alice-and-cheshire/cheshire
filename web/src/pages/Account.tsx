import { useId, useState } from "react";
import { api } from "../api/client";
import type { ApiToken } from "../api/types";
import { Card, Chip, CopyButton, Empty, ErrorBox, RelTime } from "../components/common";
import { ConfirmButton } from "../components/ConfirmButton";
import { useAction } from "../components/toast";
import { useAuth } from "../auth";
import { usePoll } from "../lib/hooks";

// Profile: your own password and API tokens. Home Assistant and scripts need a token for HubService
// (Announce) and /ui/api: "Authorization: Bearer chs_…", with the owner's rights. The value
// is shown once.

function PasswordForm() {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [run, busy] = useAction();
  const id = useId();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (await run(() => api.password({ current, new: next }), "Пароль сменён; другие сессии закрыты")) {
      setCurrent("");
      setNext("");
    }
  };
  return (
    <form className="stack" onSubmit={submit}>
      <label htmlFor={`${id}-c`}>Текущий пароль</label>
      <input id={`${id}-c`} type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
      <label htmlFor={`${id}-n`}>Новый пароль (от 8 знаков)</label>
      <input id={`${id}-n`} type="password" autoComplete="new-password" minLength={8} value={next} onChange={(e) => setNext(e.target.value)} />
      <div>
        <button className="button primary" type="submit" disabled={busy || next.length < 8}>Сменить пароль</button>
      </div>
    </form>
  );
}

function TokenRow({ t, onChanged }: { t: ApiToken; onChanged: () => void }) {
  const [run, busy] = useAction();
  return (
    <tr>
      <td><strong>{t.name}</strong></td>
      <td><RelTime at={t.created_at} /></td>
      <td>{t.last_used_at ? <RelTime at={t.last_used_at} /> : <span className="muted">не использовался</span>}</td>
      <td>{t.expires_at ? <RelTime at={t.expires_at} /> : <Chip tone="muted">бессрочный</Chip>}</td>
      <td className="num">
        <ConfirmButton confirm="Отозвать" busy={busy}
          onConfirm={() => run(() => api.tokenDelete({ id: t.id }), `Токен «${t.name}» отозван`).then((ok) => ok && onChanged())}>
          Отозвать
        </ConfirmButton>
      </td>
    </tr>
  );
}

function Tokens() {
  const poll = usePoll(["auth", "tokens"], (s) => api.tokens(s), 0);
  const [name, setName] = useState("");
  const [days, setDays] = useState(0);
  const [created, setCreated] = useState<{ name: string; token: string }>();
  const [run, busy] = useAction();
  const id = useId();
  const tokens = poll.data?.tokens ?? [];
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    let value = "";
    if (await run(async () => { value = (await api.tokenCreate({ name: name.trim(), days })).token; })) {
      setCreated({ name: name.trim(), token: value });
      setName("");
      poll.refresh();
    }
  };
  return (
    <Card title="API-токены" extra={<Chip tone="muted">{tokens.length}</Chip>}>
      {poll.error && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {created && (
        <div className="secret-once" role="status">
          <p><strong>Токен «{created.name}»</strong> — скопируйте сейчас: больше хаб его не покажет.</p>
          <code className="wrap">{created.token}</code>
          <div className="actions">
            <CopyButton text={created.token} />
            <button type="button" className="button small" onClick={() => setCreated(undefined)}>Скрыть</button>
          </div>
        </div>
      )}
      {tokens.length === 0 ? (
        <Empty>Токенов нет.</Empty>
      ) : (
        <div className="scroll-x">
          <table className="table compact">
            <thead><tr><th>Имя</th><th>Создан</th><th>Использован</th><th>Истекает</th><th /></tr></thead>
            <tbody>{tokens.map((t) => <TokenRow key={t.id} t={t} onChanged={poll.refresh} />)}</tbody>
          </table>
        </div>
      )}
      <form className="row token-form" onSubmit={submit}>
        <label className="inline" htmlFor={`${id}-n`}>Имя</label>
        <input id={`${id}-n`} type="text" maxLength={64} placeholder="home-assistant" value={name} onChange={(e) => setName(e.target.value)} />
        <label className="inline" htmlFor={`${id}-d`}>Срок</label>
        <select id={`${id}-d`} value={days} onChange={(e) => setDays(Number(e.target.value))}>
          <option value={0}>бессрочный</option>
          <option value={30}>30 дней</option>
          <option value={90}>90 дней</option>
          <option value={365}>год</option>
        </select>
        <button className="button primary" type="submit" disabled={busy || !name.trim()}>Создать токен</button>
      </form>
    </Card>
  );
}

export function AccountPage() {
  const { me, signedIn } = useAuth();
  if (!signedIn) {
    return (
      <div className="page">
        <Empty>Вход выключен (CHESHIRE_AUTH=off): у анонимного администратора нет пароля и токенов.</Empty>
      </div>
    );
  }
  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <h1>Профиль</h1>
          <p className="muted small">
            {me?.display_name || me?.user} · {me?.role === "admin" ? "администратор" : "участник"}
          </p>
        </div>
      </div>
      <div className="lower-grid people-grid">
        <Tokens />
        {me?.password && me.password_login ? (
          <Card title="Пароль"><PasswordForm /></Card>
        ) : (
          <Card title="Пароль">
            <p className="muted">
              {me?.password_login ? "Вход через провайдера: пароля у этого пользователя нет." : "Вход только через провайдера: вход по паролю выключен."}
            </p>
          </Card>
        )}
      </div>
    </div>
  );
}
