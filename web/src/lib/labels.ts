// Labels for API values. An unknown value is shown as is: a hub
// newer than the UI is no reason to hide data.

const STATE: Record<string, string> = {
  idle: "ожидает", listening: "слушает", thinking: "думает", speaking: "говорит",
  muted: "микрофон выкл.", error: "ошибка",
};
export const stateLabel = (s?: string) => (s ? STATE[s] ?? s : "неизвестно");

const PLATFORM: Record<string, string> = { cucumber: "Midi", yandexmini: "Mini" };
export const platformLabel = (p?: string) => (p ? PLATFORM[p] ?? p : "?");
/** Only the Midi has a display with a clock. */
export const hasDisplay = (p?: string) => p === "cucumber";

export const ROUTES = [
  "llm", "local_intent", "time", "stop", "wake_only", "empty", "cancelled", "failed",
  "alarm_stop", "alarm_snooze", "dnd", "voice_enroll", "voice_whoami", "voice_forget",
] as const;
// weather: the direct weather route, removed together with the built-in weather: it remains in old journal turns.
const ROUTE: Record<string, string> = {
  llm: "LLM", local_intent: "локально", time: "время", weather: "погода", stop: "стоп", wake_only: "только имя",
  empty: "пусто", cancelled: "отменён", failed: "сбой", false_wake: "ложная wake",
  alarm_stop: "звонок: стоп", alarm_snooze: "звонок: отложить", dnd: "не беспокоить",
  voice_enroll: "запись голоса", voice_whoami: "кто я", voice_forget: "забыть голос",
};
export const routeLabel = (r?: string) => (r ? ROUTE[r] ?? r : "—");
/** Routes that mean "the turn failed": these are highlighted. */
export const routeTone = (r?: string, error?: string): "bad" | "muted" | "ok" =>
  r === "failed" || error ? "bad" : r === "empty" || r === "cancelled" || r === "wake_only" ? "muted" : "ok";

const KIND: Record<string, string> = { timer: "таймер", alarm: "будильник", reminder: "напоминание" };
export const timerKindLabel = (k?: string) => (k ? KIND[k] ?? k : "таймер");

const NOISE: Record<string, string> = { white: "белый шум", pink: "розовый шум", brown: "коричневый шум" };
export const noiseLabel = (c?: string) => (c ? NOISE[c] ?? c : "");

const FALLBACK: Record<string, string> = { cached: "из кэша", generic: "общая фраза + звук", earcon: "только звук ошибки" };
export const fallbackLabel = (f?: string) => (f ? FALLBACK[f] ?? f : "");

const WEEKDAY = ["", "пн", "вт", "ср", "чт", "пт", "сб", "вс"];
/** «пн–пт», «сб, вс», «каждый день». */
export function weekdaysLabel(days?: number[]): string {
  if (!days || days.length === 0) return "";
  const d = [...new Set(days)].filter((x) => x >= 1 && x <= 7).sort((a, b) => a - b);
  if (d.length === 7) return "каждый день";
  if (d.join() === "1,2,3,4,5") return "пн–пт";
  return d.map((x) => WEEKDAY[x]).join(", ");
}

const MODEL_STATE: Record<string, string> = { active: "активна", disabled: "выключена", absent: "нет файлов", failed: "сбой загрузки" };
export const modelStateLabel = (s: string) => MODEL_STATE[s] ?? s;

const START: Record<string, string> = { wake: "wake word", followup: "продолжение", button: "кнопка", hub: "хаб" };
export const startLabel = (s?: string) => (s ? START[s] ?? s : "—");

const UPDATE: Record<string, string> = { idle: "", offered: "предложено", downloading: "скачивает", installing: "ставит", failed: "сбой" };
export const updateStateLabel = (s?: string) => (s ? UPDATE[s] ?? s : "");

const CHILD_MODE: Record<string, string> = { profile: "по флагу профиля", voice: "по голосу (классификатор уверен)" };
export const childModeLabel = (m?: string) => (m ? CHILD_MODE[m] ?? m : "");

/** «ребёнок, девочка», «взрослый, мужчина», as the speaker's classifier decided. */
export function traitsLabel(t?: { child?: boolean; female?: boolean; adult_confident?: boolean }): string {
  if (!t) return "";
  const age = t.child ? "ребёнок" : t.adult_confident ? "взрослый" : "скорее взрослый";
  const sex = t.child ? (t.female ? "девочка" : "мальчик") : t.female ? "женщина" : "мужчина";
  return `${age}, ${sex}`;
}
