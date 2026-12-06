import { focusManager, useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";

// Shared polling hooks. The principle: while the tab is hidden, do not bother the hub; on return,
// one request at once, then on schedule again. A poll is a TanStack Query query: cancelling
// the previous request when the key changes, the cache, refreshing after a POST and tab visibility
// (focusManager listens to visibilitychange) all come from it.

export interface Poll<T> {
  data?: T;
  error?: Error;
  /** The time of the last successful answer. */
  at?: number;
  loading: boolean;
  refresh: () => void;
}

/** The tab is visible (TanStack Query's focusManager): a poll opened while the tab is hidden waits for it to show. */
const tabVisible = () => focusManager.isFocused();

/**
 * Polls load every intervalMs (0 means once per page view). key is what is requested
 * (section and parameters): when it changes, the previous request is cancelled and the data is another key's.
 */
export function usePoll<T>(key: readonly unknown[], load: (signal: AbortSignal) => Promise<T>, intervalMs: number): Poll<T> {
  const polling = intervalMs > 0;
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => load(signal),
    // A hidden tab: the interval stands still (no refetchIntervalInBackground), the first request waits
    // for the tab to show; once shown, a request goes at once (refetchOnWindowFocus). A one-off query runs once per
    // page view; returning to the tab does not repeat it.
    enabled: polling ? tabVisible : true,
    refetchInterval: polling ? intervalMs : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: polling,
  });
  const { refetch } = q;
  const refresh = useCallback(() => void refetch(), [refetch]);
  return { data: q.data, error: q.error ?? undefined, at: q.dataUpdatedAt || undefined, loading: q.isPending, refresh };
}

// One second ticker for the whole app: relative times and countdowns
// subscribe to it instead of each element starting its own timer.
const listeners = new Set<() => void>();
let tickTimer: ReturnType<typeof setInterval> | undefined;
let nowValue = Date.now();

function subscribe(cb: () => void) {
  listeners.add(cb);
  if (!tickTimer) {
    tickTimer = setInterval(() => {
      nowValue = Date.now();
      listeners.forEach((l) => l());
    }, 1000);
  }
  return () => {
    listeners.delete(cb);
    if (listeners.size === 0) {
      clearInterval(tickTimer);
      tickTimer = undefined;
    }
  };
}

/** The current time rounded down to granularityMs: re-renders only when it changes. */
export function useNow(granularityMs = 1000): number {
  const snap = useSyncExternalStore(subscribe, () => Math.floor(nowValue / granularityMs));
  return snap * granularityMs;
}

/** A value that updates only after a pause of ms (search while typing). */
export function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}
