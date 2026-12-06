import type { HistoryPoint } from "../api/types";

// Turns /history into chart series. Snapshots are ~30 s apart; a gap
// of more than GAP_FACTOR steps (the station was offline) breaks the line instead of drawing it
// across the void.

export type Value = number | null;
export type NumericKey = { [K in keyof HistoryPoint]-?: HistoryPoint[K] extends number | undefined ? K : never }[keyof HistoryPoint];

export interface Frame {
  times: number[];
  /** Series by key, the same length as times. */
  pick(key: NumericKey, scale?: number): Value[];
  rate(key: NumericKey, perMs?: number): Value[];
}

const GAP_FACTOR = 4;
const NOMINAL_STEP_MS = 30_000;

/** The median step: robust to rare gaps. */
export function medianStep(times: number[]): number {
  if (times.length < 2) return NOMINAL_STEP_MS;
  const d: number[] = [];
  for (let i = 1; i < times.length; i++) d.push(times[i]! - times[i - 1]!);
  d.sort((a, b) => a - b);
  return d[Math.floor(d.length / 2)]! || NOMINAL_STEP_MS;
}

/**
 * The rate of a counter (an accumulated value) per perMs, from neighbouring points.
 * A decrease is a station/process restart: the point is skipped so as not to draw
 * a negative dip.
 */
export function counterRate(times: number[], values: Value[], perMs = 60_000): Value[] {
  const step = medianStep(times);
  return values.map((v, i) => {
    if (i === 0) return null;
    const prev = values[i - 1];
    const dt = times[i]! - times[i - 1]!;
    if (v === null || v === undefined || prev === null || prev === undefined || dt <= 0) return null;
    if (dt > step * GAP_FACTOR) return null;
    const dv = v - prev;
    if (dv < 0) return null;
    return (dv / dt) * perMs;
  });
}

/** Inserts nulls into gaps so the line does not cross an offline interval. */
export function breakGaps(times: number[], values: Value[]): { times: number[]; values: Value[] } {
  const step = medianStep(times);
  const t: number[] = [];
  const v: Value[] = [];
  for (let i = 0; i < times.length; i++) {
    if (i > 0 && times[i]! - times[i - 1]! > step * GAP_FACTOR) {
      t.push(times[i - 1]! + step);
      v.push(null);
    }
    t.push(times[i]!);
    v.push(values[i] ?? null);
  }
  return { times: t, values: v };
}

export function frame(points: HistoryPoint[]): Frame {
  const sorted = [...points].sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
  const times = sorted.map((p) => Date.parse(p.at));
  const pick = (key: NumericKey, scale = 1): Value[] =>
    sorted.map((p) => {
      const v = p[key];
      return typeof v === "number" && Number.isFinite(v) ? v * scale : null;
    });
  return {
    times,
    pick,
    rate: (key, perMs = 60_000) => counterRate(times, pick(key), perMs),
  };
}

export type Agg = "avg" | "max";

/**
 * Compresses the series to buckets points: 24 h is 2880 snapshots, and the chart is
 * a few hundred pixels wide. For "maxima" (the audiod tick) take the max so
 * peaks are not smeared by the average.
 */
export function downsample(times: number[], series: Value[][], buckets: number, aggs: Agg[]): { times: number[]; series: Value[][] } {
  if (times.length <= buckets || buckets < 2) return { times, series };
  const t0 = times[0]!;
  const span = times[times.length - 1]! - t0 || 1;
  const outT: number[] = [];
  const out: Value[][] = series.map(() => []);
  let start = 0;
  for (let b = 0; b < buckets; b++) {
    const edge = t0 + (span * (b + 1)) / buckets;
    let end = start;
    while (end < times.length && (times[end]! <= edge || b === buckets - 1)) end++;
    if (end === start) continue;
    outT.push(times[Math.floor((start + end - 1) / 2)]!);
    series.forEach((vals, si) => {
      let sum = 0;
      let n = 0;
      let max = -Infinity;
      for (let i = start; i < end; i++) {
        const v = vals[i];
        if (v === null || v === undefined) continue;
        sum += v;
        n++;
        if (v > max) max = v;
      }
      out[si]!.push(n === 0 ? null : aggs[si] === "max" ? max : sum / n);
    });
    start = end;
  }
  return { times: outT, series: out };
}

/** "Nice" axis ticks: a step of 1/2/5 × 10^k, about count of them. */
export function niceTicks(min: number, max: number, count = 4): number[] {
  if (!Number.isFinite(min) || !Number.isFinite(max)) return [];
  if (min === max) {
    const pad = Math.abs(min) * 0.1 || 1;
    min -= pad;
    max += pad;
  }
  const raw = (max - min) / Math.max(1, count);
  const mag = 10 ** Math.floor(Math.log10(raw));
  const norm = raw / mag;
  const step = (norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 5 ? 5 : 10) * mag;
  const first = Math.floor(min / step) * step;
  const ticks: number[] = [];
  for (let v = first; v <= max + step * 1e-9; v += step) ticks.push(Math.round(v / step) * step);
  if (ticks[ticks.length - 1]! < max) ticks.push(ticks[ticks.length - 1]! + step);
  return ticks;
}

const TIME_STEPS_MIN = [1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720];

const berlinParts = new Intl.DateTimeFormat("en-US", {
  timeZone: "Europe/Berlin", hourCycle: "h23",
  year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric",
});

/** Berlin time's offset from UTC in ms at moment t (+1 h in winter, +2 h in summer). */
export function berlinOffsetMs(t: number): number {
  const p: Record<string, number> = {};
  for (const x of berlinParts.formatToParts(t)) if (x.type !== "literal") p[x.type] = Number(x.value);
  const asUTC = Date.UTC(p.year!, p.month! - 1, p.day!, p.hour!, p.minute!, p.second!);
  return asUTC - Math.floor(t / 1000) * 1000;
}

/** Time labels on the axis: "round" minutes/hours of Berlin time, at most maxTicks. */
export function timeTicks(from: number, to: number, maxTicks = 6): number[] {
  if (!(to > from)) return [];
  const spanMin = (to - from) / 60_000;
  const stepMin = TIME_STEPS_MIN.find((s) => spanMin / s <= maxTicks) ?? 1440;
  const step = stepMin * 60_000;
  const off = berlinOffsetMs(from);
  const ticks: number[] = [];
  for (let t = Math.ceil((from + off) / step) * step - off; t <= to; t += step) ticks.push(t);
  return ticks;
}
