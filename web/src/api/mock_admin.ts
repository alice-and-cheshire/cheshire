import type { AdminStations, ApiToken, Me, SettingKey, SettingsSaveBody, UserRow } from "./types";

// A mock hub for the login and admin pages (`VITE_MOCK=1 npm run dev`): a logged-in
// admin, two users, a few settings and the station registry in memory.
// `localStorage.mockLogin = "1"` shows the login page (any password of 8 characters or more).

const now = () => new Date().toISOString();

const me: Me = { user: "admin", id: "u1", display_name: "Админ", role: "admin", auth: "required", oidc: true, setup: false, password_login: true, password: true };

const users: UserRow[] = [
  { id: "u1", username: "admin", display_name: "Админ", role: "admin", disabled: false, password: true, oidc: [], self: true,
    created_at: new Date(Date.now() - 86_400_000 * 30).toISOString(), updated_at: now() },
  { id: "u2", username: "glasha", display_name: "Глаша", role: "member", person_id: "9f2c11ab", disabled: false, password: false,
    oidc: [{ issuer: "https://idp.example.lan/realms/home", email: "glasha@example.lan" }], self: false,
    created_at: new Date(Date.now() - 86_400_000 * 3).toISOString(), updated_at: now() },
];

const tokens: ApiToken[] = [{ id: "t1", name: "home-assistant", created_at: new Date(Date.now() - 86_400_000 * 10).toISOString(), last_used_at: now() }];

/** A catalog key for the mock: the source by whether it is set, "read-only" as the hub decides. */
function key(x: Partial<SettingKey> & { name: string; group: string }): SettingKey {
  const source = x.source ?? (x.set ? "store" : "default");
  const readonly = source === "env" || Boolean(x.bootstrap || x.env_only || x.managed_by);
  return { type: "string", doc: "", secret: false, bootstrap: false, set: source !== "default", source, readonly, ...x };
}

