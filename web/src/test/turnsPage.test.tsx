// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { TurnSummary } from "../api/types";
import { AppProvider } from "../context";
import { TURNS_LIMIT, TurnsPage } from "../pages/Turns";
import { pollHarness } from "./pollHarness";

// The turns list: the first page, loading more with the before cursor, new turns on top every 10 s
// (highlighted, the loaded tail intact), a filter change starts the list over.

const turn = (i: number): TurnSummary => ({
  id: `t${i}`, at: new Date(Date.UTC(2026, 11, 6, 12, 0, 0) - i * 60_000).toISOString(), text: `вопрос ${i}`, route: "llm",
});

let server: TurnSummary[] = [];
const asked: string[] = [];
// failMore: the next load with the cursor answers 500.
let failMore = false;

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: false });
  server = Array.from({ length: TURNS_LIMIT + 20 }, (_, i) => turn(i + 1));
  asked.length = 0;
  failMore = false;
  vi.stubGlobal("scrollTo", () => {});
  vi.stubGlobal("fetch", async (url: string) => {
    const u = new URL(url, "http://hub");
    if (u.pathname === "/ui/api/overview") return new Response(JSON.stringify({ stations: [] }));
    if (u.pathname !== "/ui/api/turns") return new Response("{}", { status: 404 });
    asked.push(u.search);
    const before = u.searchParams.get("before");
    if (before && failMore) {
      failMore = false;
      return new Response(JSON.stringify({ error: "база не ответила" }), { status: 500 });
    }
    const route = u.searchParams.get("route");
    const list = server.filter((t) => (!before || t.at < before) && (!route || t.route === route));
    return new Response(JSON.stringify({ turns: list.slice(0, Number(u.searchParams.get("limit"))), store: "database" }));
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

// An answer arrives within a few timer turns (TanStack Query notifies through
// setTimeout): 10 ms of fake time is plenty.
const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(10); });
const Wrapper = pollHarness.wrapper();
const page = (q = "") => (
  <Wrapper><AppProvider><TurnsPage query={new URLSearchParams(q)} hidden={false} /></AppProvider></Wrapper>
);
const rows = () => Array.from(document.querySelectorAll(".turn-row")).map((li) => li.querySelector(".heard")?.textContent);

describe("turns list", () => {
  it("page, load more, new on top, filter", async () => {
    const view = render(page());
    await flush();
    expect(rows()).toHaveLength(TURNS_LIMIT);
    expect(rows()[0]).toBe("вопрос 1");

    fireEvent.click(screen.getByRole("button", { name: "Показать ещё" }));
    await flush();
    expect(rows()).toHaveLength(TURNS_LIMIT + 20);
    expect(asked.at(-1)).toContain("before=");
    expect(screen.queryByRole("button", { name: "Показать ещё" })).toBeNull();

    server = [turn(0), ...server];
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    await flush();
    expect(rows()).toHaveLength(TURNS_LIMIT + 21);
    expect(rows()[0]).toBe("вопрос 0");
    expect(document.querySelector(".turn-row")!.className).toContain("fresh");
    expect(document.querySelectorAll(".turn-row.fresh")).toHaveLength(1);

    server = server.map((t, i) => (i % 2 ? { ...t, route: "local" } : t));
    view.rerender(page("route=local"));
    await flush();
    expect(rows().length).toBeGreaterThan(0);
    expect(rows()).not.toContain("вопрос 0");
    expect(document.querySelectorAll(".turn-row.fresh")).toHaveLength(0);
  });

  it("the «Показать ещё» error lives by the button and does not survive a filter change", async () => {
    const view = render(page());
    await flush();
    failMore = true;
    fireEvent.click(screen.getByRole("button", { name: "Показать ещё" }));
    await flush();
    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("база не ответила");
    expect(alert.closest(".more")).not.toBeNull();
    // The first page's poll runs and does not hide the load-more error; an empty list for a filter
    // is shown as empty, not as an error.
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
    await flush();
    expect(screen.getByRole("alert").closest(".more")).not.toBeNull();
    server = [];
    view.rerender(page("route=local"));
    await flush();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("Под фильтр ничего не попало.")).toBeTruthy();
  });
});
