import { useMutation } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { api } from "../api/client";
import type { TurnSummary } from "../api/types";
import { Chip, Empty, ErrorBox, RelTime } from "../components/common";
import { useApp } from "../context";
import { fmtMs, fmtWhen } from "../lib/format";
import { useDebounced, useNow, usePoll } from "../lib/hooks";
import { ROUTES, routeLabel, routeTone } from "../lib/labels";
import { href, replaceRoute } from "../lib/router";
import { appendPage, emptyTurns, freshIds, mergeHead, nextCursor, type TurnListState } from "../lib/turns";

export const TURNS_LIMIT = 50;
const REFRESH_MS = 10_000;

/** The list under filter key, built from the first page's answers since at. */
interface TurnView {
  key: string;
  at: number;
  list: TurnListState;
  /** Turns of the last refresh that were not there before: highlighted. */
  fresh: Set<string>;
}

/** The list's hash with filters, so that Back from a turn card returns the same filters. */
let lastListHash = "#/turns";
export const turnsBackHref = () => lastListHash;

function TurnRow({ t, fresh }: { t: TurnSummary; fresh: boolean }) {
  const { stationName } = useApp();
  const now = useNow(60_000);
  const tone = routeTone(t.route, t.error);
  return (
    <li className={`turn-row${fresh ? " fresh" : ""}`}>
      <a href={href(["turns", t.id])}>
        <div className="turn-meta">
          <time dateTime={t.at} title={t.at}>{fmtWhen(t.at, now, true)}</time>
          <strong>{stationName(t.device_id, t.station)}</strong>
          {t.speaker && <Chip tone="accent" title="узнан по голосу">{t.speaker}</Chip>}
          {t.child_mode && <Chip tone="accent" title="ход в детском режиме">детский</Chip>}
          {t.private && <Chip tone="muted" title="ход про память о человеке: текст не сохраняется">личное</Chip>}
          <Chip tone={tone === "bad" ? "bad" : tone === "muted" ? "muted" : "info"}>{routeLabel(t.route)}</Chip>
          {t.outcome && t.outcome !== "ok" && t.outcome !== t.route && <Chip tone="muted">{t.outcome}</Chip>}
          <span className="num">{fmtMs(t.total_ms)}</span>
          {t.tools?.map((x, i) => <Chip key={`${x}-${i}`} tone="accent">{x}</Chip>)}
          {t.has_audio && <span className="muted small" title="запись ещё в памяти хаба">аудио</span>}
        </div>
        <div className="turn-text">
          {t.private ? <span className="heard muted">личное — не сохраняется</span> : <>
            <span className="heard">{t.text || <span className="muted">∅ ничего не распознано</span>}</span>
            {t.answer && <span className="answer">{t.answer}</span>}
          </>}
          {t.error && <span className="error-text">{t.error}</span>}
        </div>
      </a>
    </li>
  );
}

