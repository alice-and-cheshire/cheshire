// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { AuthProvider, useAuth } from "../auth";
import { newQueryClient } from "../lib/query";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("AuthProvider", () => {
  it(`a 401 from any request re-reads "who am I" and drops the previous user's cache`, async () => {
    let user: string | undefined = "ann";
    let meCalls = 0;
    vi.stubGlobal("fetch", async (url: string) => {
      if (url === "/ui/api/auth/me") {
        meCalls++;
        return new Response(JSON.stringify({ auth: "required", user, role: user ? "admin" : undefined }));
      }
      return new Response(JSON.stringify({ error: "нужен вход" }), { status: 401 });
    });
    const client = newQueryClient();
    client.setQueryData(["settings"], { keys: [] });
    // API tokens are under "auth" too, but they are user data: logout drops them.
    client.setQueryData(["auth", "tokens"], { tokens: [{ id: "t1", name: "ha" }] });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}><AuthProvider>{children}</AuthProvider></QueryClientProvider>
    );
    const { result } = renderHook(() => useAuth(), { wrapper });
    await vi.waitFor(() => expect(result.current.me?.user).toBe("ann"));
    expect(result.current.isAdmin).toBe(true);

    user = undefined;
    await act(async () => { await api.settings().catch(() => {}); });
    await vi.waitFor(() => expect(result.current.signedIn).toBe(false));
    expect(meCalls).toBe(2);
    expect(client.getQueryData(["settings"])).toBeUndefined();
    expect(client.getQueryData(["auth", "tokens"])).toBeUndefined();
    expect(client.getQueryData(["auth", "me"])).toBeDefined();
  });
});
