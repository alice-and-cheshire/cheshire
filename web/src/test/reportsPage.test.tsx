// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "../components/toast";
import { ReportsPage, ReportTurnButton } from "../pages/Reports";
import { pollHarness } from "./pollHarness";

// The «Жалобы» page: the list with statuses and issue links, a failed report opens as an editor and
// is sent again; «Сообщить о проблеме» creates a report from a turn.

const base = { created_at: "2026-12-12T10:00:00Z", updated_at: "2026-12-12T10:00:00Z", source: "voice", body: "## What happened" };
let reports: Record<string, unknown>[] = [];
const posts: [string, unknown][] = [];

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: false });
  reports = [
    { ...base, id: "R2", status: "failed", title: "Light not turned on", error: "github: 401", editable: true, station: "Спальня" },
    { ...base, id: "R1", status: "sent", title: "Timer repeats", issue_url: "https://github.com/o/r/issues/1", editable: false },
  ];
  posts.length = 0;
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const path = new URL(url, "http://hub").pathname;
    const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status });
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body)) as { id?: string };
      posts.push([path, body]);
      if (path === "/ui/api/reports/create") return json({ ...base, id: "R3", status: "sent", title: "New", editable: false });
      const r = reports.find((x) => x.id === body.id)!;
      if (path === "/ui/api/reports/send") Object.assign(r, { status: "sent", editable: false, error: undefined, issue_url: "https://github.com/o/r/issues/2" });
      return json(r);
    }
    if (path === "/ui/api/reports") return json({ reports, configured: true, review: false, repo: "alice-and-cheshire/cheshire" });
    const r = reports.find((x) => x.id === path.split("/").pop());
    return r ? json(r) : json({ error: "нет" }, 404);
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(10); });
const Wrapper = pollHarness.wrapper();
const page = (parts: string[]) => <Wrapper><ToastProvider><ReportsPage parts={parts} /></ToastProvider></Wrapper>;

describe("reports page", () => {
  it("lists reports with their status and issue link", async () => {
    render(page(["reports"]));
    await flush();
    expect(screen.getByText("Light not turned on").getAttribute("href")).toBe("#/reports/R2");
    expect(screen.getByText("не отправилась")).toBeTruthy();
    expect(screen.getByText("задача ↗").getAttribute("href")).toBe("https://github.com/o/r/issues/1");
    expect(screen.getByText(/2 жалобы · 1 не отправилась/)).toBeTruthy();
  });
  it("a failed report is edited and sent again", async () => {
    render(page(["reports", "R2"]));
    await flush();
    expect(screen.getByText("github: 401")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Заголовок"), { target: { value: "Light in room-1 not turned on" } });
    fireEvent.click(screen.getByText("Отправить снова"));
    await flush();
    expect(posts.map(([p]) => p)).toEqual(["/ui/api/reports/save", "/ui/api/reports/send"]);
    expect(posts[0]![1]).toMatchObject({ id: "R2", title: "Light in room-1 not turned on" });
    expect(screen.getByText("https://github.com/o/r/issues/2")).toBeTruthy();
  });
  it("a turn's button creates a report and opens it", async () => {
    render(<Wrapper><ToastProvider><ReportTurnButton turnId="T1" /></ToastProvider></Wrapper>);
    fireEvent.click(screen.getByText("Сообщить о проблеме"));
    fireEvent.change(screen.getByLabelText("Что не так (необязательно)"), { target: { value: " лампа " } });
    fireEvent.click(screen.getByText("Создать жалобу"));
    await flush();
    expect(posts).toEqual([["/ui/api/reports/create", { turn_id: "T1", comment: "лампа" }]]);
    expect(location.hash).toBe("#/reports/R3");
  });
});