const keys: SettingKey[] = [
  key({ name: "SPEACHES_URL", group: "speech", type: "url", doc: "OpenAI-compatible STT base URL (…/v1) for /audio/transcriptions.",
    value: "http://stt.example.lan:8000/v1", source: "env", managed_by: "providers" }),
  // Home Assistant and Spotify: edited on the Integrations page.
  key({ name: "HASS_URL", group: "homeassistant", type: "url", doc: "Home Assistant base URL; required when HASS_TOKEN is set.",
    value: "http://ha.example.lan:8123", source: "store", managed_by: "integrations" }),
  key({ name: "HASS_TOKEN", group: "homeassistant", doc: "Home Assistant long-lived access token; empty turns smart-home features off.", secret: true,
    source: "store", managed_by: "integrations" }),
  key({ name: "MQTT_BROKER", group: "homeassistant", type: "url", doc: "MQTT broker for Home Assistant discovery (tcp://host:1883); empty turns it off.",
    value: "tcp://mqtt.example.lan:1883", source: "env", managed_by: "integrations", stored_too: true }),
  key({ name: "MQTT_USERNAME", group: "homeassistant", doc: "MQTT user name.", value: "cheshire", source: "store", managed_by: "integrations" }),
  key({ name: "MQTT_PASSWORD", group: "homeassistant", doc: "MQTT password.", secret: true, source: "store", managed_by: "integrations" }),
  key({ name: "CHESHIRE_HA_AUTOMATIONS", group: "homeassistant", type: "bool", default: "false", managed_by: "integrations",
    doc: "The assistant creates and deletes its own HA automations and scripts by voice (ha_automation); needs an admin HA token." }),
  key({ name: "SPOTIFY_CLIENT_ID", group: "music", doc: "Spotify app client id.", value: "0f3c9a51d2e84b7c9a1e6f2d3b4c5a6e", source: "store", managed_by: "integrations" }),
  key({ name: "SPOTIFY_CLIENT_SECRET", group: "music", doc: "Spotify app client secret.", secret: true, source: "store", managed_by: "integrations" }),
  key({ name: "SOLOIST_API_KEY", group: "music", doc: "Soloist API key of the Premium account.", secret: true, managed_by: "integrations" }),
  // Home.
  key({ name: "WEATHER_CITY", group: "home", doc: "Home city: the agent's prompt names it, and weather tools get it for questions that name no city; empty means the agent asks.", value: "Berlin", source: "store" }),
  key({ name: "HOME_TIMEZONE", group: "home", doc: "IANA time zone of home (Europe/Berlin); empty means the process time zone.", value: "Europe/Berlin", source: "env" }),
  // Stations.
  key({ name: "CHESHIRE_STATIONS", group: "stations", type: "text", doc: "Station registry id:name:room:token;… (env only deployments); when set it overrides the stored registry.",
    secret: true, managed_by: "stations" }),
  key({ name: "UPDATE_MANIFEST_URL", group: "stations", type: "url", doc: "URL of the signed station update manifest; empty turns updates off.",
    value: "https://hub.example.lan/ota/manifest.json", source: "store" }),
  // Voice.
  key({ name: "CHESHIRE_VOICE_THRESHOLD", group: "voice", type: "float", default: "0.8", doc: "Cosine similarity a voice needs to be recognised, (0,1]." }),
  key({ name: "CHESHIRE_VOICE_MARGIN", group: "voice", type: "float", default: "0.05", doc: "Lead over the second-best profile, [0,1)." }),
  key({ name: "CHESHIRE_CHILD_SCORE", group: "voice", type: "float", default: "0.8", doc: "Age classifier confidence that puts an unknown voice into child mode, (0,1]." }),
  key({ name: "CHESHIRE_CHILD_BY_VOICE", group: "voice", type: "bool", default: "true", doc: "Child mode by the age classifier; false means only by the profile flag." }),
  // Behaviour.
  key({ name: "CHESHIRE_HUB_END_SILENCE_MS", group: "behaviour", type: "int", default: "3000", doc: "End of speech: silence that closes a turn, ms." }),
  key({ name: "CHESHIRE_HUB_VAD_RATIO", group: "behaviour", type: "float", default: "3", doc: "End of speech: frame energy over the noise floor that counts as speech." }),
  key({ name: "CHESHIRE_DND_VOLUME", group: "behaviour", type: "int", default: "25", doc: "Volume cap in do-not-disturb mode, 0..100.", value: "20", source: "store" }),
  key({ name: "CHESHIRE_DND_SCHEDULE", group: "behaviour", type: "text", doc: "Do-not-disturb windows by room, name or device id: bedroom=23:00-07:00;…",
    value: "bedroom=23:00-07:00", source: "store" }),
  key({ name: "CHESHIRE_SELFTEST_INTERVAL", group: "behaviour", type: "duration", default: "5m", doc: "Period of the TTS → STT self-test; 0 turns it off." }),
  // Built-in MCP servers.
  key({ name: "CHESHIRE_MCP_CALC", group: "integrations", type: "bool", default: "true", doc: "Built-in calculator MCP server (arithmetic, units, time until)." }),
  key({ name: "CHESHIRE_MCP_SERVERS", group: "integrations", type: "text", secret: true, env_only: true,
    doc: "JSON array of external MCP server registrations (docs/mcp.md); environment only, read-only in the UI." }),
  key({ name: "CHESHIRE_MCP_UI_STDIO", group: "integrations", type: "bool", default: "false", env_only: true,
    doc: "Allow adding stdio MCP servers (commands the hub runs on its own machine) in the web UI; environment only." }),
  // Login.
  key({ name: "CHESHIRE_AUTH", group: "auth", type: "enum", options: ["required", "off"], default: "required", bootstrap: true,
    doc: "Web UI login: required, or off for a trusted network.", value: "required", source: "env" }),
  key({ name: "CHESHIRE_PUBLIC_URL", group: "auth", type: "url", doc: "Public base URL of the hub; the OIDC redirect URI is this plus /auth/oidc/callback, the Spotify one plus /spotify/callback.",
    value: "https://hub.example.lan", source: "store" }),
  key({ name: "OIDC_ISSUER", group: "auth", type: "url", doc: "OpenID Connect issuer URL (discovery); empty turns OIDC login off.",
    value: "https://idp.example.lan/realms/home", source: "store" }),
  key({ name: "OIDC_CLIENT_ID", group: "auth", doc: "OIDC client id of the hub.", value: "cheshire", source: "store" }),
  key({ name: "OIDC_CLIENT_SECRET", group: "auth", secret: true, doc: "OIDC client secret of the hub.", source: "store" }),
  key({ name: "OIDC_SCOPES", group: "auth", default: "openid profile email", doc: "Space-separated scopes requested at login." }),
  key({ name: "OIDC_ROLES_CLAIM", group: "auth", doc: "Dot path of the roles list in the ID or access token.", value: "realm_access.roles", source: "store" }),
  key({ name: "OIDC_ADMIN_ROLE", group: "auth", doc: "Provider role that makes a user an admin of the hub.", value: "cheshire-admin", source: "store" }),
  key({ name: "OIDC_MEMBER_ROLE", group: "auth", doc: "Provider role that makes a user a member of the hub." }),
  // Observability.
  key({ name: "CLICKHOUSE_URL", group: "observability", type: "url", doc: "ClickHouse HTTP URL the UI reads the turn journal from.",
    value: "http://clickhouse.example.lan:8123", source: "env" }),
  key({ name: "CLICKHOUSE_USER", group: "observability", doc: "ClickHouse user (SELECT on the turn table).", value: "cheshire_ui", source: "env" }),
  key({ name: "CLICKHOUSE_PASSWORD", group: "observability", secret: true, doc: "ClickHouse password.", source: "env" }),
  // Startup.
  key({ name: "LISTEN_ADDR", group: "bootstrap", default: ":9090", bootstrap: true, doc: "Address the hub listens on for station streams, the web UI and /metrics." }),
  key({ name: "CHESHIRE_LOG_LEVEL", group: "bootstrap", type: "enum", default: "info", bootstrap: true, doc: "Log level of the JSON log on stdout.", value: "info", source: "env" }),
  key({ name: "CHESHIRE_DATABASE_URL", group: "bootstrap", secret: true, bootstrap: true, doc: "sqlite:///path/to/file.db or postgres://user:pass@host/db." }),
  key({ name: "CHESHIRE_SECRET_KEY", group: "bootstrap", secret: true, bootstrap: true, doc: "Base64 of 32 bytes that encrypt secrets in the database.", source: "env" }),
  key({ name: "OTEL_EXPORTER_OTLP_ENDPOINT", group: "bootstrap", bootstrap: true, doc: "OTLP endpoint for traces and the turn journal.",
    value: "http://otel.example.lan:4317", source: "env" }),
];
let restartPending = false;

