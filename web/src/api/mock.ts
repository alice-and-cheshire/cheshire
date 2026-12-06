import overviewFixture from "../fixtures/overview.json";
import turnsFixture from "../fixtures/turns.json";
import logsFixture from "../fixtures/logs.json";
import { syntheticHistory } from "../fixtures/history";
import type { LogLine, Overview, Station, Turn, TurnSummary, Voices } from "./types";
import { adminMock } from "./mock_admin";
import { spotifyMock } from "./mock_spotify";

// A mock hub for `VITE_MOCK=1 npm run dev`: answers per docs/ui-api.md from the
// fixtures, the fixture times shifted to "now", POSTs change the state in memory.
// `localStorage.mockOffline = "1"` in the console makes the hub "not answer" (to check the banner).

const ISO = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$/;

/** Shifts every RFC 3339 string in the tree by delta ms. */
export function shiftTimes<T>(value: T, delta: number): T {
  if (typeof value === "string") {
    return (ISO.test(value) ? new Date(Date.parse(value) + delta).toISOString() : value) as T;
  }
  if (Array.isArray(value)) return value.map((v) => shiftTimes(v, delta)) as T;
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) out[k] = shiftTimes(v, delta);
    return out as T;
  }
  return value;
}

export function summarize(t: Turn): TurnSummary {
  return {
    id: t.id, at: t.at, device_id: t.device_id, station: t.station, text: t.text, answer: t.answer,
    route: t.route, outcome: t.outcome, error: t.error, total_ms: t.timings?.total_ms,
    tools: t.tools?.map((x) => x.name), has_audio: t.has_audio, speaker: t.speaker,
  };
}

const delta = Date.now() - Date.parse(overviewFixture.at);
const state = {
  overview: shiftTimes(overviewFixture as unknown as Overview, delta),
  turns: shiftTimes(turnsFixture as unknown as Turn[], delta),
  logs: shiftTimes(logsFixture as unknown as LogLine[], delta),
};
let seq = 0;
const voices: Required<Pick<Voices, "profiles" | "enrollments">> & Voices = {
  profiles: [
    { id: "9f2c11ab", name: "Глаша", samples: 3, child: false, model: "ecapa-tdnn-seq-1", created_at: new Date(Date.now() - 86_400_000 * 3).toISOString(), updated_at: new Date(Date.now() - 86_400_000).toISOString(),
      last_seen: new Date(Date.now() - 3_600_000).toISOString(),
      facts: [
        { id: "f1", text: "не ест мясо", created_at: new Date(Date.now() - 86_400_000 * 2).toISOString() },
        { id: "f2", text: "любит джаз", created_at: new Date(Date.now() - 86_400_000).toISOString() },
      ] },
    { id: "51de0a77", name: "Федя", samples: 6, child: true, created_at: new Date(Date.now() - 86_400_000 * 9).toISOString(), updated_at: new Date(Date.now() - 86_400_000 * 2).toISOString(), facts: [] },
  ],
  enrollments: [],
  threshold: 0.6, margin: 0.05, samples_needed: 3, child_score: 0.8, child_by_voice: true,
};

