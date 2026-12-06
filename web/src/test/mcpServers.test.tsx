// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { McpServers } from "../api/mcp";
import { MCP_INTERVAL_MS, useMcpServers } from "../pages/integrations/data";
import { pollHarness } from "./pollHarness";

// A POST answer (save, switch) replaces the polled registry at once, and a poll started before
// the POST does not overwrite it: the old state from the hub does not come back.

const reg = (title: string) => ({ servers: [{ id: "gh", title }] }) as unknown as McpServers;

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("MCP registry", () => {
  it("a POST is visible at once, a poll from before the POST does not bring back the old state", async () => {
    const answers: { resolve: (r: Response) => void; signal?: AbortSignal | null }[] = [];
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => new Promise<Response>((resolve, reject) => {
      init.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
      answers.push({ resolve, signal: init.signal });
    }));
    const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200 });
    const { result } = renderHook(() => useMcpServers(), { wrapper: pollHarness.wrapper() });
    await act(async () => { await vi.advanceTimersByTimeAsync(10); });
    await act(async () => { answers[0]!.resolve(json(reg("A"))); await vi.advanceTimersByTimeAsync(10); });
    expect(result.current.data?.servers[0]?.title).toBe("A");

    await act(async () => { await vi.advanceTimersByTimeAsync(MCP_INTERVAL_MS); }); // the poll went out, no answer yet
    const stale = answers.length - 1;
    await act(async () => { result.current.update(reg("B")); await vi.advanceTimersByTimeAsync(10); });
    expect(result.current.data?.servers[0]?.title).toBe("B");
    await act(async () => { answers[stale]!.resolve(json(reg("A"))); await vi.advanceTimersByTimeAsync(10); });
    expect(result.current.data?.servers[0]?.title).toBe("B");
    const fresh = answers.length - 1;
    expect(fresh).toBeGreaterThan(stale);
    await act(async () => { answers[fresh]!.resolve(json(reg("C"))); await vi.advanceTimersByTimeAsync(10); });
    expect(result.current.data?.servers[0]?.title).toBe("C");
  });
});
