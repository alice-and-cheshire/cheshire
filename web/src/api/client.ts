import type {
  AdminStations, AlarmBody, AnnounceBody, ChildBody, DeviceBody, DisplayBody, DNDBody, EnrollBody, History, IDBody,
  IntegrationSettings, IntegrationSettingsSaved, LogList, LoginBody, Me, MemoryDeleteBody, NoiseBody, OkResponse, Overview, PasswordBody, SettingsList,
  SettingsSaveBody, SettingsSaved, SetupBody, SleepBody, SpotifyAccounts, SpotifyAccountSaveBody, SpotifyLinkBody,
  SpotifyLinkStarted, SpotifyPairStarted, StationOrderBody, StationPairBody, StationSaveBody, StationTokenResponse,
  StopBody, TokenCreateBody, TokenCreated, TokenList, Turn, TurnList, UserList, UserSaveBody, Voices, VolumeBody,
} from "./types";

/**
 * The transport is the same as fetch. It is replaced in mock mode and in tests, so that
 * the client does not know where the answers come from.
 */
export type Transport = (input: string, init: RequestInit) => Promise<Response>;

/** A request error: status 0 means the hub did not answer at all (network, timeout). */
export class ApiError extends Error {
  constructor(message: string, readonly status: number) {
    super(message);
    this.name = "ApiError";
  }
  get offline(): boolean {
    return this.status === 0;
  }
}

export const REQUEST_TIMEOUT_MS = 10_000;

export interface TurnQuery {
  limit?: number;
  before?: string;
  device_id?: string;
  route?: string;
  q?: string;
}

export interface LogQuery {
  device_id?: string;
  level?: string;
  limit?: number;
}

/** A query string without empty values: the hub treats an empty parameter as a filter. */
export function query(params: Record<string, string | number | undefined | null>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === "") continue;
    sp.set(k, String(v));
  }
  const s = sp.toString();
  return s ? `?${s}` : "";
}

export class Client {
  /**
   * The session ended (a 401 not from /ui/api/auth/* itself): the app re-reads "who am I" and
   * shows the login page.
   */
  onUnauthorized?: () => void;

  constructor(private readonly transport: Transport) {}

  /**
   * A request to /ui/api: a timeout (10 s by default; server and provider checks wait
   * longer), cancellation by the caller, the hub's error text, 401 → onUnauthorized. One for all
   * sections of the API (mcp.ts and providers.ts build their methods on it).
   */
  async request<T>(path: string, init: RequestInit = {}, signal?: AbortSignal, timeoutMs = REQUEST_TIMEOUT_MS): Promise<T> {
    const timeout = AbortSignal.timeout(timeoutMs);
    const sig = signal ? AbortSignal.any([signal, timeout]) : timeout;
    let res: Response;
    try {
      res = await this.transport(path, {
        ...init,
        signal: sig,
        headers: { Accept: "application/json", ...(init.headers as Record<string, string> | undefined) },
      });
    } catch (err) {
      // Cancellation by the caller is passed through as is: it is not "the hub is unavailable".
      if (signal?.aborted) throw err;
      const msg = timeout.aborted ? `хаб не ответил за ${Math.round(timeoutMs / 1000)} с` : "хаб недоступен";
      throw new ApiError(msg, 0);
    }
    if (!res.ok) {
      if (res.status === 401 && !path.startsWith("/ui/api/auth/")) this.onUnauthorized?.();
      let msg = `HTTP ${res.status}`;
      try {
        const body = (await res.json()) as OkResponse;
        if (body?.error) msg = body.error;
      } catch {
        // the body is not JSON: keep the status code
      }
      throw new ApiError(msg, res.status);
    }
    if (res.status === 204) return undefined as T;
    return (await res.json()) as T;
  }

  private post(path: string, body: unknown): Promise<OkResponse> {
    return this.postJSON<OkResponse>(path, body);
  }

  /** POST with a JSON body and a JSON answer. */
  postJSON<T>(path: string, body: unknown, timeoutMs?: number): Promise<T> {
    return this.request<T>(path, {
      method: "POST",
      // The hub accepts POST only with application/json: that is its CSRF protection.
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }, undefined, timeoutMs);
  }

  overview(signal?: AbortSignal) {
    return this.request<Overview>("/ui/api/overview", {}, signal);
  }
  history(deviceId: string, minutes: number, signal?: AbortSignal) {
    return this.request<History>(
      `/ui/api/stations/${encodeURIComponent(deviceId)}/history${query({ minutes })}`, {}, signal);
  }
  turns(q: TurnQuery, signal?: AbortSignal) {
    return this.request<TurnList>(`/ui/api/turns${query({ ...q })}`, {}, signal);
  }
  turn(id: string, signal?: AbortSignal) {
    return this.request<Turn>(`/ui/api/turns/${encodeURIComponent(id)}`, {}, signal);
  }
  logs(q: LogQuery, signal?: AbortSignal) {
    return this.request<LogList>(`/ui/api/logs${query({ ...q })}`, {}, signal);
  }
  voices(signal?: AbortSignal) {
    return this.request<Voices>("/ui/api/voices", {}, signal);
  }

