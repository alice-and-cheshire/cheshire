import { useEffect } from "react";
import { ApiError } from "./api/client";
import { needsLogin, useAuth, AuthProvider } from "./auth";
import { Empty, ErrorBox, RelTime } from "./components/common";
import { AppProvider, OVERVIEW_INTERVAL_MS, useApp } from "./context";
import { useNow } from "./lib/hooks";
import { NESTED_SECTIONS } from "./lib/nav";
import { useRoute, type Route } from "./lib/router";
import { AccountPage } from "./pages/Account";
import { DiagnosticsPage } from "./pages/Diagnostics";
import { IntegrationsPage } from "./pages/Integrations";
import { LoginPage } from "./pages/Login";
import { LogsPage } from "./pages/Logs";
import { PeoplePage } from "./pages/People";
import { ProvidersPage } from "./pages/Providers";
import { ReportsPage } from "./pages/Reports";
import { SettingsPage } from "./pages/Settings";
import { StationsPage } from "./pages/Stations";
import { TurnDetailPage } from "./pages/TurnDetail";
import { TurnsPage } from "./pages/Turns";
import { UsersPage } from "./pages/Users";
import { ToastProvider } from "./components/toast";

// admin: a section for the admin only: other people's conversations and logs, users, settings.
const NAV = [
  { key: "stations", href: "#/", label: "Станции" },
  { key: "turns", href: "#/turns", label: "Разговоры", admin: true },
  { key: "people", href: "#/people", label: "Люди" },
  { key: "diag", href: "#/diag", label: "Диагностика" },
  { key: "logs", href: "#/logs", label: "Логи", admin: true },
  { key: "reports", href: "#/reports", label: "Жалобы", admin: true },
  { key: "integrations", href: "#/integrations", label: "Интеграции", admin: true },
  { key: "providers", href: "#/providers", label: "Провайдеры", admin: true },
  { key: "users", href: "#/users", label: "Пользователи", admin: true },
  { key: "settings", href: "#/settings", label: "Настройки", admin: true },
] as const;

const TITLES: Record<string, string> = {
  stations: "Станции", turns: "Разговоры", people: "Люди", diag: "Диагностика", logs: "Логи", reports: "Жалобы",
  integrations: "Интеграции", providers: "Провайдеры", users: "Пользователи", settings: "Настройки", account: "Профиль",
};
const ADMIN_ONLY = new Set<string>(NAV.filter((n) => "admin" in n && n.admin).map((n) => n.key));

function section(r: Route): string {
  return r.parts[0] ?? "stations";
}

/** The link to the hub: "fresh" means the answer is no older than two polling periods. */
function LiveIndicator() {
  const { at, error } = useApp();
  const now = useNow(1000);
  const fresh = at !== undefined && now - at < OVERVIEW_INTERVAL_MS * 2.5;
  const cls = fresh ? "live" : error ? "down" : "stale";
  const text = fresh ? "на связи" : error ? "нет связи" : "жду хаб";
  return (
    <div className={`live-indicator ${cls}`} role="status" title={at ? `последний ответ ${new Date(at).toLocaleTimeString("ru-RU", { timeZone: "Europe/Berlin" })}` : undefined}>
      <span className="dot" aria-hidden="true" />
      {text}
    </div>
  );
}

function Banner() {
  const { error, at, overview, refresh } = useApp();
  if (!error) return null;
  const offline = error instanceof ApiError && error.offline;
  return (
    <div className="banner" role="alert">
      <span>
        <strong>{offline ? "Хаб не отвечает" : "Хаб ответил ошибкой"}</strong>: {error.message}.
        {overview && at && <> Показаны данные, полученные <RelTime at={new Date(at).toISOString()} />.</>}
      </span>
      <button type="button" className="button small" onClick={refresh}>Повторить</button>
    </div>
  );
}

/** Who is logged in, and logout; with login off, a note saying so. */
function UserMenu() {
  const { me, signedIn, logout } = useAuth();
  if (!signedIn) {
    return me?.auth === "off" ? <span className="user-menu muted" title="CHESHIRE_AUTH=off: UI открыт всем, кто дошёл до хаба">вход выключен</span> : null;
  }
  return (
    <div className="user-menu">
      <a href="#/account" title="профиль: пароль и API-токены">{me?.display_name || me?.user}</a>
      <button type="button" className="button small" onClick={() => void logout()}>Выйти</button>
    </div>
  );
}

