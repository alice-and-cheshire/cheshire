import { useId, useState } from "react";
import { mcpApi, parseArgDefaults, parseList, type McpServer, type McpServerInput, type McpServers, type McpTestResult, type McpTransport } from "../../api/mcp";
import { Chip } from "../../components/common";
import { useUnsavedGuard } from "../../components/SettingField";
import { useAction } from "../../components/toast";
import { emptyPair, pairRows, pairsToMap, type PairRow } from "../../lib/pairs";
import { TestResult } from "./McpTools";

// The form of an MCP server added in the UI: a new one (#/integrations/new) or an edit on the server's page.
// Headers and environment are secrets: a set value is not shown, it is replaced or removed.

interface FormState {
  id: string; title: string; transport: McpTransport; builtin: string; url: string; headers: PairRow[];
  command: string; args: string; env: PairRow[]; tool_prefix: string; tools: string; private_tools: string;
  send_turn_context: boolean; share_person: boolean; disable_sse: boolean; enabled: boolean; timeout_ms: string;
  arg_defaults: string;
}

const EMPTY: FormState = {
  id: "", title: "", transport: "http", builtin: "", url: "", headers: [], command: "", args: "", env: [],
  tool_prefix: "", tools: "", private_tools: "", send_turn_context: false, share_person: false, disable_sse: false,
  enabled: true, timeout_ms: "", arg_defaults: "",
};

function fromServer(s: McpServer): FormState {
  return {
    id: s.id, title: s.title ?? "", transport: s.transport, builtin: s.builtin ?? "", url: s.url ?? "",
    headers: pairRows(s.headers), command: s.command ?? "", args: (s.args ?? []).join("\n"), env: pairRows(s.env),
    tool_prefix: s.tool_prefix ?? "", tools: (s.tools ?? []).join(", "), private_tools: (s.private_tools ?? []).join(", "),
    send_turn_context: Boolean(s.send_turn_context), share_person: Boolean(s.share_person), disable_sse: Boolean(s.disable_sse),
    enabled: s.enabled, timeout_ms: s.timeout_ms ? String(s.timeout_ms) : "",
    arg_defaults: s.arg_defaults && Object.keys(s.arg_defaults).length ? JSON.stringify(s.arg_defaults, null, 2) : "",
  };
}

function toServer(f: FormState): McpServerInput {
  const s: McpServerInput = {
    id: f.id.trim(), title: f.title.trim() || undefined, transport: f.transport, enabled: f.enabled,
    tool_prefix: f.tool_prefix.trim() || undefined, tools: parseList(f.tools), private_tools: parseList(f.private_tools),
    send_turn_context: f.send_turn_context, share_person: f.send_turn_context && f.share_person,
    timeout_ms: f.timeout_ms.trim() ? Number(f.timeout_ms) : undefined,
    arg_defaults: parseArgDefaults(f.arg_defaults).value,
  };
  if (f.transport === "builtin") s.builtin = f.builtin;
  if (f.transport === "http") Object.assign(s, { url: f.url.trim(), headers: pairsToMap(f.headers), disable_sse: f.disable_sse });
  if (f.transport === "stdio") {
    // An argument may contain a comma: here it is one per line only.
    const args = f.args.split("\n").map((a) => a.trim()).filter(Boolean);
    Object.assign(s, { command: f.command.trim(), args: args.length ? args : undefined, env: pairsToMap(f.env) });
  }
  return s;
}

