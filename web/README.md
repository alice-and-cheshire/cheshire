# web: the Cheshire hub UI

React 19 + TypeScript, built with Vite. The built UI lives in `../internal/hub/ui/dist` and **is
committed**: the hub embeds it with `//go:embed`, and the hub's Docker build must not need node.
Changed something in `web/`? Rebuild and commit `dist` in the same commit.

The contract with the server is [docs/ui-api.md](../docs/ui-api.md); the types in
`src/api/types.ts` mirror it one to one.

Since 2026-12-06 the overview, telemetry, history and log types are generated from the Go
structs that encode them (`internal/hub/uiapi`, tygo): `make ui-types` writes
`src/api/gen/uiapi.ts`, `types.ts` re-exports it, and CI fails when the committed file is stale.
The rest of `types.ts` is still written by hand.

## Commands

```bash
cd web
npm ci                       # dependencies strictly from package-lock.json
VITE_MOCK=1 npm run dev      # dev server with a mock hub from the fixtures: http://localhost:5173
CHESHIRE_HUB_URL=https://hub.example.lan npm run dev   # /ui/api and /metrics go to a live hub (read-only)
npm run check                # tsc --noEmit
npm run lint                 # ESLint: eslint-plugin-react-hooks, recommended set (Babel parses: TS 7 has no JS API)
npm test                     # vitest: formatting, the API client, page merging, charts
npm run build                # -> ../internal/hub/ui/dist (the directory is cleaned)
```

The live hub's address is `CHESHIRE_HUB_URL` (without it the proxy points at
`http://hub.example.lan:9090`). The dev server **does not pass POST** to a live hub (403 with a
hint): a «Стоп» or «Сказать» button pressed during development must not sound at home.

## Mock mode

`VITE_MOCK=1` replaces the client's transport with `src/api/mock.ts`: answers per the contract
from `src/fixtures/` (three stations: a Midi «Спальня» with a clock and a light sensor, a Mini
«Кабинет» with bad Wi-Fi and a failing model, a Mini «Ванная» offline; turns with tools and
errors; logs), the fixture times shifted to "now", and a synthetic history
(`src/fixtures/history.ts`, a point every 30 s, up to 24 h).

POSTs change the state in memory: volume applies after 0.6 s, «Слушать» plays a turn (listening →
thinking → speaking) and adds it to the conversations, «Обновить» goes offered → downloading → the
new firmware, «Сказать» speaks on the chosen stations. A request without
`Content-Type: application/json` gets 415, like the real hub.

The "hub not answering" banner is checked from the browser console:
`localStorage.mockOffline = "1"` (and `delete localStorage.mockOffline` to bring it back). The mock
returns no turn audio, so the "recording evicted" branch is visible.

The mock and the fixtures do not go into the production build: the condition on
`import.meta.env.VITE_MOCK` is evaluated at build time.

## Structure

- `src/api/`: the contract types, the client (`Client` with a replaceable transport, a 10 s
  timeout, `ApiError.offline`), the mock.
- Requests go through TanStack Query (`src/lib/query.tsx`): `usePoll(key, load, intervalMs)`
  in `src/lib/hooks.ts` is a `useQuery` that pauses while the tab is hidden; the MCP registry
  writes POST results into the cache; the turns list polls its first page and merges it with the
  loaded tail (`src/lib/turns.ts`). One `Client` (`src/api/client.ts`) serves every section of
  `/ui/api` (MCP and providers build on it). Component tests run in jsdom
  (`*.test.tsx`, `@testing-library/react`).
- `src/lib/`: logic without React (covered by tests): `format` (Russian locale, Berlin time),
  `health` (highlight thresholds), `series` (series, counter rates, decimation, axis ticks),
  `turns` (merging the first page with the loaded ones), `waterfall`, `router` (hash routes),
  `hooks` (polling that pauses on a hidden tab, a shared one-second ticker).
- `src/pages/`: «Станции» (`#/`), «Разговоры» (`#/turns?station=&route=&q=`, a turn is
  `#/turns/<id>`), «Диагностика» (`#/diag/<device_id>?m=60`), «Логи»
  (`#/logs?station=&level=ERROR`).
- `src/components/`: the station card, the volume slider and the display form (their local state
  survives polling), the hub/Spotify/announcement cards, the SVG chart.

Routes are in the hash: the hub's pages `/spotify/`, `/debug/`, `/display/`, `/metrics` live next
to it without conflicts, and the server only has to serve `index.html` at `/`. Assets are
`/assets/<name>-<hash>.js|css` and can be cached forever.

Dependency versions are pinned exactly; to update, edit `package.json`, run `npm install`, and
commit together with `package-lock.json`.