/** The keys of the integrations page: edited there, not just read. */
function integrationKeys(): SettingKey[] {
  return keys.filter((k) => k.managed_by === "integrations")
    .map((k) => ({ ...k, managed_by: undefined, readonly: k.source === "env" }));
}

/** Like the hub: changing HASS_URL or MQTT_BROKER without a new secret clears the stored one. */
function saveIntegrations(body: SettingsSaveBody): [unknown, number] {
  const values = body.values ?? {};
  const cleared: string[] = [];
  for (const [addr, secret] of [["HASS_URL", "HASS_TOKEN"], ["MQTT_BROKER", "MQTT_PASSWORD"]] as const) {
    const a = keys.find((x) => x.name === addr);
    const s = keys.find((x) => x.name === secret);
    if (addr in values && values[addr] !== a?.value && !(secret in values) && s?.set && s.source === "store") {
      Object.assign(s, { source: "default", set: false });
      cleared.push(secret);
    }
  }
  for (const [name, v] of Object.entries(values)) {
    const k = keys.find((x) => x.name === name);
    if (!k || k.managed_by !== "integrations") return [{ error: `${name}: правится на своей странице` }, 409];
    if (k.source === "env") return [{ error: `${name}: задан окружением, правится в деплое` }, 409];
    Object.assign(k, { source: "store", set: true, value: k.secret ? undefined : v });
  }
  for (const name of body.unset ?? []) {
    const k = keys.find((x) => x.name === name);
    if (k) Object.assign(k, { source: "default", set: false, value: undefined });
  }
  restartPending = true;
  const touched = [...Object.keys(values), ...(body.unset ?? [])];
  const applied = touched.some((k) => k === "HASS_URL" || k === "HASS_TOKEN") ? ["home-assistant"] : [];
  return [{ ok: true, restart_required: true, applied, ...(cleared.length ? { cleared } : {}) }, 200];
}

