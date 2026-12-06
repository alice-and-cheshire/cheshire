import { useEffect, useState } from "react";

// Routes live in the hash (#/turns?route=llm): the hub serves index.html at
// any path anyway, but the hash does not clash with its own pages (/spotify,
// /debug, /display) and works without server configuration.

export interface Route {
  /** Path segments: "#/turns/01JD" → ["turns", "01JD"]. */
  parts: string[];
  query: URLSearchParams;
}

export function parseHash(hash: string): Route {
  const h = hash.replace(/^#/, "");
  const [path = "", qs = ""] = h.split("?", 2);
  const parts = path.split("/").filter(Boolean).map((p) => {
    try {
      return decodeURIComponent(p);
    } catch {
      return p;
    }
  });
  return { parts, query: new URLSearchParams(qs) };
}

/** A link to a route; empty parameters are not written. */
export function href(parts: string[], query: Record<string, string | undefined> = {}): string {
  const path = parts.map(encodeURIComponent).join("/");
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) if (v) sp.set(k, v);
  const qs = sp.toString();
  return `#/${path}${qs ? `?${qs}` : ""}`;
}

/** Navigation without a new history entry, for filters that change while typing. */
/** Navigation to an address with a new history entry (Back returns here). */
export function navigate(target: string) {
  location.hash = target;
}

export function replaceRoute(target: string) {
  if (location.hash === target) return;
  history.replaceState(null, "", target);
  window.dispatchEvent(new HashChangeEvent("hashchange"));
}

export function useRoute(): Route {
  const [route, setRoute] = useState(() => parseHash(location.hash));
  useEffect(() => {
    const on = () => setRoute(parseHash(location.hash));
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  return route;
}
