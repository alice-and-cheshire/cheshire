import type { AudioStats, HistoryPoint, Station } from "../api/types";

// A synthetic history for mock mode: a point every 30 s, as the hub does,
// around the station's current snapshot. Deterministic noise, so the chart does not
// "breathe" between polls.

const STEP_MS = 30_000;

function rand(seed: number): number {
  const x = Math.sin(seed * 12.9898 + 78.233) * 43758.5453;
  return x - Math.floor(x);
}

function hashId(id: string): number {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) | 0;
  return Math.abs(h % 1000);
}

/** The station's history points for minutes before now; for last (an offline station's snapshot), no later than it. */
export function syntheticHistory(st: Station, now: number, minutes: number): HistoryPoint[] {
  const t = st.telemetry;
  if (!t) return [];
  const a: Partial<AudioStats> = t.audio ?? {}; // firmware without the audio engine
  const last = t.at ? Math.min(Date.parse(t.at), now) : now;
  const from = now - minutes * 60_000;
  const seed = hashId(st.device_id);
  const out: HistoryPoint[] = [];
  // Counters accumulate from the start of the day; a station with a small uptime gets a reset.
  const resetAt = t.uptime_seconds !== undefined && t.uptime_seconds < 86_400 ? last - t.uptime_seconds * 1000 : -Infinity;
  const dayStart = now - 24 * 3600_000;
  const first = Math.ceil(Math.max(from, dayStart) / STEP_MS) * STEP_MS;
  for (let ts = first; ts <= last; ts += STEP_MS) {
    const i = Math.floor(ts / STEP_MS);
    const r = (k: number) => rand(i * 7 + k + seed) - 0.5;
    const wave = Math.sin((ts / 3600_000) * Math.PI * 2 / 6 + seed);
    const sinceReset = ts >= resetAt ? (ts - Math.max(resetAt, dayStart)) / STEP_MS : (ts - dayStart) / STEP_MS;
    const evening = Math.max(0, Math.sin(((ts / 3600_000) % 24 - 12) / 24 * Math.PI * 2));
    const p: HistoryPoint = {
      at: new Date(ts).toISOString(),
      wifi_rssi_dbm: Math.round((t.wifi_rssi_dbm ?? -60) + wave * 3 + r(1) * 4),
      wifi_tx_mbps: Math.max(1, Math.round(((t.wifi_tx_mbps ?? 50) + wave * 10 + r(2) * 20) * 10) / 10),
      wifi_rx_mbps: Math.max(1, Math.round((t.wifi_rx_mbps ?? 6) + r(3) * 4)),
      wifi_tx_retries: Math.round(sinceReset * (2 + evening * 6) * ((t.wifi_tx_retries ?? 0) > 1000 ? 3 : 0.2)),
      wifi_tx_failed: Math.round(sinceReset * evening * ((t.wifi_tx_failed ?? 0) > 50 ? 0.2 : 0.01)),
      cpu_percent: Math.max(0, Math.round((t.cpu_percent ?? 20) + r(4) * 16 + (rand(i + seed) > 0.97 ? 35 : 0))),
      cpu_load: Math.max(0, Math.round(((t.cpu_load ?? 1) + r(5) * 0.8) * 100) / 100),
      soc_temp_c: Math.round(((t.soc_temp_c ?? 45) + wave * 1.5 + r(6)) * 10) / 10,
      mem_available_bytes: Math.round((t.mem_available_bytes ?? 2e8) * (1 + r(7) * 0.04)),
      mic_rms: Math.max(0, Math.round((a.mic_rms ?? 20) + r(8) * 10 + (rand(i * 3 + seed) > 0.95 ? 300 : 0))),
      noise_floor: Math.max(0, Math.round((a.noise_floor ?? 8) + r(9) * 3 + evening * 4)),
      aec_rms: Math.max(0, Math.round((a.aec_rms ?? 5) + r(10) * 3)),
      tick_max_ms: Math.max(30, Math.round((a.tick_max_ms ?? 60) * 0.7 + r(11) * 20 + (rand(i * 5 + seed) > 0.98 ? 90 : 0))),
      xruns: Math.floor(sinceReset * ((a.xruns ?? 0) > 0 ? 0.002 : 0)),
      lost_chunks: Math.floor(sinceReset * ((a.lost_chunks ?? 0) > 0 ? 0.008 : 0)),
    };
    if (t.illuminance_present) {
      const hour = (ts / 3600_000 + 1) % 24; // Berlin ≈ UTC+1 in winter
      const day = Math.max(0, Math.sin(((hour - 8) / 9) * Math.PI));
      p.illuminance_lux = Math.max(0, Math.round(day * 180 + (hour > 18 && hour < 23 ? 30 : 0) + r(12) * 6));
    }
    out.push(p);
  }
  return out;
}
