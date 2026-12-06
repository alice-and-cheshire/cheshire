import { useId, useState } from "react";
import { ApiError, api, oidcLoginURL } from "../api/client";
import { Card } from "../components/common";
import { providerOnly as onlyProvider, useAuth } from "../auth";

// Login to the UI: password, the OIDC provider (if configured) and the first run: creating
// the admin with the one-time setup token from the hub's log. With a provider there is no password and
// no setup token (the hub accepts neither): the page is one provider button.

function errorText(e: unknown): string {
  if (e instanceof ApiError && e.status === 429) return "Слишком много попыток: подождите минуту.";
  return e instanceof Error ? e.message : String(e);
}

function LoginForm({ oidc }: { oidc: boolean }) {
  const { refresh } = useAuth();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const id = useId();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.login({ username: username.trim(), password });
      await refresh();
    } catch (err) {
      setError(errorText(err));
      setPassword("");
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="stack" onSubmit={submit}>
      <label htmlFor={`${id}-u`}>Имя</label>
      <input id={`${id}-u`} type="text" autoComplete="username" autoCapitalize="none" spellCheck={false} required
        value={username} onChange={(e) => setUsername(e.target.value)} />
      <label htmlFor={`${id}-p`}>Пароль</label>
      <input id={`${id}-p`} type="password" autoComplete="current-password" required
        value={password} onChange={(e) => setPassword(e.target.value)} />
      {error && <p className="error-text" role="alert">{error}</p>}
      <div className="actions">
        <button className="button primary" type="submit" disabled={busy || !username.trim() || !password}>Войти</button>
        {oidc && <a className="button" href={oidcLoginURL("/" + location.hash)}>Войти через провайдера</a>}
      </div>
    </form>
  );
}

function SetupForm() {
  const { refresh } = useAuth();
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("admin");
  const [display, setDisplay] = useState("");
  const [password, setPassword] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const id = useId();
  const mismatch = repeat !== "" && repeat !== password;
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (mismatch) return;
    setBusy(true);
    setError("");
    try {
      await api.setup({ token: token.trim(), username: username.trim(), display_name: display.trim(), password });
      await refresh();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="stack" onSubmit={submit}>
      <p className="muted small">
        Пользователей ещё нет. Хаб записал в лог одноразовый setup-токен (строка
        «create the first admin with this setup token»): вставьте его и задайте имя и пароль администратора.
      </p>
      <label htmlFor={`${id}-t`}>Setup-токен</label>
      <input id={`${id}-t`} type="text" autoComplete="off" spellCheck={false} required value={token} onChange={(e) => setToken(e.target.value)} />
      <label htmlFor={`${id}-u`}>Имя администратора</label>
      <input id={`${id}-u`} type="text" autoComplete="username" autoCapitalize="none" required value={username} onChange={(e) => setUsername(e.target.value)} />
      <label htmlFor={`${id}-d`}>Как показывать (необязательно)</label>
      <input id={`${id}-d`} type="text" value={display} onChange={(e) => setDisplay(e.target.value)} />
      <label htmlFor={`${id}-p`}>Пароль (от 8 знаков)</label>
      <input id={`${id}-p`} type="password" autoComplete="new-password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} />
      <label htmlFor={`${id}-r`}>Пароль ещё раз</label>
      <input id={`${id}-r`} type="password" autoComplete="new-password" required value={repeat} onChange={(e) => setRepeat(e.target.value)}
        aria-invalid={mismatch} />
      {mismatch && <p className="error-text">Пароли не совпадают.</p>}
      {error && <p className="error-text" role="alert">{error}</p>}
      <div className="actions">
        <button className="button primary" type="submit" disabled={busy || !token.trim() || !username.trim() || password.length < 8 || mismatch || !repeat}>
          Создать администратора
        </button>
      </div>
    </form>
  );
}

/** Login only through the provider: with OIDC, password login and the setup token are off. */
function ProviderOnly() {
  return (
    <div className="stack">
      <p className="muted small">
        Вход — через провайдера. Пользователь заводится при первом входе, роль (и первый администратор) — из его ролей
        у провайдера.
      </p>
      <div className="actions">
        <a className="button primary" href={oidcLoginURL("/" + location.hash)}>Войти через провайдера</a>
      </div>
    </div>
  );
}

export function LoginPage() {
  const { me } = useAuth();
  const providerOnly = onlyProvider(me);
  return (
    <main id="main" className="login-main" tabIndex={-1}>
      <div className="login-box">
        <div className="brand login-brand">
          <span className="brand-mark" aria-hidden="true">C</span>
          <span className="brand-text">
            <strong>Cheshire</strong>
            <small>домашний ассистент</small>
          </span>
        </div>
        <Card title={me?.setup ? "Первый запуск" : "Вход"}>
          {providerOnly && <ProviderOnly />}
          {!providerOnly && me?.setup && me?.oidc && (
            // With a provider, logging in itself creates the first admin: the role comes from the provider. Without this
            // button the first screen demanded the setup token from the log, though it is not needed (2026-12-05).
            <div className="stack">
              <p className="muted small">
                Вход через провайдера заводит пользователя сам: администратором станет тот, у кого есть роль администратора хаба.
              </p>
              <div className="actions">
                <a className="button primary" href={oidcLoginURL("/" + location.hash)}>Войти через провайдера</a>
              </div>
              <p className="muted small">Или создайте локального администратора:</p>
            </div>
          )}
          {!providerOnly && (me?.setup ? <SetupForm /> : <LoginForm oidc={Boolean(me?.oidc)} />)}
        </Card>
      </div>
    </main>
  );
}
