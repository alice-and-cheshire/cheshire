import { describe, expect, it } from "vitest";
import { waterfall } from "../lib/waterfall";

describe("waterfall", () => {
  it("lays out the example from docs/ui-api.md", () => {
    const w = waterfall({ utterance_ms: 1800, stt_ms: 420, agent_ms: 1500, first_sentence_ms: 900, first_audio_ms: 1300, total_ms: 3046 });
    expect(w.from).toBe(-1800);
    expect(w.to).toBe(3046);
    const by = Object.fromEntries(w.rows.map((r) => [r.key, r]));
    expect(by.agent).toMatchObject({ start: 420, end: 1920, value: 1500 });
    expect(by.first_audio).toMatchObject({ kind: "mark", end: 1300 });
  });
  it("no timings gives nothing, partial ones give what there is", () => {
    expect(waterfall({}).rows).toEqual([]);
    const w = waterfall({ stt_ms: 252, total_ms: 252 });
    expect(w.rows.map((r) => r.key)).toEqual(["stt", "total"]);
    expect(w.from).toBe(0);
  });
});
