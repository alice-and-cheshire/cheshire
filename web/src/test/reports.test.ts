import { describe, expect, it } from "vitest";
import { Client } from "../api/client";
import { ReportsClient, type ReportView } from "../api/reports";
import type { SettingKey } from "../api/types";
import { githubRow, pending, reportsSummary, sourceText, statusText, statusTone } from "../lib/reports";

const report = (r: Partial<ReportView> & { id: string }): ReportView => ({
  created_at: "2026-12-12T10:00:00Z", updated_at: "2026-12-12T10:00:00Z", source: "voice", status: "sent", title: "t", body: "b",
  editable: false, ...r,
});
const key = (k: Partial<SettingKey> & { name: string }): SettingKey => ({
  group: "github", type: "string", doc: "", secret: false, bootstrap: false, set: false, source: "default", readonly: false, ...k,
});

describe("reports", () => {
  it("statuses and sources in words", () => {
    expect(statusText("draft")).toBe("ждёт проверки");
    expect(statusText("failed")).toBe("не отправилась");
    expect(statusText("other")).toBe("other");
    expect(statusTone("sent")).toBe("ok");
    expect(statusTone("failed")).toBe("bad");
    expect(statusTone("other")).toBe("muted");
    expect(sourceText("voice")).toBe("голосом");
    expect(sourceText("ui")).toBe("из журнала");
  });
  it("the summary counts what needs an admin", () => {
    expect(reportsSummary([])).toBe("жалоб нет");
    const list = [report({ id: "1" }), report({ id: "2", status: "draft", editable: true }), report({ id: "3", status: "failed", editable: true }),
      report({ id: "4", status: "draft", editable: true })];
    expect(reportsSummary(list)).toBe("4 жалобы · 2 ждут проверки · 1 не отправилась");
    expect(pending(list)).toBe(3);
  });
  it("GitHub on the index: no token means not configured, otherwise the repo and the mode", () => {
    expect(githubRow([key({ name: "CHESHIRE_GITHUB_TOKEN", secret: true })])).toMatchObject({ status: "unset", href: "#/integrations/github" });
    const keys = [key({ name: "CHESHIRE_GITHUB_TOKEN", secret: true, set: true, source: "store" }),
      key({ name: "CHESHIRE_ISSUES_REPO", default: "alice-and-cheshire/cheshire" }),
      key({ name: "CHESHIRE_ISSUES_REVIEW", type: "bool", default: "false" })];
    expect(githubRow(keys)).toMatchObject({ status: "ok", summary: "alice-and-cheshire/cheshire · сразу" });
    keys[2] = key({ name: "CHESHIRE_ISSUES_REVIEW", type: "bool", value: "true", set: true, source: "store" });
    expect(githubRow(keys).summary).toBe("alice-and-cheshire/cheshire · после проверки");
  });
  it("the client posts JSON to the right paths", async () => {
    const calls: [string, RequestInit][] = [];
    const c = new ReportsClient(new Client(async (input, init) => {
      calls.push([input, init]);
      return new Response(JSON.stringify(report({ id: "r1" })), { status: 200, headers: { "Content-Type": "application/json" } });
    }));
    await c.create({ turn_id: "T1", comment: "лампа" });
    await c.send("r1");
    await c.get("r 1");
    expect(calls.map(([p, i]) => `${i.method ?? "GET"} ${p}`)).toEqual(["POST /ui/api/reports/create", "POST /ui/api/reports/send", "GET /ui/api/reports/r%201"]);
    expect(calls[0]![1].body).toBe(JSON.stringify({ turn_id: "T1", comment: "лампа" }));
  });
});
