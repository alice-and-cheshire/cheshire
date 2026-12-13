import { describe, expect, it } from "vitest";
import { ApiError, Client, type Transport } from "../api/client";
import { ProvidersClient } from "../api/providers";
import { McpClient, parseArgDefaults, parseList, parsePairs, secretKeys, target, toInput, toolCounts, type McpServer } from "../api/mcp";

const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });

const server: McpServer = {
  id: "gh", title: "GitHub", transport: "http", url: "https://mcp.example.com/mcp", headers: { Authorization: { set: true } },
  enabled: true, origin: "store", editable: true, state: "ready", tool_prefix: "gh_",
  tool_status: [
    { name: "search", exposed: "gh_search", status: "active" },
    { name: "calc", exposed: "gh_calc", status: "collision", owner: "calc" },
  ],
};

describe("McpClient", () => {
  it("paths and bodies per the contract, POST is JSON", async () => {
    const calls: { url: string; init: RequestInit }[] = [];
    const t: Transport = async (url, init) => {
      calls.push({ url, init });
      return json({ servers: [], ok: true, tools: [] });
    };
    const c = new McpClient(new Client(t));
    await c.servers();
    await c.save(toInput(server));
    await c.remove("gh");
    await c.test({ id: "gh" });
    await c.tool("gh", "search", false);
    expect(calls.map((x) => `${x.init.method ?? "GET"} ${x.url}`)).toEqual([
      "GET /ui/api/mcp/servers",
      "POST /ui/api/mcp/servers/save",
      "POST /ui/api/mcp/servers/delete",
      "POST /ui/api/mcp/servers/test",
      "POST /ui/api/mcp/servers/tool",
    ]);
    expect(JSON.parse(String(calls[4]!.init.body))).toEqual({ id: "gh", tool: "search", enabled: false });
    expect((calls[1]!.init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    // The secret goes out empty: "keep the old one".
    expect(JSON.parse(String(calls[1]!.init.body)).server.headers).toEqual({ Authorization: "" });
    expect(JSON.parse(String(calls[2]!.init.body))).toEqual({ id: "gh" });
  });

  it("a hub error comes with its text", async () => {
    const c = new McpClient(new Client(async () => json({ error: "id занят" }, 409)));
    await expect(c.save(toInput(server))).rejects.toMatchObject({ message: "id занят", status: 409 });
  });
});

describe("one client for all sections", () => {
  it("a 401 from the MCP registry and providers leads to login, like the rest of the API", async () => {
    const base = new Client(async () => json({ error: "нужен вход" }, 401));
    let n = 0;
    base.onUnauthorized = () => n++;
    await expect(new McpClient(base).servers()).rejects.toMatchObject({ status: 401 });
    await expect(new ProvidersClient(base).get()).rejects.toMatchObject({ status: 401 });
    await expect(new ProvidersClient(base).save({ kind: "tts" })).rejects.toMatchObject({ status: 401 });
    expect(n).toBe(3);
  });
  it("cancelling a poll reaches the providers request", async () => {
    const seen: (AbortSignal | null | undefined)[] = [];
    const base = new Client((_u, init) => {
      seen.push(init.signal);
      return new Promise((_, rej) => init.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError"))));
    });
    const ctl = new AbortController();
    const p = new ProvidersClient(base).get(ctl.signal);
    ctl.abort();
    const err = await p.catch((e) => e);
    expect(err).not.toBeInstanceOf(ApiError);
    expect(seen[0]?.aborted).toBe(true);
  });
  it("network failure is an offline ApiError with the same text", async () => {
    const base = new Client(async () => { throw new TypeError("Failed to fetch"); });
    const err = await new McpClient(base).test({ id: "gh" }).catch((e) => e);
    expect(err).toMatchObject({ message: "хаб недоступен", status: 0 });
  });
});

describe("forms", () => {
  it("headers and env per line", () => {
    expect(parsePairs("Authorization: Bearer a:b\n\n X-Team : core \nNoValue", ":")).toEqual({
      Authorization: "Bearer a:b", "X-Team": "core", NoValue: "",
    });
    expect(parsePairs("TOKEN=x=y\nEMPTY=", "=")).toEqual({ TOKEN: "x=y", EMPTY: "" });
    expect(parsePairs("  \n", ":")).toBeUndefined();
    expect(secretKeys(server.headers, ":")).toBe("Authorization:");
  });

  it("lists, target and tool count", () => {
    expect(parseList("a, b\nc,,")).toEqual(["a", "b", "c"]);
    expect(parseList(" ")).toBeUndefined();
    expect(target(server)).toBe("https://mcp.example.com/mcp");
    expect(target({ transport: "stdio", command: "/bin/mcp", args: ["--root", "/srv"] })).toBe("/bin/mcp --root /srv");
    expect(target({ transport: "builtin", builtin: "calc" })).toBe("встроенный: calc");
    expect(toolCounts(server)).toEqual({ active: 1, total: 2 });
  });
});

describe("tools on the server page", () => {
  it("switched-off tools a failed server did not return are still visible, so they can be switched on", async () => {
    const { toolRows } = await import("../pages/integrations/McpTools");
    expect(toolRows({ tool_status: server.tool_status, disabled_tools: ["search", "gone"] }).map((t) => `${t.name}:${t.status}`))
      .toEqual(["search:active", "calc:collision", "gone:disabled"]);
  });
});

describe("parseArgDefaults", () => {
  it("an object of objects, empty is none", () => {
    expect(parseArgDefaults("")).toEqual({});
    expect(parseArgDefaults("  {} ")).toEqual({});
    expect(parseArgDefaults('{"weather_forecast": {"wind_speed_unit": "ms"}}')).toEqual({
      value: { weather_forecast: { wind_speed_unit: "ms" } },
    });
  });
  it("names what is wrong", () => {
    expect(parseArgDefaults("{").error).toBe("не JSON");
    expect(parseArgDefaults("[]").error).toMatch(/нужен объект/);
    expect(parseArgDefaults('{"t": 1}').error).toMatch(/^t: /);
    expect(parseArgDefaults('{"t": {"a": null}}').error).toMatch(/^t\.a: /);
  });
  it("goes back to the hub with the record", () => {
    const s = { ...server, arg_defaults: { search: { per_page: 5 } } };
    expect(toInput(s).arg_defaults).toEqual({ search: { per_page: 5 } });
  });
});
