import { describe, expect, it } from "vitest";
import type { TurnSummary } from "../api/types";
import { appendPage, emptyTurns, freshIds, mergeHead, nextCursor } from "../lib/turns";

const turn = (n: number): TurnSummary => ({ id: `t${n}`, at: new Date(Date.UTC(2026, 10, 29, 12, n)).toISOString() });
/** Turns numbered from..to, newest first. */
const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => turn(to - i));

describe("appendPage", () => {
  it("appends without duplicates and knows the end", () => {
    let s = appendPage(emptyTurns, range(8, 10), 3);
    expect(s.hasMore).toBe(true);
    expect(nextCursor(s)).toBe(turn(8).at);
    s = appendPage(s, [turn(8), turn(7)], 3);
    expect(s.items.map((t) => t.id)).toEqual(["t10", "t9", "t8", "t7"]);
    expect(s.hasMore).toBe(false);
  });
});

describe("mergeHead", () => {
  it("new turns on top, the loaded tail stays", () => {
    const s = { items: range(1, 10), hasMore: true };
    const next = mergeHead(s, range(9, 12), 4);
    expect(next.items.map((t) => t.id)).toEqual(["t12", "t11", "t10", "t9", "t8", "t7", "t6", "t5", "t4", "t3", "t2", "t1"]);
    expect(next.hasMore).toBe(true);
    expect([...freshIds(s, next)]).toEqual(["t12", "t11"]);
  });
  it("an updated turn within the page window is replaced", () => {
    const s = { items: range(1, 4), hasMore: false };
    const page = range(1, 4).map((t) => (t.id === "t3" ? { ...t, answer: "новый" } : t));
    expect(mergeHead(s, page, 10).items.find((t) => t.id === "t3")?.answer).toBe("новый");
  });
  it("an incomplete page is the whole list", () => {
    const s = { items: range(1, 10), hasMore: true };
    const next = mergeHead(s, range(9, 11), 50);
    expect(next.items.map((t) => t.id)).toEqual(["t11", "t10", "t9"]);
    expect(next.hasMore).toBe(false);
  });
  it("a gap between the page and the list starts over", () => {
    const s = { items: range(1, 5), hasMore: false };
    const next = mergeHead(s, range(20, 23), 4);
    expect(next.items.map((t) => t.id)).toEqual(["t23", "t22", "t21", "t20"]);
    expect(next.hasMore).toBe(true);
  });
  it("an empty answer clears the list", () => {
    expect(mergeHead({ items: range(1, 3), hasMore: false }, [], 50).items).toEqual([]);
  });
});
