import { api, type Client } from "./client";
import type * as G from "./gen/reports";

// Problem reports (docs/ui-api.md, "Problem reports"): complaints by voice and from a turn page,
// built into GitHub issues of the project. Admin only. The hub keeps only the scrubbed text.

export type ReportView = G.ReportView;
export type ReportsList = G.ReportsList;
export type ReportStatus = "draft" | "sent" | "failed" | "discarded";

/** A failed delivery: the hub answers 502 with the report in its failed state. */
export interface SendFailed {
  error: string;
  report: ReportView;
}

// Building a report asks the model, sending it asks GitHub: both take longer than the usual 10 s.
const BUILD_TIMEOUT_MS = 120_000;
const SEND_TIMEOUT_MS = 60_000;

export class ReportsClient {
  constructor(private readonly c: Client) {}

  list(signal?: AbortSignal) { return this.c.request<ReportsList>("/ui/api/reports", {}, signal); }
  get(id: string, signal?: AbortSignal) { return this.c.request<ReportView>(`/ui/api/reports/${encodeURIComponent(id)}`, {}, signal); }
  create(body: G.CreateRequest) { return this.c.postJSON<ReportView>("/ui/api/reports/create", body, BUILD_TIMEOUT_MS); }
  save(body: G.SaveRequest) { return this.c.postJSON<ReportView>("/ui/api/reports/save", body); }
  send(id: string) { return this.c.postJSON<ReportView>("/ui/api/reports/send", { id }, SEND_TIMEOUT_MS); }
  discard(id: string) { return this.c.postJSON<ReportView>("/ui/api/reports/discard", { id }); }
  remove(id: string) { return this.c.postJSON<{ ok: boolean }>("/ui/api/reports/delete", { id }); }
}

export const reportsApi = new ReportsClient(api);
