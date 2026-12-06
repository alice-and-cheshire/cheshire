import { describe, expect, it } from "vitest";
import { berlinOffsetMs, breakGaps, counterRate, downsample, frame, medianStep, niceTicks, timeTicks } from "../lib/series";
import { historyPoint } from "./factories";

const t0 = Date.parse("2026-11-29T12:00:00Z");
const at = (i: number) => t0 + i * 30_000;

describe("counterRate", () => {
  it("rate per minute from neighbouring points", () => {
    const times = [at(0), at(1), at(2), at(3)];
    expect(counterRate(times, [0, 10, 30, 30])).toEqual([null, 20, 40, 0]);
  });
  it("a counter reset and a gap are skipped, not a dip", () => {
    const times = [at(0), at(1), at(2), at(3), at(20), at(21)];
    const r = counterRate(times, [100, 110, 5, 7, 9, 11]);
    expect(r).toEqual([null, 20, null, 4, null, 4]);
  });
  it("null in the data", () => {
    expect(counterRate([at(0), at(1), at(2)], [1, null, 3])).toEqual([null, null, null]);
  });
});

describe("frame", () => {
  it("sorts and scales", () => {
    const f = frame([
      historyPoint({ at: new Date(at(1)).toISOString(), mem_available_bytes: 2 * 2 ** 20, xruns: 2 }),
      historyPoint({ at: new Date(at(0)).toISOString(), mem_available_bytes: 2 ** 20, xruns: 0 }),
    ]);
    expect(f.times).toEqual([at(0), at(1)]);
    expect(f.pick("mem_available_bytes", 1 / 2 ** 20)).toEqual([1, 2]);
    expect(f.pick("illuminance_lux")).toEqual([null, null]);
    expect(f.rate("xruns")).toEqual([null, 4]);
  });
});

describe("breakGaps and medianStep", () => {
  it("inserts null into a long gap", () => {
    const times = [at(0), at(1), at(2), at(30)];
    expect(medianStep(times)).toBe(30_000);
    const g = breakGaps(times, [1, 2, 3, 4]);
    expect(g.values).toEqual([1, 2, 3, null, 4]);
    expect(g.times[3]).toBe(at(3));
  });
});

describe("downsample", () => {
  it("avg and max per bucket, empty buckets are null", () => {
    const times = Array.from({ length: 100 }, (_, i) => at(i));
    const v = times.map((_, i) => (i === 50 ? 1000 : 1));
    const nulls = times.map(() => null);
    const d = downsample(times, [v, v, nulls], 10, ["avg", "max", "avg"]);
    expect(d.times.length).toBe(10);
    expect(Math.max(...(d.series[1] as number[]))).toBe(1000);
    expect(Math.max(...(d.series[0] as number[]))).toBeLessThan(200);
    expect(d.series[2]!.every((x) => x === null)).toBe(true);
  });
  it("leaves a short series alone", () => {
    const d = downsample([1, 2], [[1, 2]], 10, ["avg"]);
    expect(d.series).toEqual([[1, 2]]);
  });
});

describe("axes", () => {
  it("niceTicks", () => {
    expect(niceTicks(0, 100, 4)).toEqual([0, 50, 100]);
    expect(niceTicks(-75, -44, 3)).toEqual([-80, -60, -40]);
    expect(niceTicks(5, 5).length).toBeGreaterThan(1);
  });
  it("Berlin offset", () => {
    expect(berlinOffsetMs(Date.parse("2026-11-29T12:00:00Z"))).toBe(3_600_000);
    expect(berlinOffsetMs(Date.parse("2026-07-01T12:00:00Z"))).toBe(7_200_000);
  });
  it("timeTicks by Berlin hours", () => {
    const from = Date.parse("2026-11-28T14:17:00Z");
    const to = from + 24 * 3_600_000;
    const ticks = timeTicks(from, to, 6);
    expect(ticks.length).toBeLessThanOrEqual(6);
    // a 6 h step, labels 18:00, 00:00, 06:00, 12:00 Berlin time = 17, 23, 05, 11 UTC
    expect(new Date(ticks[0]!).toISOString()).toBe("2026-11-28T17:00:00.000Z");
  });
});
