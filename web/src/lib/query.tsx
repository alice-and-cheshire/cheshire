import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

// The UI's query cache (TanStack Query). No retries: the hub is in the LAN, an error is shown at once, and
// the poll asks again anyway. Returning to the tab repeats only the polls (usePoll sets
// refetchOnWindowFocus itself); window focus does not repeat the other queries.
export function newQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false },
      mutations: { retry: false },
    },
  });
}

export const queryClient = newQueryClient();

export function QueryProvider({ client = queryClient, children }: { client?: QueryClient; children: ReactNode }) {
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}
