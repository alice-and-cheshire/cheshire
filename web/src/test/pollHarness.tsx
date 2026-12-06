import type { ReactNode } from "react";
import { usePoll } from "../lib/hooks";
import { newQueryClient, QueryProvider } from "../lib/query";

// The poll under test: one call per implementation, so the behaviour tests do not depend on it.
export const pollHarness = {
  use<T>(key: string[], load: (signal: AbortSignal) => Promise<T>, intervalMs: number) {
    return usePoll(key, load, intervalMs);
  },
  /** A tree of its own per test: the query cache does not carry over from test to test. */
  wrapper() {
    const client = newQueryClient();
    return function Wrapper({ children }: { children: ReactNode }) {
      return <QueryProvider client={client}>{children}</QueryProvider>;
    };
  },
};
