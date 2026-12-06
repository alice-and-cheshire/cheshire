import type { McpServer, McpServerInput, McpServers, McpToolState, McpToolStatus } from "./mcp";

// Mock of the MCP registry for `VITE_MOCK=1 npm run dev`: in memory, no real connections.

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const tools = (list: [string, string, McpToolState?][], prefix = ""): McpToolStatus[] =>
  list.map(([name, description, status = "active"]) => ({ name, exposed: prefix + name, description, status }));

const mockState: McpServers = {
  editable: true,
  tool_switches: true,
  builtins: ["calc"],
  active: [],
  servers: [
    { id: "home-assistant", title: "Home Assistant", transport: "http", url: "http://ha.example.lan:8123/api/mcp", headers: { Authorization: { set: true } },
      disable_sse: true, enabled: true, timeout_ms: 30000, origin: "builtin", editable: false, state: "ready", since: ago(310), listed_at: ago(4),
      disabled_tools: ["HassCancelAllTimers"],
      tool_status: tools([
        ["GetLiveContext", "Provides real-time information about the CURRENT state, value, or mode of devices, sensors, entities, or areas."],
        ["HassTurnOn", "Turns on/opens/presses a device or entity."],
        ["HassTurnOff", "Turns off/closes a device or entity."],
        ["HassLightSet", "Sets the brightness percentage or color of a light."],
        ["HassClimateSetTemperature", "Sets the target temperature of a climate device or entity."],
        ["HassMediaPause", "Pauses a media player."],
        ["HassMediaUnpause", "Resumes a media player."],
        ["HassListAddItem", "Add item to a todo list."],
        ["HassListCompleteItem", "Complete item on a todo list."],
        ["todo__get_items", "Query a to-do list to find out what items are on it."],
        ["HassCancelAllTimers", "Cancels all timers.", "disabled"],
        ["HassStartTimer", "Starts a new timer.", "filtered"],
        ["HassBroadcast", "Broadcast a message through the home.", "filtered"],
      ]) },
    { id: "calc", title: "Калькулятор", transport: "builtin", builtin: "calc", enabled: true, origin: "builtin", editable: false,
      enable_key: "CHESHIRE_MCP_CALC", send_turn_context: true, share_person: true, state: "ready", since: ago(310), listed_at: ago(310),
      tool_status: tools([["calculate", "Evaluate an arithmetic expression."], ["convert_units", "Convert between units."], ["time_until", "Time left until a date or time."]]) },
    { id: "open-meteo", title: "Погода (Open-Meteo)", transport: "http", url: "http://open-meteo.example.lan:3000/mcp", headers: { Authorization: { set: true } },
      enabled: true, origin: "store", editable: true, tools: ["weather_forecast", "geocoding"], state: "ready", since: ago(310), listed_at: ago(310),
      tool_status: tools([
        ["weather_forecast", "Weather forecast for a location (Open-Meteo)."], ["geocoding", "Find coordinates of a place by name."],
        ["air_quality", "Air quality forecast.", "filtered"],
      ]) },
    { id: "anekdot", title: "Анекдоты", transport: "http", url: "http://anekdot.example.lan:8090/mcp", enabled: true, origin: "store", editable: true,
      state: "ready", since: ago(310), listed_at: ago(310),
      tool_status: tools([["anekdot", "Анекдот с anekdot.ru на тему."]]) },
    { id: "berlin-transport", title: "Транспорт Берлина", transport: "http", url: "http://transport.example.lan:8090/mcp", enabled: false, origin: "store", editable: true,
      state: "disabled", tool_status: [] },
    { id: "github", title: "GitHub", transport: "http", url: "https://mcp.example.com/github/mcp", headers: { Authorization: { set: true } },
      enabled: true, origin: "store", editable: true, tool_prefix: "gh_", state: "ready", since: ago(95), listed_at: ago(5),
      tool_status: tools([
        ["search_repositories", "Search for GitHub repositories."], ["get_file_contents", "Get the contents of a file or directory."],
        ["list_issues", "List issues in a repository."], ["create_issue", "Create a new issue."], ["get_issue", "Get details of an issue."],
        ["list_pull_requests", "List pull requests."], ["get_pull_request", "Get details of a pull request."], ["search_code", "Search code across repositories."],
      ], "gh_") },
    { id: "files", title: "Файлы", transport: "http", url: "http://files.example.lan/mcp", enabled: true, origin: "store", editable: true,
      tool_prefix: "fs_", state: "failing", since: ago(12), error: "connect: dial tcp 192.0.2.10:80: connection refused", tool_status: [] },
  ],
};

export async function mockMcp(input: string, init: RequestInit): Promise<Response> {
  const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });
  await new Promise((r) => setTimeout(r, 200));
  const body = init.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
  mockState.active = mockState.servers.flatMap((s) => s.tool_status.filter((t) => t.status === "active").map((t) => t.exposed));
  if (input.endsWith("/servers")) return json(mockState);
  if (input.endsWith("/save")) {
    const s = body.server as McpServerInput;
    const view: McpServer = { ...s, env: undefined, headers: undefined, origin: "store", editable: true, state: s.enabled ? "ready" : "disabled",
      tool_status: s.enabled ? [{ name: "search", exposed: `${s.tool_prefix ?? ""}search`, status: "active" }] : [] };
    const i = mockState.servers.findIndex((x) => x.id === s.id);
    if (i >= 0 && !mockState.servers[i]!.editable) return json({ error: `id «${s.id}» занят` }, 409);
    if (i >= 0) view.disabled_tools = mockState.servers[i]!.disabled_tools;
    if (i >= 0) mockState.servers[i] = view; else mockState.servers.push(view);
    return json(mockState);
  }
  if (input.endsWith("/tool")) {
    const s = mockState.servers.find((x) => x.id === body.id && !x.shadowed);
    if (!s) return json({ error: `нет такого сервера: ${String(body.id)}` }, 404);
    const name = String(body.tool);
    const off = new Set(s.disabled_tools ?? []);
    if (body.enabled) off.delete(name); else off.add(name);
    s.disabled_tools = [...off].sort();
    s.tool_status = s.tool_status.map((t) => t.name !== name || t.status === "filtered" || t.status === "not_listed" ? t
      : { ...t, status: body.enabled ? "active" : "disabled" });
    return json(mockState);
  }
  if (input.endsWith("/delete")) {
    mockState.servers = mockState.servers.filter((x) => x.id !== body.id || !x.editable);
    return json(mockState);
  }
  if (input.endsWith("/test")) {
    return json({ ok: true, duration_ms: 120, server: "mock 1.0", tools: [{ name: "search", exposed: "search", status: "active", description: "Поиск" }] });
  }
  return json({ error: "нет такого пути" }, 404);
}