/** Secret pairs: set ones have «Заменить» / «Убрать», new ones a name and a value. */
function PairsEditor({ label, rows, onChange, keyHint, sep }: {
  label: string; rows: PairRow[]; onChange: (rows: PairRow[]) => void; keyHint: string; sep: string;
}) {
  const set = (i: number, patch: Partial<PairRow>) => onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  return (
    <fieldset className="pairs">
      <legend>{label}</legend>
      {rows.map((r, i) => (
        <div key={i} className="pair-row">
          {r.existing ? (
            <>
              <code className="pair-key">{r.key}</code>
              <span className="muted small">{sep}</span>
              {r.mode === "keep" && <span className="secret-set">задан · не показывается</span>}
              {r.mode === "replace" && (
                <input type="password" autoComplete="new-password" aria-label={`${r.key}: новое значение`} autoFocus value={r.value}
                  placeholder="новое значение" onChange={(e) => set(i, { value: e.currentTarget.value })} />
              )}
              {r.mode === "remove" && <span className="error-text small">будет убран</span>}
              {r.mode === "keep" ? (
                <>
                  <button type="button" className="button small" onClick={() => set(i, { mode: "replace", value: "" })}>Заменить</button>
                  <button type="button" className="button small danger" onClick={() => set(i, { mode: "remove" })}>Убрать</button>
                </>
              ) : (
                <button type="button" className="button small" onClick={() => set(i, { mode: "keep", value: "" })}>Отмена</button>
              )}
            </>
          ) : (
            <>
              <input type="text" aria-label="Имя" placeholder={keyHint} spellCheck={false} value={r.key}
                onChange={(e) => set(i, { key: e.currentTarget.value })} />
              <span className="muted small">{sep}</span>
              <input type="password" autoComplete="new-password" aria-label="Значение" placeholder="значение" value={r.value}
                onChange={(e) => set(i, { value: e.currentTarget.value })} />
              <button type="button" className="button small" onClick={() => onChange(rows.filter((_, j) => j !== i))}>Убрать</button>
            </>
          )}
        </div>
      ))}
      <button type="button" className="button small" onClick={() => onChange([...rows, emptyPair()])}>Добавить</button>
    </fieldset>
  );
}