  announce(body: AnnounceBody) { return this.post("/ui/api/announce", body); }
  volume(body: VolumeBody) { return this.post("/ui/api/volume", body); }
  stop(body: StopBody) { return this.post("/ui/api/stop", body); }
  display(body: DisplayBody) { return this.post("/ui/api/display", body); }
  listen(body: DeviceBody) { return this.post("/ui/api/listen", body); }
  update(body: DeviceBody) { return this.post("/ui/api/update", body); }
  alarm(body: AlarmBody) { return this.post("/ui/api/alarm", body); }
  dnd(body: DNDBody) { return this.post("/ui/api/dnd", body); }
  noise(body: NoiseBody) { return this.post("/ui/api/noise", body); }
  sleep(body: SleepBody) { return this.post("/ui/api/sleep", body); }
  voiceEnroll(body: EnrollBody) { return this.post("/ui/api/voices/enroll", body); }
  voiceCancel(body: DeviceBody) { return this.post("/ui/api/voices/cancel", body); }
  voiceDelete(body: IDBody) { return this.post("/ui/api/voices/delete", body); }
  voiceChild(body: ChildBody) { return this.post("/ui/api/voices/child", body); }
  voiceMemoryDelete(body: MemoryDeleteBody) { return this.post("/ui/api/voices/memory/delete", body); }

  // Spotify accounts: a member gets their own, an admin all of them.
  spotifyAccounts(signal?: AbortSignal) { return this.request<SpotifyAccounts>("/ui/api/spotify/accounts", {}, signal); }
  /** Start linking: the URL of the Spotify login page, which the UI navigates to itself. */
  spotifyLink(body: SpotifyLinkBody) { return this.postJSON<SpotifyLinkStarted>("/ui/api/spotify/link", body); }
  spotifyAccountSave(body: SpotifyAccountSaveBody) { return this.post("/ui/api/spotify/accounts/save", body); }
  spotifyAccountDelete(body: IDBody) { return this.post("/ui/api/spotify/accounts/delete", body); }
  spotifyAccountPair(body: IDBody) { return this.postJSON<SpotifyPairStarted>("/ui/api/spotify/accounts/pair", body); }

  // Login and your own tokens.
  me(signal?: AbortSignal) { return this.request<Me>("/ui/api/auth/me", {}, signal); }
  login(body: LoginBody) { return this.postJSON<Me>("/ui/api/auth/login", body); }
  logout() { return this.post("/ui/api/auth/logout", {}); }
  setup(body: SetupBody) { return this.postJSON<Me>("/ui/api/auth/setup", body); }
  password(body: PasswordBody) { return this.post("/ui/api/auth/password", body); }
  tokens(signal?: AbortSignal) { return this.request<TokenList>("/ui/api/auth/tokens", {}, signal); }
  tokenCreate(body: TokenCreateBody) { return this.postJSON<TokenCreated>("/ui/api/auth/tokens/create", body); }
  tokenDelete(body: IDBody) { return this.post("/ui/api/auth/tokens/delete", body); }

  // Admin: users, settings, the station registry, restart.
  users(signal?: AbortSignal) { return this.request<UserList>("/ui/api/users", {}, signal); }
  userSave(body: UserSaveBody) { return this.post("/ui/api/users/save", body); }
  userDelete(body: IDBody) { return this.post("/ui/api/users/delete", body); }
  settings(signal?: AbortSignal) { return this.request<SettingsList>("/ui/api/settings", {}, signal); }
  settingsSave(body: SettingsSaveBody) { return this.postJSON<SettingsSaved>("/ui/api/settings/save", body); }
  integrationSettings(signal?: AbortSignal) { return this.request<IntegrationSettings>("/ui/api/integrations/settings", {}, signal); }
  integrationSettingsSave(body: SettingsSaveBody) {
    return this.postJSON<IntegrationSettingsSaved>("/ui/api/integrations/settings/save", body);
  }
  restart() { return this.post("/ui/api/admin/restart", {}); }
  adminStations(signal?: AbortSignal) { return this.request<AdminStations>("/ui/api/admin/stations", {}, signal); }
  stationSave(body: StationSaveBody) { return this.postJSON<StationTokenResponse>("/ui/api/admin/stations/save", body); }
  stationRotate(body: DeviceBody) { return this.postJSON<StationTokenResponse>("/ui/api/admin/stations/rotate", body); }
  stationDelete(body: DeviceBody) { return this.post("/ui/api/admin/stations/delete", body); }
  stationPair(body: StationPairBody) { return this.post("/ui/api/admin/stations/pair", body); }
  stationRevoke(body: DeviceBody) { return this.post("/ui/api/admin/stations/revoke", body); }
  stationOrder(body: StationOrderBody) { return this.post("/ui/api/admin/stations/order", body); }
}

/** Login through the OIDC provider: a full navigation, and back here after login. */
export function oidcLoginURL(back: string): string {
  return `/auth/oidc/login${query({ next: back })}`;
}

/** URL of a turn's recording: given to <audio> directly, not through the client. */
export function turnAudioURL(id: string): string {
  return `/ui/api/turns/${encodeURIComponent(id)}/audio`;
}

/**
 * The app's transport. In mock mode (VITE_MOCK=1) the fixture modules are loaded
 * dynamically, each API section its own; in the production build the condition is
 * the constant false, and the fixtures do not get into the bundle.
 */
function appTransport(): Transport {
  if (import.meta.env.VITE_MOCK === "1") {
    const base = import("./mock");
    const mcp = import("./mcp.mock");
    const providers = import("./providers.mock");
    const reports = import("./reports.mock");
    return async (input, init) => {
      if (input.startsWith("/ui/api/mcp/")) return (await mcp).mockMcp(input, init);
      if (input.startsWith("/ui/api/providers")) return (await providers).providersMock(input, init);
      if (input.startsWith("/ui/api/reports")) return (await reports).reportsMock(input, init);
      return (await base).mockTransport(input, init);
    };
  }
  return (input, init) => fetch(input, init);
}

export const api = new Client(appTransport());