export function TurnsPage({ query, hidden }: { query: URLSearchParams; hidden: boolean }) {
  const { stations } = useApp();
  const device = query.get("station") ?? "";
  const route = query.get("route") ?? "";
  const q = query.get("q") ?? "";
  const [search, setSearch] = useState(q);
  const debounced = useDebounced(search, 400);

  const filterHash = href(["turns"], { station: device, route, q });
  useEffect(() => {
    if (!hidden) lastListHash = filterHash;
  }, [hidden, filterHash]);

  // Search while typing goes into the address without a new history entry. Only when the typed text changes:
  // an address changed from outside must not roll back to the old text (hence useEffectEvent).
  const typed = useEffectEvent((text: string) => {
    if (text !== q) replaceRoute(href(["turns"], { station: device, route, q: text }));
  });
  useEffect(() => typed(debounced), [debounced]);
  // The address changed from outside (Back, a link): the search field catches up (during render).
  const [shownQ, setShownQ] = useState(q);
  if (shownQ !== q) {
    setShownQ(q);
    if (q !== debounced) setSearch(q);
  }

  // The first page is polled every 10 s while the list is visible; new turns are glued on top
  // (mergeHead), and the tail loaded with the cursor stays.
  const key = `${device}\n${route}\n${q}`;
  const head = usePoll(["turns", device, route, q],
    (s) => api.turns({ limit: TURNS_LIMIT, device_id: device, route, q }, s), hidden ? 0 : REFRESH_MS);
  const [view, setView] = useState<TurnView>({ key: "", at: 0, list: emptyTurns, fresh: new Set() });
  if (head.data && head.at && (view.key !== key || view.at !== head.at)) {
    // State from the answer is set during render (as React advises for derived
    // state): a new filter starts the list over, the same one merges.
    const reset = view.key !== key;
    const list = reset ? appendPage(emptyTurns, head.data.turns, TURNS_LIMIT) : mergeHead(view.list, head.data.turns, TURNS_LIMIT);
    setView({ key, at: head.at, list, fresh: reset ? new Set() : freshIds(view.list, list) });
  }
  const list = view.key === key ? view.list : emptyTurns;
  const fresh = view.key === key ? view.fresh : new Set<string>();

  // «Показать ещё»: a page with the before cursor; an answer for a previous filter is thrown away.
  const more = useMutation({
    mutationFn: ({ before }: { key: string; before: string }) =>
      api.turns({ limit: TURNS_LIMIT, before, device_id: device, route, q }),
    onSuccess: (res, vars) => setView((v) => (v.key === vars.key ? { ...v, list: appendPage(v.list, res.turns, TURNS_LIMIT) } : v)),
  });
  const loadMore = () => {
    const before = nextCursor(list);
    if (before) more.mutate({ key, before });
  };
  // The error and the loading state only under the filter they were requested for: the page
  // as a whole shows the first page's error, and the «Показать ещё» error lives by the button.
  const moreHere = more.variables?.key === key;
  const error = head.error;
  const loading = head.loading;
  const store = head.data?.store;

  // The hidden list (a turn is open) keeps its scroll position and restores it.
  const scroll = useRef(0);
  useEffect(() => {
    if (hidden) {
      window.scrollTo(0, 0);
      return;
    }
    const y = scroll.current;
    requestAnimationFrame(() => window.scrollTo(0, y));
    const on = () => { scroll.current = window.scrollY; };
    window.addEventListener("scroll", on, { passive: true });
    return () => window.removeEventListener("scroll", on);
  }, [hidden]);

  const setFilter = (patch: Record<string, string>) => replaceRoute(href(["turns"], { station: device, route, q, ...patch }));
  const filtered = Boolean(device || route || q);

  return (
    <div className="page" hidden={hidden}>
      <div className="page-heading">
        <div>
          <h1>Разговоры</h1>
          <p className="muted small">
            {store === "memory" ? "База не ответила: источник — память хаба (последние 200 ходов)." : store === "database" ? "Источник — база хаба." : ""} Аудио — только последние 50 ходов, пока они в памяти хаба.
          </p>
        </div>
      </div>
      <form className="filters" role="search" onSubmit={(e) => e.preventDefault()}>
        <label>
          Станция
          <select value={device} onChange={(e) => setFilter({ station: e.target.value })}>
            <option value="">все</option>
            {stations.map((s) => <option key={s.device_id} value={s.device_id}>{s.name || s.device_id}</option>)}
          </select>
        </label>
        <label>
          Маршрут
          <select value={route} onChange={(e) => setFilter({ route: e.target.value })}>
            <option value="">все</option>
            {ROUTES.map((r) => <option key={r} value={r}>{routeLabel(r)}</option>)}
            {route && !(ROUTES as readonly string[]).includes(route) && <option value={route}>{route}</option>}
          </select>
        </label>
        <label className="grow">
          Текст
          <input type="search" placeholder="в вопросе или ответе" value={search} onChange={(e) => setSearch(e.target.value)} />
        </label>
        {filtered && (
          <button type="button" className="button small" onClick={() => { setSearch(""); replaceRoute("#/turns"); }}>
            Сбросить
          </button>
        )}
      </form>
      {error && <ErrorBox error={error} onRetry={head.refresh} />}
      {loading && list.items.length === 0 && <Empty>Загружаю ходы…</Empty>}
      {!loading && !error && list.items.length === 0 && <Empty>{filtered ? "Под фильтр ничего не попало." : "Ходов пока не было."}</Empty>}
      <ol className="turn-list">
        {list.items.map((t) => <TurnRow key={t.id} t={t} fresh={fresh.has(t.id)} />)}
      </ol>
      {list.hasMore && (
        <div className="more">
          {moreHere && more.error && <ErrorBox error={more.error} />}
          <button type="button" className="button" onClick={loadMore} disabled={moreHere && more.isPending}>
            {moreHere && more.isPending ? "Загружаю…" : "Показать ещё"}
          </button>
        </div>
      )}
      {list.items.length > 0 && !list.hasMore && (
        <p className="muted small center">
          Это все ходы{filtered ? " под фильтр" : ""} · последний <RelTime at={list.items[list.items.length - 1]!.at} />
        </p>
      )}
    </div>
  );
}
