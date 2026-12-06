import { createContext, useCallback, useContext, useMemo, type ReactNode } from "react";
import { api } from "./api/client";
import type { Overview, Station } from "./api/types";
import { usePoll } from "./lib/hooks";

// Almost every page needs the hub overview (station names for filters, the
// "hub not answering" banner), so it is polled once for the whole app.

export const OVERVIEW_INTERVAL_MS = 5000;

interface App {
  overview?: Overview;
  error?: Error;
  /** The time of the hub's last successful answer. */
  at?: number;
  loading: boolean;
  refresh: () => void;
  stations: Station[];
  stationName: (id?: string, fallback?: string) => string;
}

const AppCtx = createContext<App | null>(null);

export function AppProvider({ children }: { children: ReactNode }) {
  const poll = usePoll(["overview"], (s) => api.overview(s), OVERVIEW_INTERVAL_MS);
  const stations = useMemo(() => poll.data?.stations ?? [], [poll.data]);
  const stationName = useCallback(
    (id?: string, fallback?: string) => {
      if (!id) return fallback || "—";
      return stations.find((s) => s.device_id === id)?.name || fallback || id;
    },
    [stations],
  );
  // usePoll resets error on the first successful answer: if there is an error, the last poll failed.
  const value: App = {
    overview: poll.data,
    error: poll.error,
    at: poll.at,
    loading: poll.loading,
    refresh: poll.refresh,
    stations,
    stationName,
  };
  return <AppCtx.Provider value={value}>{children}</AppCtx.Provider>;
}

export function useApp(): App {
  const v = useContext(AppCtx);
  if (!v) throw new Error("useApp outside AppProvider");
  return v;
}
