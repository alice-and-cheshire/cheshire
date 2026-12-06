import { describe, expect, it } from "vitest";
import overview from "../fixtures/overview.json";
import type { Overview } from "../api/types";
import { above, below, dataFreeLevel, micHealthLevel, modelLevel, rssiLevel, stationHealth, worstLevel } from "../lib/health";

const ov = overview as unknown as Overview;
const [bedroom, office] = ov.stations!;

describe("thresholds", () => {
  it("above/below", () => {
    expect(above(50, 70, 90)).toBe("ok");
    expect(above(75, 70, 90)).toBe("warn");
    expect(above(95, 70, 90)).toBe("bad");
    expect(above(undefined, 1, 2)).toBe("none");
    expect(below(100, 24, 6)).toBe("ok");
    expect(below(13, 24, 6)).toBe("warn");
    expect(below(5, 24, 6)).toBe("bad");
  });
  it("RSSI: the Mini driver's -2 dBm is suspicious, not excellent", () => {
    expect(rssiLevel(-2)).toBe("warn");
    expect(rssiLevel(-52)).toBe("ok");
    expect(rssiLevel(-71)).toBe("warn");
    expect(rssiLevel(-80)).toBe("bad");
  });
  it("microphones by the worst channel", () => {
    expect(micHealthLevel([1, 1, 1, 1])).toBe("ok");
    expect(micHealthLevel([1, 0.8, 1])).toBe("warn");
    expect(micHealthLevel([1, 1, 0.42, 1])).toBe("bad");
    expect(micHealthLevel(undefined)).toBe("none");
  });
  it("/data by share and absolute value", () => {
    expect(dataFreeLevel({ data_free_bytes: 52428800, data_total_bytes: 268435456 })).toBe("ok");
    expect(dataFreeLevel({ data_free_bytes: 30 * 2 ** 20, data_total_bytes: 268435456 })).toBe("warn");
    expect(dataFreeLevel({ data_free_bytes: 10 * 2 ** 20, data_total_bytes: 268435456 })).toBe("bad");
    expect(dataFreeLevel({})).toBe("none");
  });
  it("models", () => {
    expect(modelLevel({ name: "a", state: "active" })).toBe("ok");
    expect(modelLevel({ name: "a", state: "failed" })).toBe("bad");
    expect(modelLevel({ name: "a", state: "absent" })).toBe("none");
  });
});

describe("stationHealth on the fixtures", () => {
  it("Спальня is healthy", () => {
    expect(worstLevel(bedroom!)).toBe("ok");
  });
  it("Кабинет: weak Wi-Fi, tick, xruns, microphone, model", () => {
    const h = Object.fromEntries(stationHealth(office!.telemetry).map((x) => [x.key, x.level]));
    expect(h).toMatchObject({ rssi: "warn", tx: "warn", tick: "warn", xruns: "warn", mic: "bad" });
    expect(worstLevel(office!)).toBe("bad");
  });
  it("no telemetry gives nothing", () => {
    expect(stationHealth(undefined)).toEqual([]);
  });
});
