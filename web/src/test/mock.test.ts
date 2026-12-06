import { describe, expect, it } from "vitest";
import overview from "../fixtures/overview.json";
import turns from "../fixtures/turns.json";
import logs from "../fixtures/logs.json";
import type { Overview, Turn } from "../api/types";
import { shiftTimes, summarize } from "../api/mock";
import { syntheticHistory } from "../fixtures/history";

describe("fixtures", () => {
  const ov = overview as unknown as Overview;
  it("three stations in registry order", () => {
    expect(ov.stations!.map((s) => [s.name, s.platform])).toEqual([
      ["Спальня", "cucumber"], ["Кабинет", "yandexmini"], ["Ванная", "yandexmini"],
    ]);
  });
  it("last_turn refers to existing turns", () => {
    const ids = new Set((turns as Turn[]).map((t) => t.id));
    for (const s of ov.stations!) if (s.last_turn) expect(ids.has(s.last_turn.id)).toBe(true);
  });
  it("turns and logs are newest first", () => {
    const sortedDesc = (xs: { at: string }[]) => xs.every((x, i) => i === 0 || Date.parse(xs[i - 1]!.at) >= Date.parse(x.at));
    expect(sortedDesc(turns)).toBe(true);
    expect(sortedDesc(logs)).toBe(true);
  });
});

describe("mock", () => {
  it("shiftTimes shifts only RFC 3339", () => {
    const out = shiftTimes({ at: "2026-11-29T14:17:57Z", text: "2026", nested: [{ t: "2026-11-29T14:17:57.5Z" }], n: 3 }, 1000);
    expect(out).toEqual({ at: "2026-11-29T14:17:58.000Z", text: "2026", nested: [{ t: "2026-11-29T14:17:58.500Z" }], n: 3 });
  });
  it("summarize gives a TurnSummary", () => {
    const s = summarize((turns as Turn[])[0]!);
    expect(s).toMatchObject({ id: "01JDX8P4K2M7Q9R1S3T5V7W9Y1", total_ms: 2391, tools: ["timer"], has_audio: true });
  });
  it("history: a 30 s step, no later than an offline station's snapshot", () => {
    const ov = overview as unknown as Overview;
    const now = Date.parse(ov.at);
    const bath = ov.stations![2]!;
    const pts = syntheticHistory(bath, now, 60);
    expect(pts.length).toBeGreaterThan(0);
    expect(Date.parse(pts[pts.length - 1]!.at)).toBeLessThanOrEqual(Date.parse(bath.telemetry!.at!));
    const bed = syntheticHistory(ov.stations![0]!, now, 60);
    expect(bed.length).toBeGreaterThanOrEqual(118);
    expect(bed.every((p) => p.illuminance_lux !== undefined)).toBe(true);
    expect(syntheticHistory(ov.stations![1]!, now, 15).every((p) => p.illuminance_lux === undefined)).toBe(true);
  });
});
