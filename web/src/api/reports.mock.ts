import type { ReportView, ReportsList } from "./reports";

// Mock of the «Жалобы» page for `VITE_MOCK=1 npm run dev`: two reports in memory, creating one from a
// turn takes a second, sending "posts" to a made-up issue.

const now = Date.now();
const iso = (ago: number) => new Date(now - ago).toISOString();
const body = `## What happened

person-1 asked «включи свет в room-1» (turn on the light in room-1). The assistant called home_control for light.entity-1, which failed.

## Expected

light.entity-1 turns on.

<details><summary>Technical context (anonymised)</summary>

\`\`\`text
Hub: 20261212-1; LLM: claude-haiku-5-5 (effort low)
[1] -40s start=wake route=llm outcome=ok total=4200ms
    tool home_control 3000ms error: dial tcp <ip>: connection refused
\`\`\`

</details>
`;
const list: ReportsList = {
  configured: true, review: false, repo: "alice-and-cheshire/cheshire",
  reports: [
    { id: "R2", created_at: iso(3_600_000), updated_at: iso(3_600_000), station: "Спальня", source: "voice", status: "failed",
      complaint: "ты не включила light.entity-1", title: "Light in room-1 not turned on: home_control connection refused", body,
      error: "github: 401 Bad credentials: the token is wrong or expired", editable: true },
    { id: "R1", created_at: iso(86_400_000), updated_at: iso(86_400_000), station: "Кабинет", source: "ui", turn_id: "01JD0000000000000000000001",
      status: "sent", title: "Timer answer repeats the previous one", body, issue_url: "https://github.com/alice-and-cheshire/cheshire/issues/1", editable: false },
  ],
};

function json(b: unknown, status = 200): Response {
  return new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });
}

export async function reportsMock(input: string, init: RequestInit): Promise<Response> {
  const req = init.body ? (JSON.parse(String(init.body)) as Partial<ReportView> & { turn_id?: string; comment?: string }) : {};
  const find = (id?: string) => list.reports.find((r) => r.id === id);
  if (input === "/ui/api/reports") return json(list);
  if (input === "/ui/api/reports/create") {
    await new Promise((r) => setTimeout(r, 1000));
    const r: ReportView = { id: `R${list.reports.length + 1}`, created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
      source: "ui", turn_id: req.turn_id, status: "sent", complaint: req.comment, title: "Problem in an llm turn (ok)", body,
      issue_url: "https://github.com/alice-and-cheshire/cheshire/issues/2", editable: false };
    list.reports.unshift(r);
    return json(r);
  }
  const r = find(req.id ?? decodeURIComponent(input.split("/").pop() ?? ""));
  if (!r) return json({ error: "нет такой жалобы или хода" }, 404);
  switch (input) {
    case "/ui/api/reports/save":
      Object.assign(r, { title: req.title, body: req.body });
      return json(r);
    case "/ui/api/reports/send":
      Object.assign(r, { status: "sent", error: undefined, editable: false, issue_url: "https://github.com/alice-and-cheshire/cheshire/issues/3" });
      return json(r);
    case "/ui/api/reports/discard":
      Object.assign(r, { status: "discarded", editable: false });
      return json(r);
    case "/ui/api/reports/delete":
      list.reports = list.reports.filter((x) => x !== r);
      return json({ ok: true });
  }
  return json(r);
}
