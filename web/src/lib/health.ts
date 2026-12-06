import type { AudioStats, Model, Station, Telemetry } from "../api/types";
import { DASH, fmtBytes, fmtNum } from "./format";

// "Bad/suspicious" thresholds for the station's key numbers. Picked from
// live values: an audiod tick is a 32 ms chunk, a normal maximum is 50–60 ms;
// a Mini has ~160 MB of free memory, a Midi ~800 MB.

export type Level = "ok" | "warn" | "bad" | "none";

export interface Health {
  key: string;
  label: string;
  value: string;
  level: Level;
  /** Why it is highlighted, for the tooltip. */
  hint?: string;
}

const has = (v: number | undefined | null): v is number => v !== undefined && v !== null && Number.isFinite(v);

/** More is worse: warn from w, bad from b. */
export function above(v: number | undefined | null, w: number, b: number): Level {
  if (!has(v)) return "none";
  return v >= b ? "bad" : v >= w ? "warn" : "ok";
}

/** Less is worse. */
export function below(v: number | undefined | null, w: number, b: number): Level {
  if (!has(v)) return "none";
  return v <= b ? "bad" : v <= w ? "warn" : "ok";
}

export function rssiLevel(dbm: number | undefined): Level {
  if (!has(dbm)) return "none";
  // The Mini driver sometimes returns -2 dBm: that is not a signal but a missing measurement.
  if (dbm > -10) return "warn";
  return below(dbm, -67, -75);
}

/** The worst microphone channel: 1 is healthy. */
export function micHealthLevel(h: number[] | undefined): Level {
  if (!h || h.length === 0) return "none";
  const min = Math.min(...h);
  return min < 0.5 ? "bad" : min < 0.9 ? "warn" : "ok";
}

export function fmtMicHealth(h: number[] | undefined): string {
  if (!h || h.length === 0) return DASH;
  const good = h.filter((x) => x >= 0.9).length;
  return `${good}/${h.length}`;
}

export function dataFreeLevel(t: Pick<Telemetry, "data_free_bytes" | "data_total_bytes">): Level {
  if (!has(t.data_free_bytes) || !has(t.data_total_bytes) || t.data_total_bytes <= 0) return "none";
  const share = t.data_free_bytes / t.data_total_bytes;
  return share < 0.05 || t.data_free_bytes < 20 * 2 ** 20 ? "bad" : share < 0.15 ? "warn" : "ok";
}

/** The key numbers for the station card, in display order. */
export function stationHealth(t: Telemetry | undefined): Health[] {
  if (!t) return [];
  const a: Partial<AudioStats> = t.audio ?? {}; // firmware without the audio engine
  const out: Health[] = [
    {
      key: "rssi", label: "Wi‑Fi", value: fmtNum(t.wifi_rssi_dbm, 0, "dBm"), level: rssiLevel(t.wifi_rssi_dbm),
      hint: has(t.wifi_rssi_dbm) && t.wifi_rssi_dbm > -10 ? "неправдоподобное значение драйвера" : "хорошо от −67 dBm",
    },
    { key: "tx", label: "TX", value: fmtNum(t.wifi_tx_mbps, 1, "Мбит/с"), level: below(t.wifi_tx_mbps, 24, 6), hint: "скорость передачи станции" },
    { key: "cpu", label: "CPU", value: fmtNum(t.cpu_percent, 0, "%"), level: above(t.cpu_percent, 70, 90) },
    { key: "temp", label: "SoC", value: fmtNum(t.soc_temp_c, 1, "°C"), level: above(t.soc_temp_c, 65, 75) },
    { key: "mem", label: "Память", value: fmtBytes(t.mem_available_bytes), level: below(t.mem_available_bytes, 100 * 2 ** 20, 50 * 2 ** 20), hint: "доступно" },
    {
      key: "data", label: "/data", value: has(t.data_free_bytes) ? fmtBytes(t.data_free_bytes) : DASH, level: dataFreeLevel(t),
      hint: has(t.data_total_bytes) ? `свободно из ${fmtBytes(t.data_total_bytes)}` : "свободно",
    },
    { key: "tick", label: "Тик audiod", value: fmtNum(a.tick_max_ms, 0, "мс"), level: above(a.tick_max_ms, 80, 150), hint: "максимум; кусок — 32 мс" },
    { key: "xruns", label: "Xruns", value: fmtNum(a.xruns, 0), level: above(a.xruns, 1, 20), hint: "с запуска audiod" },
    { key: "mic", label: "Микрофоны", value: fmtMicHealth(a.mic_health), level: micHealthLevel(a.mic_health), hint: a.mic_health ? `каналы: ${a.mic_health.map((x) => fmtNum(x, 2)).join(" · ")}` : undefined },
  ];
  return out;
}

/** A model "in trouble": failed always; absent/disabled is normal for the platform. */
export function modelLevel(m: Model): Level {
  switch (m.state) {
    case "active": return "ok";
    case "failed": return "bad";
    case "absent": return "none";
    case "disabled": return "none";
    default: return "warn";
  }
}

/** The station's worst level, for the "has problems" badge on collapsed views. */
export function worstLevel(st: Station): Level {
  const levels = [...stationHealth(st.telemetry).map((h) => h.level), ...(st.models ?? []).map(modelLevel)];
  if (levels.includes("bad")) return "bad";
  if (levels.includes("warn")) return "warn";
  return "ok";
}