export function ServerForm({ builtins, editing, onSaved, onCancel }: {
  builtins: string[]; editing?: McpServer; onSaved: (v: McpServers, id: string) => void; onCancel?: () => void;
}) {
  const initial = editing ? fromServer(editing) : EMPTY;
  const [f, setF] = useState<FormState>(initial);
  const [run, busy] = useAction();
  const [test, setTest] = useState<McpTestResult>();
  const id = useId();
  const dirty = JSON.stringify(f) !== JSON.stringify(initial);
  const argsError = parseArgDefaults(f.arg_defaults).error;
  useUnsavedGuard(dirty);
  const set = <K extends keyof FormState>(k: K, v: FormState[K]) => setF((x) => ({ ...x, [k]: v }));
  const field = (k: "id" | "title" | "url" | "command" | "tool_prefix" | "tools" | "private_tools" | "timeout_ms", label: string,
    props: React.InputHTMLAttributes<HTMLInputElement> = {}, help?: string) => (
    <div className="field">
      <label htmlFor={`${id}-${k}`}>{label}</label>
      <input id={`${id}-${k}`} type="text" spellCheck={false} value={f[k]} onChange={(e) => set(k, e.target.value)} {...props} />
      {help && <p className="field-help">{help}</p>}
    </div>
  );
  const check = (k: "send_turn_context" | "share_person" | "disable_sse" | "enabled", label: string, title?: string, disabled?: boolean) => (
    <label className="check" title={title}>
      <input type="checkbox" checked={f[k]} disabled={disabled} onChange={(e) => set(k, e.currentTarget.checked)} />
      {label}
    </label>
  );
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const server = toServer(f);
    let view: McpServers | undefined;
    if (await run(async () => { view = await mcpApi.save(server); }, editing ? `${server.id}: сохранён` : `${server.id}: добавлен`)) {
      setTest(undefined);
      onSaved(view!, server.id);
    }
  };
  return (
    <form className="stack" onSubmit={submit}>
      {field("id", "Id", { required: true, pattern: "[a-z0-9][a-z0-9-]{0,39}", readOnly: Boolean(editing), placeholder: "github" },
        editing ? "Не меняется: им подписаны вызовы в журнале." : "Латиница в нижнем регистре, цифры, дефис.")}
      {field("title", "Название", { placeholder: "GitHub" })}
      <div className="field">
        <label htmlFor={`${id}-transport`}>Подключение</label>
        <select id={`${id}-transport`} value={f.transport} onChange={(e) => set("transport", e.target.value as McpTransport)}>
          <option value="http">HTTP (Streamable HTTP)</option>
          <option value="stdio">stdio (команда на машине хаба)</option>
          <option value="builtin">встроенный ещё раз</option>
        </select>
      </div>
      {f.transport === "http" && (
        <>
          {field("url", "URL", { placeholder: "https://mcp.example.com/mcp", required: true })}
          <PairsEditor label="Заголовки" rows={f.headers} onChange={(r) => set("headers", r)} keyHint="Authorization" sep=":" />
          {editing && <p className="field-help">Сменили адрес — введите значения заголовков заново: прежние на новый адрес не уходят.</p>}
          {check("disable_sse", "Без GET-потока уведомлений", "для stateless-серверов, которые его не держат (как HA)")}
        </>
      )}
      {f.transport === "stdio" && (
        <>
          {field("command", "Команда", { placeholder: "/usr/local/bin/mcp-server", required: true })}
          <div className="field">
            <label htmlFor={`${id}-args`}>Аргументы, по одному в строке</label>
            <textarea id={`${id}-args`} rows={3} spellCheck={false} placeholder={"--root\n/srv/files"} value={f.args} onChange={(e) => set("args", e.target.value)} />
          </div>
          <PairsEditor label="Окружение процесса" rows={f.env} onChange={(r) => set("env", r)} keyHint="TOKEN" sep="=" />
          <p className="field-help">Окружение хаба процессу не передаётся, кроме PATH, HOME, LANG и TZ.</p>
        </>
      )}
      {f.transport === "builtin" && (
        <div className="field">
          <label htmlFor={`${id}-builtin`}>Встроенный сервер</label>
          <select id={`${id}-builtin`} value={f.builtin} onChange={(e) => set("builtin", e.target.value)} required>
            <option value="" disabled>выберите</option>
            {builtins.map((b) => <option key={b} value={b}>{b}</option>)}
          </select>
        </div>
      )}
      {field("tool_prefix", "Приставка к именам инструментов", { placeholder: "gh_", pattern: "[A-Za-z][A-Za-z0-9_-]{0,15}" },
        "Разводит одинаковые имена разных серверов: gh_ → gh_search.")}
      {field("tools", "Только эти инструменты", {}, "Через запятую, имена на сервере; пусто — все.")}
      {field("private_tools", "Личные инструменты", {}, "Их аргументы и ответы в журнал и лог идут без содержимого.")}
      {field("timeout_ms", "Потолок вызова, мс", { inputMode: "numeric", pattern: "[0-9]*" }, "Пусто — 15 000 для HTTP, 10 000 для остальных.")}
      <div className="field">
        <label htmlFor={`${id}-arg_defaults`}>Аргументы по умолчанию, JSON</label>
        <textarea id={`${id}-arg_defaults`} rows={3} spellCheck={false} value={f.arg_defaults}
          placeholder={'{"weather_forecast": {"wind_speed_unit": "ms"}}'} aria-invalid={Boolean(argsError)}
          onChange={(e) => set("arg_defaults", e.target.value)} />
        {argsError ? <p className="field-help error-text">{argsError}</p>
          : <p className="field-help">По инструменту (имя на сервере): что подставить, если модель аргумент не задала. Заданное моделью не трогается.</p>}
      </div>
      {check("send_turn_context", "Передавать станцию и комнату хода", "в _meta вызова: io.github.alice-and-cheshire/turn")}
      {check("share_person", "…и кто говорит", "имя и id узнанного голоса", !f.send_turn_context)}
      {check("enabled", "Включён")}
      {test && <TestResult r={test} />}
      <div className="section-actions">
        <button className="button primary" type="submit" disabled={busy || !f.id.trim() || Boolean(argsError) || (Boolean(editing) && !dirty)}>
          {editing ? "Сохранить" : "Добавить"}
        </button>
        <button className="button" type="button" disabled={busy || !f.id.trim() || Boolean(argsError)}
          onClick={() => run(async () => setTest(await mcpApi.test({ server: toServer(f) })))}>Проверить введённое</button>
        {editing && dirty && <button className="button" type="button" onClick={() => { setF(initial); onCancel?.(); }}>Отменить</button>}
        {dirty && editing && <Chip tone="warn">не сохранено</Chip>}
      </div>
    </form>
  );
}