function station(id: string): Station | undefined {
  return state.overview.stations?.find((s) => s.device_id === id);
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** Keeps the snapshot alive: online stations "send" telemetry, timers expire. */
function tick(now: number) {
  const ov = state.overview;
  ov.at = new Date(now).toISOString();
  for (const st of ov.stations ?? []) {
    st.timers = st.timers?.filter((t) => Date.parse(t.fires_at) > now);
    const t = st.telemetry;
    if (!st.online || !t) continue;
    t.at = new Date(now - 4000).toISOString();
    const j = (v: number | undefined, spread: number) => (v === undefined ? v : Math.round((v + (Math.random() - 0.5) * spread) * 10) / 10);
    t.cpu_percent = Math.max(0, j(t.cpu_percent, 6) ?? 0);
    t.soc_temp_c = j(t.soc_temp_c, 0.4) ?? t.soc_temp_c;
    t.wifi_rssi_dbm = Math.round(j(t.wifi_rssi_dbm, 2) ?? -60);
    if (t.audio) t.audio.mic_rms = Math.max(0, Math.round(j(t.audio.mic_rms, 6) ?? 0));
  }
}

function addTurn(st: Station, text: string, answer: string, route = "llm") {
  const now = Date.now();
  seq++;
  const turn: Turn = {
    id: `01MOCK${now.toString(36).toUpperCase()}${seq}`,
    trace_id: Array.from({ length: 32 }, () => Math.floor(Math.random() * 16).toString(16)).join(""),
    at: new Date(now).toISOString(), device_id: st.device_id, station: st.name, room: st.room,
    firmware: st.firmware, start: route === "hub" ? "hub" : "button", end_reason: "silence", end_detector: "neural_vad",
    text, stt_text: text, stt_backend: "whisper", answer, route, outcome: "ok",
    model: "claude-haiku-5-5", effort: "low",
    timings: { utterance_ms: 1500, stt_ms: 390, agent_ms: 1200, first_sentence_ms: 950, first_audio_ms: 1250, total_ms: 2100 },
    tokens: { input: 4000, cached: 3800, output: 25 },
    followup: false, followup_depth: 0, has_audio: false,
  };
  state.turns.unshift(turn);
  st.last_turn = { id: turn.id, at: turn.at, route, total_ms: 2100 };
}

/** A turn scenario: listening → thinking → speaking → idle, and a journal record at the end. */
function playTurn(st: Station, text: string, answer: string) {
  st.state = "listening";
  setTimeout(() => { st.state = "thinking"; }, 3000);
  setTimeout(() => { st.state = "speaking"; addTurn(st, text, answer); }, 5000);
  setTimeout(() => { if (st.state === "speaking") st.state = "idle"; }, 9000);
}

async function handlePost(path: string, body: Record<string, unknown>): Promise<Response> {
  const id = typeof body.device_id === "string" ? body.device_id : "";
  const st = id ? station(id) : undefined;
  if (id && !st) return json({ error: "станция не найдена" }, 404);
  if (st && !st.online) return json({ error: `станция ${st.name} не в сети` }, 409);
  switch (path) {
    case "/ui/api/volume": {
      const level = Number(body.level);
      if (!st || !Number.isFinite(level) || level < 0 || level > 100) return json({ error: "level 0..100" }, 400);
      setTimeout(() => { st.volume = level; }, 600);
      return json({ ok: true });
    }
    case "/ui/api/stop":
      for (const s of state.overview.stations ?? []) if (!st || s === st) if (s.online && s.state !== "muted") s.state = "idle";
      return json({ ok: true });
    case "/ui/api/listen":
      if (!st) return json({ error: "device_id обязателен" }, 400);
      playTurn(st, "Сколько градусов на улице?", "Сейчас минус один, облачно.");
      return json({ ok: true });
    case "/ui/api/update":
      if (!st) return json({ error: "device_id обязателен" }, 400);
      st.update_state = "offered";
      st.update_offered_at = new Date().toISOString();
      setTimeout(() => { st.update_state = "downloading"; }, 3000);
      setTimeout(() => {
        st.firmware = state.overview.hub?.bundle_version; st.outdated = false; st.update_state = "idle";
        st.connected_since = new Date().toISOString();
      }, 12000);
      return json({ ok: true });
    case "/ui/api/announce": {
      const text = String(body.text ?? "").trim();
      if (!text) return json({ error: "пустой текст" }, 400);
      const ids = Array.isArray(body.device_ids) ? (body.device_ids as string[]) : [];
      const targets = (state.overview.stations ?? []).filter((s) => s.online && (ids.length === 0 || ids.includes(s.device_id)));
      if (!targets.length) return json({ error: "нет станций в сети" }, 409);
      for (const s of targets) {
        s.state = "speaking";
        setTimeout(() => { if (s.state === "speaking") s.state = "idle"; }, 4000);
      }
      return json({ ok: true });
    }
    case "/ui/api/alarm":
      if (!st) return json({ error: "device_id обязателен" }, 400);
      if (!st.ringing?.length) return json({ error: "сейчас ничего не звонит" }, 409);
      st.ringing = [];
      return json({ ok: true });
    case "/ui/api/dnd":
      if (!st || typeof body.on !== "boolean") return json({ error: "нужны device_id и on" }, 400);
      st.dnd = { ...st.dnd, on: body.on };
      return json({ ok: true });
    case "/ui/api/noise": {
      if (!st) return json({ error: "device_id обязателен" }, 400);
      const color = String(body.color ?? "");
      if (color && !["white", "pink", "brown"].includes(color)) return json({ error: "шум: white | pink | brown" }, 400);
      st.noise = color || undefined;
      return json({ ok: true });
    }
    case "/ui/api/sleep": {
      const minutes = Number(body.minutes);
      if (!st || !Number.isFinite(minutes) || minutes < 0 || minutes > 480) return json({ error: "minutes 0..480" }, 400);
      st.sleep_at = minutes ? new Date(Date.now() + minutes * 60_000).toISOString() : undefined;
      return json({ ok: true });
    }
    case "/ui/api/voices/enroll": {
      const name = String(body.name ?? "").trim();
      if (!st || !name) return json({ error: "нужно имя до 40 символов" }, 400);
      const e = { device_id: st.device_id, station: st.name, name, samples: 0, needed: 3, started_at: new Date().toISOString() };
      voices.enrollments = [...voices.enrollments.filter((x) => x.device_id !== st.device_id), e];
      // Scenario: the station hears three utterances with pauses, then the profile appears.
      for (const n of [1, 2, 3]) {
        setTimeout(() => {
          const cur = voices.enrollments.find((x) => x === e);
          if (!cur) return;
          cur.samples = n;
          if (n === 3) {
            voices.enrollments = voices.enrollments.filter((x) => x !== e);
            const old = voices.profiles.find((p) => p.name.toLowerCase() === name.toLowerCase());
            if (old) old.samples = (old.samples ?? 0) + 3;
            else voices.profiles.push({ id: Math.random().toString(16).slice(2, 10), name, samples: 3, model: "ecapa-tdnn-seq-1", created_at: new Date().toISOString(), updated_at: new Date().toISOString() });
          }
        }, n * 4000);
      }
      return json({ ok: true });
    }
    case "/ui/api/voices/cancel": {
      const before = voices.enrollments.length;
      voices.enrollments = voices.enrollments.filter((x) => x.device_id !== id);
      return before === voices.enrollments.length ? json({ error: "записи на этой станции нет" }, 404) : json({ ok: true });
    }
    case "/ui/api/voices/child": {
      const p = voices.profiles.find((x) => x.id === body.id);
      if (!p) return json({ error: "voices: нет такого профиля" }, 404);
      p.child = Boolean(body.child);
      return json({ ok: true });
    }
    case "/ui/api/voices/memory/delete": {
      const p = voices.profiles.find((x) => x.id === body.id);
      if (!p) return json({ error: "voices: нет такого профиля" }, 404);
      if (body.all) p.facts = [];
      else if (body.fact_id) {
        const before = p.facts?.length ?? 0;
        p.facts = (p.facts ?? []).filter((f) => f.id !== body.fact_id);
        if (before === p.facts.length) return json({ error: "такого факта нет" }, 404);
      } else return json({ error: "нужен fact_id или all" }, 400);
      return json({ ok: true });
    }
    case "/ui/api/voices/delete": {
      const before = voices.profiles.length;
      voices.profiles = voices.profiles.filter((p) => p.id !== body.id);
      return before === voices.profiles.length ? json({ error: "voices: нет такого профиля" }, 404) : json({ ok: true });
    }
    case "/ui/api/display":
      if (!st) return json({ error: "device_id обязателен" }, 400);
      if (st.platform !== "cucumber") return json({ error: "у станции нет дисплея" }, 400);
      return json({ ok: true });
  }
  return json({ error: "not found" }, 404);
}

function handleGet(url: URL): Response {
  const p = url.pathname;
  const sp = url.searchParams;
  if (p === "/ui/api/overview") return json(state.overview);
  if (p === "/ui/api/voices") return json(voices);
  let m = /^\/ui\/api\/stations\/([^/]+)\/history$/.exec(p);
  if (m) {
    const st = station(decodeURIComponent(m[1]!));
    if (!st) return json({ error: "станция не найдена" }, 404);
    const minutes = Math.min(1440, Math.max(1, Number(sp.get("minutes") ?? 60) || 60));
    return json({ points: syntheticHistory(st, Date.now(), minutes) });
  }
  if (p === "/ui/api/turns") {
    const limit = Math.min(200, Number(sp.get("limit") ?? 50) || 50);
    const before = sp.get("before");
    const dev = sp.get("device_id");
    const route = sp.get("route");
    const q = sp.get("q")?.toLowerCase();
    const list = state.turns
      .filter((t) => !before || Date.parse(t.at) < Date.parse(before))
      .filter((t) => !dev || t.device_id === dev)
      .filter((t) => !route || t.route === route)
      .filter((t) => !q || `${t.text ?? ""} ${t.answer ?? ""}`.toLowerCase().includes(q))
      .slice(0, limit)
      .map(summarize);
    return json({ turns: list, store: state.overview.hub?.turn_store ?? "memory" });
  }
  m = /^\/ui\/api\/turns\/([^/]+)$/.exec(p);
  if (m) {
    const t = state.turns.find((x) => x.id === decodeURIComponent(m![1]!));
    return t ? json(t) : json({ error: "ход не найден" }, 404);
  }
  if (p === "/ui/api/logs") {
    const dev = sp.get("device_id");
    const level = sp.get("level");
    const limit = Math.min(2000, Number(sp.get("limit") ?? 200) || 200);
    const lines = state.logs
      .filter((l) => !dev || l.device_id === dev)
      .filter((l) => level !== "ERROR" || l.level === "ERROR")
      .slice(0, limit);
    return json({ lines });
  }
  return json({ error: "not found" }, 404);
}

function mockOffline(): boolean {
  try {
    return localStorage.getItem("mockOffline") === "1";
  } catch {
    return false; // storage unavailable (iframe, private mode)
  }
}

export async function mockTransport(input: string, init: RequestInit): Promise<Response> {
  await sleep(120 + Math.random() * 200);
  if (init.signal?.aborted) throw new DOMException("aborted", "AbortError");
  if (mockOffline()) throw new TypeError("Failed to fetch");
  const url = new URL(input, location.origin);
  tick(Date.now());
  const method = init.method ?? "GET";
  const body = method === "POST" ? (JSON.parse(String(init.body ?? "{}")) as Record<string, unknown>) : {};
  const admin = adminMock(method, url.pathname, body) ?? spotifyMock(method, url.pathname, body);
  if (admin) return json(admin[0], admin[1]);
  if (method === "POST") {
    const ct = new Headers(init.headers).get("Content-Type");
    if (ct !== "application/json") return json({ error: "Content-Type должен быть application/json" }, 415);
    return handlePost(url.pathname, body);
  }
  return handleGet(url);
}