function Shell() {
  const route = useRoute();
  const { isAdmin } = useAuth();
  const sec = section(route);
  const turnId = sec === "turns" && isAdmin ? route.parts[1] : undefined;
  const allowed = isAdmin || !ADMIN_ONLY.has(sec);

  const path = route.parts.join("/");

  // Nested pages set the tab title themselves (PageHeader): they know the server and group names.
  useEffect(() => {
    if (!NESTED_SECTIONS.has(sec)) document.title = `${TITLES[sec] ?? "Cheshire"} · Cheshire`;
  }, [sec]);
  // There are more tabs than fit into a narrow header: the current one must be visible.
  useEffect(() => {
    document.querySelector(".tabs .tab[aria-current]")?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [sec]);
  // Navigating from an index is a new page: scroll to the top, like an ordinary link. Filters (query) do not count.
  useEffect(() => {
    if (NESTED_SECTIONS.has(sec)) window.scrollTo(0, 0);
  }, [sec, path]);

  return (
    <>
      {/* Not a link to #main: the hash is taken by routes. */}
      <button type="button" className="skip" onClick={() => document.getElementById("main")?.focus()}>
        К содержимому
      </button>
      <header className="topbar">
        <a className="brand" href="#/" aria-label="Cheshire — станции">
          <span className="brand-mark" aria-hidden="true">C</span>
          <span className="brand-text">
            <strong>Cheshire</strong>
            <small>домашний ассистент</small>
          </span>
        </a>
        <nav className="tabs" aria-label="Разделы">
          {NAV.filter((n) => isAdmin || !ADMIN_ONLY.has(n.key)).map((n) => (
            <a key={n.key} href={n.href} className="tab" aria-current={sec === n.key ? "page" : undefined}>
              {n.label}
            </a>
          ))}
        </nav>
        <LiveIndicator />
        <UserMenu />
      </header>
      <Banner />
      <main id="main" tabIndex={-1}>
        {sec === "stations" && <StationsPage />}
        {sec === "turns" && allowed && <TurnsPage query={route.query} hidden={Boolean(turnId)} />}
        {turnId && <TurnDetailPage key={turnId} id={turnId} />}
        {sec === "diag" && <DiagnosticsPage deviceId={route.parts[1]} query={route.query} />}
        {sec === "logs" && allowed && <LogsPage query={route.query} />}
        {sec === "reports" && allowed && <ReportsPage parts={route.parts} />}
        {sec === "people" && <PeoplePage />}
        {sec === "integrations" && allowed && <IntegrationsPage parts={route.parts} />}
        {sec === "providers" && allowed && <ProvidersPage parts={route.parts} />}
        {sec === "users" && allowed && <UsersPage />}
        {sec === "settings" && allowed && <SettingsPage parts={route.parts} />}
        {sec === "account" && <AccountPage />}
        {TITLES[sec] && !allowed && (
          <div className="page">
            <Empty>Этот раздел — только для администратора. <a href="#/">К станциям</a></Empty>
          </div>
        )}
        {!TITLES[sec] && (
          <div className="page">
            <Empty>Такой страницы нет. <a href="#/">К станциям</a></Empty>
          </div>
        )}
      </main>
    </>
  );
}

/** Login: while it is unclear who this is, wait; login needed, the login page; otherwise the app. */
function Gate() {
  const { me, error, loading, refresh } = useAuth();
  if (!me) {
    return (
      <main id="main" className="login-main" tabIndex={-1}>
        {error ? <ErrorBox error={error} onRetry={() => void refresh()} /> : loading && <Empty>Подключаюсь к хабу…</Empty>}
      </main>
    );
  }
  if (needsLogin(me)) return <LoginPage />;
  return (
    <AppProvider>
      <Shell />
    </AppProvider>
  );
}

export function App() {
  return (
    <ToastProvider>
      <AuthProvider>
        <Gate />
      </AuthProvider>
    </ToastProvider>
  );
}