const stations: AdminStations = {
  managed: "store", editable: true,
  stations: [
    { device_id: "R00000000TEST1", name: "Спальня", room: "bedroom", token: true },
    { device_id: "R00000000TEST2", name: "Кабинет", room: "study", token: false },
  ],
  pending: [
    { device_id: "R00000000TEST2", platform: "yandexmini", firmware: "20261206-1", peer: "192.0.2.12",
      since: new Date(Date.now() - 90_000).toISOString(), expires_at: new Date(Date.now() + 510_000).toISOString(), known: true },
    { device_id: "R00000000TEST3", model: "Example SoC board", platform: "cucumber", firmware: "20261206-1", peer: "192.0.2.13",
      since: new Date(Date.now() - 20_000).toISOString(), expires_at: new Date(Date.now() + 580_000).toISOString(), known: false },
    // A request for the id of a station with a valid token: the UI warns that it is most likely not that station.
    { device_id: "R00000000TEST1", platform: "yandexmini", firmware: "20261206-1", peer: "192.0.2.66",
      since: new Date(Date.now() - 5_000).toISOString(), expires_at: new Date(Date.now() + 595_000).toISOString(), known: true,
      has_token: true, online: true },
  ],
};

/** The code the mock stations' clocks "show": in mock mode any six digits except 000000 will do. */
const mockCodeOK = (code: string) => /^\d{6}$/.test(code) && code !== "000000";

function loggedOut(): boolean {
  try {
    return localStorage.getItem("mockLogin") === "1";
  } catch {
    return false;
  }
}

const rnd = () => Math.random().toString(36).slice(2, 12);

