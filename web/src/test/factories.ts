import type { Hub, HistoryPoint, SelfTest, Spotify, SpotifyStream } from "../api/types";

// Hub answers for tests: every required field of the generated types (gen/uiapi.ts) with
// empty values, and on top what the test checks.

export const hubInfo = (h: Partial<Hub> = {}): Hub => ({
  version: "", started_at: "", bundle_version: "", stt_model: "", tts_url: "", llm_model: "", llm_effort: "",
  mqtt_connected: false, ha_connected: false, inventory_entities: 0, turn_store: "", phrase_cache: { cached: 0, total: 0 },
  tts_fallbacks: {}, ...h,
});

export const spotifyStream = (s: Partial<SpotifyStream> & { device_id: string }): SpotifyStream => ({
  running: false, frames_sent: 0, frames_dropped: 0, restarts: 0, ...s,
});

export const spotify = (s: Partial<Spotify> = {}): Spotify => ({ configured: false, linked: false, accounts: 0, streams: [], ...s });

export const selfTest = (s: Partial<SelfTest> & { at: string }): SelfTest => ({
  ok: false, tts_ok: false, stt_ok: false, roundtrip_ok: false, tts_ms: 0, stt_ms: 0, ...s,
});

export const historyPoint = (p: Partial<HistoryPoint> & { at: string }): HistoryPoint => ({
  wifi_rssi_dbm: 0, wifi_tx_mbps: 0, wifi_rx_mbps: 0, wifi_tx_retries: 0, wifi_tx_failed: 0, cpu_percent: 0, cpu_load: 0,
  soc_temp_c: 0, mem_available_bytes: 0, ...p,
});
