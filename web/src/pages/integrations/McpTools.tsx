import { mcpApi, TOOL_LABEL, type McpServer, type McpServers, type McpTestResult, type McpToolStatus } from "../../api/mcp";
import { Chip } from "../../components/common";
import { useAction } from "../../components/toast";
import { plural } from "../../lib/format";

// An MCP server's tools: which the model has, which it does not and why, and a switch for each. There is a
// switch when the hub has a store (tool_switches); what a hub rule hides and what is not in
// the "only these" list is not switched on here: those are properties of the record, not the admin's choice.

const TONE: Record<string, "ok" | "warn" | "muted"> = { active: "ok", collision: "warn", bad_name: "warn", restart: "warn" };

/** A switch makes sense: the tool is not hidden by the hub and not filtered out by the record's list. */
function switchable(t: McpToolStatus): boolean {
  return t.status !== "filtered" && t.status !== "not_listed";
}

/** Table rows: the server's list plus the switched-off tools the server did not return just now (it is not answering). */
export function toolRows(s: Pick<McpServer, "tool_status" | "disabled_tools">): McpToolStatus[] {
  const listed = new Set(s.tool_status.map((t) => t.name));
  const missing = (s.disabled_tools ?? []).filter((n) => !listed.has(n))
    .map((name): McpToolStatus => ({ name, exposed: name, status: "disabled" }));
  return [...s.tool_status, ...missing];
}

/** The tools of a registry server, with switches. */
export function ServerTools({ server, switches, onChanged }: { server: McpServer; switches?: boolean; onChanged: (v: McpServers) => void }) {
  return (
    <>
      <ToolList tools={toolRows(server)} server={server} switches={switches} onChanged={onChanged} />
      {!switches && <p className="muted small">Выключать инструменты по одному можно, когда у хаба есть хранилище.</p>}
    </>
  );
}

export function ToolList({ tools, server, switches, onChanged }: {
  tools: McpToolStatus[]; server?: McpServer; switches?: boolean; onChanged?: (v: McpServers) => void;
}) {
  const [run, busy] = useAction();
  if (tools.length === 0) {
    const why = !server || server.state === "ready" ? "" : server.state === "disabled" ? ": сервер выключен" : ": сервер сейчас не отвечает";
    return <p className="muted small">Инструментов нет{why}.</p>;
  }
  const canSwitch = Boolean(server && switches && onChanged);
  const toggle = (t: McpToolStatus, on: boolean) => server && run(async () => {
    onChanged!(await mcpApi.tool(server.id, t.name, on));
  }, `${t.exposed}: ${on ? "включён" : "выключен"}`);
  return (
    <div className="scroll-x">
      <table className="table compact tool-table">
        <thead>
          <tr>
            {canSwitch && <th><span className="sr-only">Включён</span></th>}
            <th>У модели</th><th>Состояние</th><th className="col-desc">Описание</th>
          </tr>
        </thead>
        <tbody>
          {tools.map((t) => {
            const on = t.status !== "disabled";
            return (
              <tr key={t.name} className={on ? undefined : "muted"}>
                {canSwitch && (
                  <td>
                    {switchable(t) && (
                      <input type="checkbox" aria-label={`${t.exposed}: ${on ? "выключить" : "включить"}`} checked={on} disabled={busy}
                        onChange={(e) => void toggle(t, e.currentTarget.checked)} />
                    )}
                  </td>
                )}
                <td>
                  <code>{t.exposed}</code>
                  {t.exposed !== t.name && <div className="muted small">на сервере: <code>{t.name}</code></div>}
                  {t.private && <> <Chip tone="muted" title="в журнал и лог — без содержимого">личный</Chip></>}
                  {t.description && <div className="tool-desc-inline muted small">{t.description.slice(0, 200)}</div>}
                </td>
                <td>
                  <Chip tone={TONE[t.status] ?? "muted"}>{TOOL_LABEL[t.status]}</Chip>
                  {t.owner && <span className="muted small"> ({t.owner === "hub" ? "хабом" : t.owner})</span>}
                </td>
                <td className="small col-desc">{t.description ? t.description.slice(0, 200) : <span className="muted">—</span>}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function TestResult({ r }: { r: McpTestResult }) {
  return (
    <div className="test-result" role="status">
      <p className="small">
        <Chip tone={r.ok ? "ok" : "bad"}>{r.ok ? "отвечает" : "не отвечает"}</Chip>{" "}
        {r.server && <>{r.server} · </>}{r.duration_ms} мс
        {r.ok && <> · {r.tools.length} {plural(r.tools.length, ["инструмент", "инструмента", "инструментов"])}</>}
      </p>
      {r.error && <p className="small error-text">{r.error}</p>}
      {r.ok && <ToolList tools={r.tools} />}
    </div>
  );
}