/** The mock hub's answer to the login and admin routes; undefined means not our path. */
export function adminMock(method: string, path: string, body: Record<string, unknown>): [unknown, number] | undefined {
  if (method === "GET") {
    switch (path) {
      case "/ui/api/auth/me":
        return [loggedOut() ? { user: "", auth: "required", oidc: true, setup: false, password_login: true, password: false } : me, 200];
      case "/ui/api/auth/tokens":
        return [{ tokens }, 200];
      case "/ui/api/users":
        return [{ users, people: [{ id: "9f2c11ab", name: "Глаша" }, { id: "51de0a77", name: "Федя" }], oidc: true, password_login: true }, 200];
      case "/ui/api/settings":
        return [{ keys, restart_pending: restartPending, database: "sqlite /data/cheshire/cheshire.db" }, 200];
      case "/ui/api/integrations/settings":
        return [{ keys: integrationKeys(), restart_required: restartPending }, 200];
      case "/ui/api/admin/stations":
        return [stations, 200];
    }
    return undefined;
  }
  switch (path) {
    case "/ui/api/auth/login":
      if (String(body.password ?? "").length < 8) return [{ error: "неверное имя или пароль" }, 401];
      localStorage.removeItem("mockLogin");
      return [me, 200];
    case "/ui/api/auth/logout":
      localStorage.setItem("mockLogin", "1");
      return [{ ok: true }, 200];
    case "/ui/api/auth/password":
      return [{ ok: true }, 200];
    case "/ui/api/auth/tokens/create": {
      const t: ApiToken = { id: rnd(), name: String(body.name), created_at: now() };
      tokens.unshift(t);
      return [{ ok: true, id: t.id, token: `chs_${rnd()}${rnd()}${rnd()}` }, 200];
    }
    case "/ui/api/auth/tokens/delete": {
      const i = tokens.findIndex((t) => t.id === body.id);
      if (i < 0) return [{ error: "нет такого токена" }, 404];
      tokens.splice(i, 1);
      return [{ ok: true }, 200];
    }
    case "/ui/api/users/save": {
      const u = users.find((x) => x.id === body.id);
      const fields = { username: String(body.username), display_name: String(body.display_name ?? ""), role: body.role as UserRow["role"],
        person_id: String(body.person_id ?? "") || undefined, disabled: Boolean(body.disabled) };
      if (u) Object.assign(u, fields, { updated_at: now(), password: u.password || Boolean(body.password) });
      else users.push({ ...fields, id: rnd(), password: Boolean(body.password), oidc: [], self: false, created_at: now(), updated_at: now() });
      return [{ ok: true }, 200];
    }
    case "/ui/api/users/delete": {
      const i = users.findIndex((u) => u.id === body.id);
      if (i < 0) return [{ error: "нет такого пользователя" }, 404];
      users.splice(i, 1);
      return [{ ok: true }, 200];
    }
    case "/ui/api/settings/save": {
      const values = (body.values ?? {}) as Record<string, string>;
      for (const [name, v] of Object.entries(values)) {
        const k = keys.find((x) => x.name === name);
        if (!k || k.readonly) return [{ error: `${name}: задан окружением или правится на своей странице` }, 409];
        Object.assign(k, { source: "store", set: true, value: k.secret ? undefined : v });
      }
      for (const name of (body.unset ?? []) as string[]) {
        const k = keys.find((x) => x.name === name);
        if (k) Object.assign(k, { source: "default", set: false, value: undefined });
      }
      restartPending = true;
      return [{ ok: true, restart_pending: true }, 200];
    }
    case "/ui/api/integrations/settings/save":
      return saveIntegrations(body as unknown as SettingsSaveBody);
    case "/ui/api/admin/restart":
      restartPending = false;
      return [{ ok: true }, 200];
    case "/ui/api/admin/stations/save": {
      const id = String(body.device_id ?? "").trim();
      if (!id) return [{ error: "device_id: нужен непустой id" }, 400];
      const s = stations.stations.find((x) => x.device_id === id);
      if (s) {
        Object.assign(s, { name: body.name, room: body.room });
        return [{ ok: true }, 200];
      }
      stations.stations.push({ device_id: id, name: String(body.name ?? ""), room: String(body.room ?? ""), token: true });
      return [body.token ? { ok: true } : { ok: true, token: rnd() + rnd() }, 200];
    }
    case "/ui/api/admin/stations/rotate": {
      const s = stations.stations.find((x) => x.device_id === body.device_id);
      if (!s) return [{ error: "нет такой станции" }, 404];
      s.token = true;
      return [{ ok: true, token: rnd() + rnd() }, 200];
    }
    case "/ui/api/admin/stations/revoke": {
      const s = stations.stations.find((x) => x.device_id === body.device_id);
      if (!s) return [{ error: "нет такой станции" }, 404];
      s.token = false;
      return [{ ok: true }, 200];
    }
    case "/ui/api/admin/stations/pair": {
      const p = stations.pending.find((x) => x.device_id === body.device_id);
      if (!p) return [{ error: "нет такой заявки на привязку: код истёк или станция отключилась" }, 404];
      if (!mockCodeOK(String(body.code ?? ""))) return [{ error: "неверный код привязки" }, 400];
      stations.pending = stations.pending.filter((x) => x !== p);
      const s = stations.stations.find((x) => x.device_id === p.device_id);
      const fields = { name: String(body.name ?? ""), room: String(body.room ?? ""), token: true };
      if (s) Object.assign(s, fields);
      else stations.stations.push({ device_id: p.device_id, ...fields });
      return [{ ok: true }, 200];
    }
    case "/ui/api/admin/stations/delete":
      stations.stations = stations.stations.filter((s) => s.device_id !== body.device_id);
      return [{ ok: true }, 200];
    case "/ui/api/admin/stations/order": {
      const ids = (body.device_ids ?? []) as string[];
      stations.stations = ids.map((id) => stations.stations.find((s) => s.device_id === id)).filter((s) => s !== undefined);
      return [{ ok: true }, 200];
    }
  }
  return undefined;
}
