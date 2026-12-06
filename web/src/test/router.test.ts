import { describe, expect, it } from "vitest";
import { href, parseHash } from "../lib/router";

describe("router", () => {
  it("parses the path and the parameters", () => {
    const r = parseHash("#/turns/01JD?station=R10&q=%D1%87%D0%B0%D0%B9");
    expect(r.parts).toEqual(["turns", "01JD"]);
    expect(r.query.get("station")).toBe("R10");
    expect(r.query.get("q")).toBe("чай");
  });
  it("an empty hash is the home page", () => {
    expect(parseHash("").parts).toEqual([]);
    expect(parseHash("#/").parts).toEqual([]);
  });
  it("href skips empty parameters and escapes", () => {
    expect(href(["turns"], { station: "", route: "llm", q: undefined })).toBe("#/turns?route=llm");
    expect(href(["diag", "a/b"])).toBe("#/diag/a%2Fb");
    expect(parseHash(href(["diag", "a/b"])).parts).toEqual(["diag", "a/b"]);
  });
});
