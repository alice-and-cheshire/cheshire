// Formatting for people: Russian locale, time in Berlin, where the speakers
// live, whatever the time zone of the phone the hub is opened from.

export const TZ = "Europe/Berlin";
export const DASH = "—";

const absFmt = new Intl.DateTimeFormat("ru-RU", {
  timeZone: TZ, day: "2-digit", month: "2-digit", year: "numeric",
  hour: "2-digit", minute: "2-digit", second: "2-digit",
});
const hmFmt = new Intl.DateTimeFormat("ru-RU", { timeZone: TZ, hour: "2-digit", minute: "2-digit" });
const hmsFmt = new Intl.DateTimeFormat("ru-RU", { timeZone: TZ, hour: "2-digit", minute: "2-digit", second: "2-digit" });
const dayFmt = new Intl.DateTimeFormat("ru-RU", { timeZone: TZ, day: "numeric", month: "short" });
const ymdFmt = new Intl.DateTimeFormat("en-CA", { timeZone: TZ, year: "numeric", month: "2-digit", day: "2-digit" });

function parse(at: string | number | undefined | null): number | null {
  if (at === undefined || at === null || at === "") return null;
  const t = typeof at === "number" ? at : Date.parse(at);
  return Number.isFinite(t) ? t : null;
}

/** «29.11.2026, 15:17:57», for tooltips next to relative times. */
export function fmtAbs(at: string | number | undefined | null): string {
  const t = parse(at);
  return t === null ? DASH : absFmt.format(t);
}

/** «15:17» today, «вчера, 15:17», «27 нояб., 15:17», for lists. */
export function fmtWhen(at: string | number | undefined | null, now = Date.now(), seconds = false): string {
  const t = parse(at);
  if (t === null) return DASH;
  const time = (seconds ? hmsFmt : hmFmt).format(t);
  const day = ymdFmt.format(t);
  if (day === ymdFmt.format(now)) return time;
  if (day === ymdFmt.format(now - 86_400_000)) return `вчера, ${time}`;
  return `${dayFmt.format(t)}, ${time}`;
}

/** «15:17» in the Berlin time zone, for the chart axis. */
export function fmtHM(t: number): string {
  return hmFmt.format(t);
}

/** Russian plural: plural(3, ["станция", "станции", "станций"]). */
export function plural(n: number, forms: [string, string, string]): string {
  const a = Math.abs(n) % 100;
  const b = a % 10;
  if (a > 10 && a < 20) return forms[2];
  if (b > 1 && b < 5) return forms[1];
  if (b === 1) return forms[0];
  return forms[2];
}

/** «только что», «40 с назад», «3 мин назад», «через 5 мин». */
export function fmtRel(at: string | number | undefined | null, now = Date.now()): string {
  const t = parse(at);
  if (t === null) return DASH;
  const diff = now - t;
  const future = diff < 0;
  const s = Math.abs(diff) / 1000;
  if (s < 10) return future ? "сейчас" : "только что";
  let text: string;
  if (s < 60) text = `${Math.floor(s)} с`;
  else if (s < 3600) text = `${Math.floor(s / 60)} мин`;
  else if (s < 86_400) text = `${Math.floor(s / 3600)} ч`;
  else {
    const d = Math.floor(s / 86_400);
    text = `${d} ${plural(d, ["день", "дня", "дней"])}`;
  }
  return future ? `через ${text}` : `${text} назад`;
}

/** A countdown: «4:05», «1:02:03»; beyond a day «2 д 3 ч». */
export function fmtCountdown(ms: number): string {
  if (!Number.isFinite(ms)) return DASH;
  const total = Math.max(0, Math.ceil(ms / 1000));
  const d = Math.floor(total / 86_400);
  const h = Math.floor((total % 86_400) / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (d > 0) return `${d} д ${h} ч`;
  const ss = String(s).padStart(2, "0");
  if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${ss}`;
  return `${m}:${ss}`;
}

/** A duration in seconds: «45 с», «12 мин», «3 ч 12 мин», «4 д 3 ч». */
export function fmtDuration(seconds: number | undefined | null): string {
  if (seconds === undefined || seconds === null || !Number.isFinite(seconds) || seconds < 0) return DASH;
  if (seconds < 60) return `${Math.floor(seconds)} с`;
  const d = Math.floor(seconds / 86_400);
  const h = Math.floor((seconds % 86_400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d} д ${h} ч`;
  if (h > 0) return `${h} ч ${m} мин`;
  return `${m} мин`;
}

const numFmts = new Map<number, Intl.NumberFormat>();
function numFmt(digits: number): Intl.NumberFormat {
  let f = numFmts.get(digits);
  if (!f) {
    f = new Intl.NumberFormat("ru-RU", { maximumFractionDigits: digits, minimumFractionDigits: 0 });
    numFmts.set(digits, f);
  }
  return f;
}

/** A number in Russian notation («121,5», «4 210»); undefined gives a dash. */
export function fmtNum(v: number | undefined | null, digits = 1, unit = ""): string {
  if (v === undefined || v === null || !Number.isFinite(v)) return DASH;
  const s = numFmt(digits).format(v).replace(/ /g, " ");
  return unit ? `${s} ${unit}` : s;
}

/** A turn's milliseconds: «420 мс», «2,39 с». */
export function fmtMs(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms)) return DASH;
  if (Math.abs(ms) < 1000) return `${Math.round(ms)} мс`;
  return `${fmtNum(ms / 1000, 2)} с`;
}

/** Bytes in binary units: «806,6 МБ», «1,8 ГБ». */
export function fmtBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || !Number.isFinite(bytes) || bytes < 0) return DASH;
  const units = ["Б", "КБ", "МБ", "ГБ", "ТБ"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${fmtNum(v, i === 0 ? 0 : v < 10 ? 2 : 1)} ${units[i]}`;
}
