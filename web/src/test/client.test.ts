import { describe, expect, it } from "vitest";
import { ApiError, Client, query, type Transport } from "../api/client";

function recorder(respond: (url: string, init: RequestInit) => Response | Promise<Response>) {
  const calls: { url: string; init: RequestInit }[] = [];
  const t: Transport = async (url, init) => {
    calls.push({ url, init });
    return respond(url, init);
  };
  return { calls, client: new Client(t) };
}
const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });

describe("query", () => {
  it("omits empty values", () => {
    expect(query({ a: "", b: undefined, c: null, d: 0, e: "x y" })).toBe("?d=0&e=x+y");
    expect(query({})).toBe("");
  });
});

describe("Client", () => {
  it("GET paths per the contract", async () => {
    const { calls, client } = recorder(() => json({ turns: [], points: [], lines: [] }));
    await client.turns({ limit: 50, before: "2026-11-29T14:00:00Z", device_id: "", route: "llm", q: "чай" });
    await client.history("R00000000TEST1", 360);
    await client.turn("01JD/x");
    await client.logs({ device_id: "FF98", level: "WARN", limit: 200 });
    expect(calls.map((c) => c.url)).toEqual([
      "/ui/api/turns?limit=50&before=2026-11-29T14%3A00%3A00Z&route=llm&q=%D1%87%D0%B0%D0%B9",
      "/ui/api/stations/R00000000TEST1/history?minutes=360",
      "/ui/api/turns/01JD%2Fx",
      "/ui/api/logs?device_id=FF98&level=WARN&limit=200",
    ]);
  });
  it("POST is JSON with Content-Type application/json", async () => {
    const { calls, client } = recorder(() => json({ ok: true }));
    await client.volume({ device_id: "R10", level: 40 });
    await client.announce({ text: "ужин", device_ids: [] });
    await client.display({ device_id: "R10", text: "4°", scroll: false, duration_ms: 5000 });
    const [v, a, d] = calls;
    expect(v!.url).toBe("/ui/api/volume");
    expect(v!.init.method).toBe("POST");
    expect(new Headers(v!.init.headers).get("Content-Type")).toBe("application/json");
    expect(JSON.parse(String(v!.init.body))).toEqual({ device_id: "R10", level: 40 });
    expect(JSON.parse(String(a!.init.body))).toEqual({ text: "ужин", device_ids: [] });
    expect(JSON.parse(String(d!.init.body))).toEqual({ device_id: "R10", text: "4°", scroll: false, duration_ms: 5000 });
  });
  it("a hub error is the text from {error}", async () => {
    const { client } = recorder(() => json({ error: "станция не в сети" }, 409));
    await expect(client.stop({ device_id: "x" })).rejects.toMatchObject({ message: "станция не в сети", status: 409 });
  });
  it("a non-JSON error is the status code", async () => {
    const { client } = recorder(() => new Response("oops", { status: 502 }));
    await expect(client.overview()).rejects.toMatchObject({ message: "HTTP 502", status: 502 });
  });
  it("network failure is an offline ApiError", async () => {
    const client = new Client(async () => { throw new TypeError("Failed to fetch"); });
    const err = await client.overview().catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.offline).toBe(true);
  });
  it("cancellation by the caller is not offline", async () => {
    const ctl = new AbortController();
    const client = new Client((_u, init) => new Promise((_, rej) => init.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")))));
    const p = client.overview(ctl.signal);
    ctl.abort();
    const err = await p.catch((e) => e);
    expect(err).not.toBeInstanceOf(ApiError);
  });
});
