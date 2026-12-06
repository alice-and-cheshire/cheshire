import { describe, expect, it } from "vitest";
import { fmtAbs, fmtBytes, fmtCountdown, fmtDuration, fmtMs, fmtNum, fmtRel, fmtWhen, plural } from "../lib/format";

const now = Date.parse("2026-11-29T14:17:57Z");

describe("fmtRel", () => {
  it("speaks Russian in the past and the future", () => {
    expect(fmtRel("2026-11-29T14:17:55Z", now)).toBe("только что");
    expect(fmtRel("2026-11-29T14:17:17Z", now)).toBe("40 с назад");
    expect(fmtRel("2026-11-29T14:14:57Z", now)).toBe("3 мин назад");
    expect(fmtRel("2026-11-29T11:17:57Z", now)).toBe("3 ч назад");
    expect(fmtRel("2026-11-27T14:17:57Z", now)).toBe("2 дня назад");
    expect(fmtRel("2026-11-24T14:17:57Z", now)).toBe("5 дней назад");
    expect(fmtRel("2026-11-29T14:22:57Z", now)).toBe("через 5 мин");
  });
  it("tolerates missing values and garbage", () => {
    expect(fmtRel(undefined, now)).toBe("—");
    expect(fmtRel("вчера", now)).toBe("—");
  });
});

describe("Berlin time", () => {
  it("absolute time is CET in winter", () => {
    expect(fmtAbs("2026-11-29T14:17:57Z")).toBe("29.11.2026, 15:17:57");
  });
  it("CEST in summer", () => {
    expect(fmtAbs("2026-07-01T10:00:00Z")).toBe("01.07.2026, 12:00:00");
  });
  it("fmtWhen: today, yesterday, earlier", () => {
    expect(fmtWhen("2026-11-29T14:00:00Z", now)).toBe("15:00");
    expect(fmtWhen("2026-11-28T20:00:00Z", now)).toBe("вчера, 21:00");
    expect(fmtWhen("2026-11-20T20:00:00Z", now)).toMatch(/^20 нояб\.?, 21:00$/);
    // 23:30 UTC on the 28th is already the 29th in Berlin
    expect(fmtWhen("2026-11-28T23:30:00Z", now)).toBe("00:30");
  });
});

describe("numbers", () => {
  it("plural", () => {
    expect(plural(1, ["день", "дня", "дней"])).toBe("день");
    expect(plural(3, ["день", "дня", "дней"])).toBe("дня");
    expect(plural(11, ["день", "дня", "дней"])).toBe("дней");
    expect(plural(21, ["день", "дня", "дней"])).toBe("день");
    expect(plural(25, ["день", "дня", "дней"])).toBe("дней");
  });
  it("fmtNum with a decimal comma and thousands spaces", () => {
    expect(fmtNum(121.5, 1, "Мбит/с")).toBe("121,5 Мбит/с");
    expect(fmtNum(4210, 0)).toBe("4 210");
    expect(fmtNum(undefined)).toBe("—");
    expect(fmtNum(0, 0)).toBe("0");
  });
  it("fmtMs", () => {
    expect(fmtMs(420)).toBe("420 мс");
    expect(fmtMs(2391)).toBe("2,39 с");
    expect(fmtMs(undefined)).toBe("—");
  });
  it("fmtBytes", () => {
    expect(fmtBytes(845758464)).toBe("806,6 МБ");
    expect(fmtBytes(1932735283)).toBe("1,8 ГБ");
    expect(fmtBytes(512)).toBe("512 Б");
    expect(fmtBytes(undefined)).toBe("—");
  });
  it("fmtDuration and fmtCountdown", () => {
    expect(fmtDuration(45)).toBe("45 с");
    expect(fmtDuration(720)).toBe("12 мин");
    expect(fmtDuration(11_520)).toBe("3 ч 12 мин");
    expect(fmtDuration(574_320)).toBe("6 д 15 ч");
    expect(fmtCountdown(245_000)).toBe("4:05");
    expect(fmtCountdown(3_723_000)).toBe("1:02:03");
    expect(fmtCountdown(-5)).toBe("0:00");
    expect(fmtCountdown(2 * 86_400_000 + 3 * 3_600_000)).toBe("2 д 3 ч");
  });
});
