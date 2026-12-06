import { describe, expect, it } from "vitest";
import { Client } from "../api/client";
import { buildChange, clearLegacy, hasChanges, ProvidersClient, type ProviderSetting } from "../api/providers";

const settings: ProviderSetting[] = [
  { key: "TTS_URL", kind: "tts", type: "url", doc: "", set: true, value: "http://tts/v1", source: "store" },
  { key: "TTS_VOICE", kind: "tts", type: "string", doc: "", set: true, value: "alloy", source: "store" },
  { key: "TTS_MODEL", kind: "tts", type: "string", doc: "", set: false },
  { key: "TTS_API_KEY", kind: "tts", type: "string", doc: "", secret: true, set: true, source: "store" },
  { key: "STT_URL", kind: "stt", type: "url", doc: "", set: true, value: "http://stt/v1", source: "env", read_only: true },
  { key: "ANTHROPIC_API_KEY", kind: "llm", legacy: true, type: "string", doc: "", secret: true, set: true, source: "env", read_only: true },
  { key: "NEBIUS_API_KEY", kind: "llm", legacy: true, type: "string", doc: "", secret: true, set: true, source: "store" },
  { key: "TAVILY_API_KEY", kind: "search", type: "string", doc: "", secret: true, set: true, source: "env", read_only: true, stored_too: true },
  { key: "ALICE_MAX_SEARCHES", kind: "search", type: "int", doc: "", default: "3", set: false },
];

describe("buildChange", () => {
  it("sends nothing for an untouched form", () => {
    const c = buildChange(settings, "tts", { TTS_URL: "http://tts/v1", TTS_VOICE: "alloy", TTS_MODEL: "" }, new Set());
    expect(hasChanges(c)).toBe(false);
    expect(c.kind).toBe("tts");
  });
  it("sends changed values, empties to erase, typed secrets only", () => {
    const c = buildChange(settings, "tts", { TTS_URL: " http://new/v1 ", TTS_VOICE: "", TTS_API_KEY: "sk" }, new Set());
    expect(c.values).toEqual({ TTS_URL: "http://new/v1", TTS_API_KEY: "sk" });
    expect(c.clear).toEqual(["TTS_VOICE"]);
  });
  it("clears a saved secret only on request, never env keys", () => {
    const c = buildChange(settings, "tts", { TTS_URL: "http://tts/v1", TTS_VOICE: "alloy" }, new Set(["TTS_API_KEY"]));
    expect(c.clear).toEqual(["TTS_API_KEY"]);
    const stt = buildChange(settings, "stt", { STT_URL: "http://other/v1" }, new Set());
    expect(hasChanges(stt)).toBe(false);
    const llm = buildChange(settings, "llm", {}, new Set(["ANTHROPIC_API_KEY"]));
    expect(hasChanges(llm)).toBe(false);
  });
});

describe("web search and legacy names", () => {
  it("search is its own kind: an environment key is not sent, a number goes as typed", () => {
    const c = buildChange(settings, "search", { ALICE_MAX_SEARCHES: " 5 " }, new Set(["TAVILY_API_KEY"]));
    expect(c).toEqual({ kind: "search", values: { ALICE_MAX_SEARCHES: "5" } });
  });
  it("a stored legacy name is cleared separately and does not get into the form", () => {
    expect(hasChanges(buildChange(settings, "llm", { NEBIUS_API_KEY: "x" }, new Set(["NEBIUS_API_KEY"])))).toBe(false);
    expect(clearLegacy(settings.find((s) => s.key === "NEBIUS_API_KEY")!)).toEqual({ kind: "llm", clear: ["NEBIUS_API_KEY"] });
  });
});

describe("ProvidersClient", () => {
  it("posts JSON and reports the hub's error text", async () => {
    const calls: { url: string; init: RequestInit }[] = [];
    const client = new ProvidersClient(new Client(async (url, init) => {
      calls.push({ url, init });
      return new Response(JSON.stringify({ error: "TTS_URL is set by the environment" }), { status: 409 });
    }));
    await expect(client.save({ kind: "tts", values: { TTS_URL: "x" } })).rejects.toThrow("set by the environment");
    expect(calls[0]!.url).toBe("/ui/api/providers/save");
    expect((calls[0]!.init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    expect(JSON.parse(String(calls[0]!.init.body))).toEqual({ kind: "tts", values: { TTS_URL: "x" } });
  });
});
