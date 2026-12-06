import type { Timings } from "../api/types";

// The layout of a turn's timings on a shared axis. The adopted reading of the contract (see
// the proposal for docs/ui-api.md): zero is the end of the phrase; utterance_ms is the length
// of the phrase up to zero; stt_ms and agent_ms are consecutive durations (the agent
// starts after STT); first_sentence_ms, first_audio_ms, total_ms are
// offsets from zero.

export interface WfRow {
  key: "utterance" | "stt" | "agent" | "first_sentence" | "first_audio" | "total";
  label: string;
  kind: "bar" | "mark";
  start: number;
  end: number;
  /** What to label on the right: a duration or an offset. */
  value: number;
}

export interface Wf {
  from: number;
  to: number;
  rows: WfRow[];
}

const ok = (v: number | undefined): v is number => v !== undefined && Number.isFinite(v) && v >= 0;

export function waterfall(t: Timings): Wf {
  const rows: WfRow[] = [];
  if (ok(t.utterance_ms) && t.utterance_ms > 0) rows.push({ key: "utterance", label: "Фраза", kind: "bar", start: -t.utterance_ms, end: 0, value: t.utterance_ms });
  const stt = ok(t.stt_ms) ? t.stt_ms : 0;
  if (ok(t.stt_ms)) rows.push({ key: "stt", label: "STT", kind: "bar", start: 0, end: t.stt_ms, value: t.stt_ms });
  if (ok(t.agent_ms)) rows.push({ key: "agent", label: "Агент", kind: "bar", start: stt, end: stt + t.agent_ms, value: t.agent_ms });
  if (ok(t.first_sentence_ms)) rows.push({ key: "first_sentence", label: "Первое предложение", kind: "mark", start: t.first_sentence_ms, end: t.first_sentence_ms, value: t.first_sentence_ms });
  if (ok(t.first_audio_ms)) rows.push({ key: "first_audio", label: "Первый звук", kind: "mark", start: t.first_audio_ms, end: t.first_audio_ms, value: t.first_audio_ms });
  if (ok(t.total_ms)) rows.push({ key: "total", label: "Всего", kind: "bar", start: 0, end: t.total_ms, value: t.total_ms });
  if (!rows.length) return { from: 0, to: 1, rows };
  const from = Math.min(0, ...rows.map((r) => r.start));
  const to = Math.max(1, ...rows.map((r) => r.end));
  return { from, to, rows };
}
