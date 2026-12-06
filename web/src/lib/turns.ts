import type { TurnSummary } from "../api/types";

// The state of the paged list of turns. The first page is re-requested every
// 10 s, and the user may have loaded a few more: new turns are glued on
// top without losing the loaded tail.

export interface TurnListState {
  items: TurnSummary[];
  /** Whether there is more to load with the before cursor. */
  hasMore: boolean;
}

export const emptyTurns: TurnListState = { items: [], hasMore: false };

const ts = (t: TurnSummary) => Date.parse(t.at);

/** A page loaded with the cursor: appended to the tail without duplicates. */
export function appendPage(state: TurnListState, page: TurnSummary[], limit: number): TurnListState {
  const seen = new Set(state.items.map((t) => t.id));
  return {
    items: [...state.items, ...page.filter((t) => !seen.has(t.id))],
    hasMore: page.length >= limit,
  };
}

/**
 * A fresh first page. If it overlaps what is already shown, it
 * replaces the start of the list (turns within the page window may have changed), and the tail
 * older than the page stays. If it does not overlap and is full, there is a gap between them
 * that the cursor can no longer close: start the list over from this page.
 */
export function mergeHead(state: TurnListState, page: TurnSummary[], limit: number): TurnListState {
  if (state.items.length === 0 || page.length < limit) {
    // An incomplete page is the whole list under the current filters.
    if (page.length < limit) return { items: page, hasMore: false };
    return { items: page, hasMore: true };
  }
  const ids = new Set(page.map((t) => t.id));
  const overlap = state.items.some((t) => ids.has(t.id));
  if (!overlap) return { items: page, hasMore: true };
  const oldest = ts(page[page.length - 1]!);
  const tail = state.items.filter((t) => !ids.has(t.id) && ts(t) <= oldest);
  return { items: [...page, ...tail], hasMore: state.hasMore };
}

/** The cursor for the next page: the time of the last item. */
export function nextCursor(state: TurnListState): string | undefined {
  return state.items[state.items.length - 1]?.at;
}

/** Turns that were not in prev, to highlight the "new" ones. */
export function freshIds(prev: TurnListState, next: TurnListState): Set<string> {
  const seen = new Set(prev.items.map((t) => t.id));
  return new Set(next.items.filter((t) => !seen.has(t.id)).map((t) => t.id));
}
