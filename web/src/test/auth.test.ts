import { describe, expect, it } from "vitest";
import { ApiError, Client, oidcLoginURL, type Transport } from "../api/client";
import { needsLogin, providerOnly } from "../auth";
import type { Me } from "../api/types";

const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });

describe("login", () => {
  const me = (m: Partial<Me>): Me => ({ user: "", auth: "required", oidc: false, setup: false, password_login: true, password: false, ...m });
  it("the login page only when login is required and there is no user", () => {
    expect(needsLogin(undefined)).toBe(false);
    expect(needsLogin(me({}))).toBe(true);
    expect(needsLogin(me({ user: "admin" }))).toBe(false);
    expect(needsLogin(me({ auth: "off" }))).toBe(false);
  });
  it("with OIDC and no break-glass password, only the provider button", () => {
    expect(providerOnly(undefined)).toBe(false);
    expect(providerOnly(me({}))).toBe(false);
    expect(providerOnly(me({ oidc: true, password_login: false }))).toBe(true);
    expect(providerOnly(me({ oidc: true, password_login: true }))).toBe(false);
  });
  it("OIDC login returns to the same place", () => {
    expect(oidcLoginURL("/#/people")).toBe("/auth/oidc/login?next=%2F%23%2Fpeople");
  });
  it("a 401 from /ui/api calls onUnauthorized, from /ui/api/auth it does not", async () => {
    const t: Transport = async () => json({ error: "нужно войти" }, 401);
    const c = new Client(t);
    let n = 0;
    c.onUnauthorized = () => n++;
    await expect(c.overview()).rejects.toBeInstanceOf(ApiError);
    expect(n).toBe(1);
    await expect(c.login({ username: "a", password: "b" })).rejects.toThrow("нужно войти");
    expect(n).toBe(1);
  });
  it("admin paths per the contract", async () => {
    const calls: string[] = [];
    const c = new Client(async (url, init) => {
      calls.push(`${init.method ?? "GET"} ${url}`);
      return json({ ok: true, token: "x" });
    });
    await c.settings();
    await c.settingsSave({ values: { WEATHER_CITY: "Springfield" } });
    await c.adminStations();
    await c.stationSave({ device_id: "STATION-1", name: "Кухня", room: "kitchen" });
    await c.stationOrder({ device_ids: ["B", "A"] });
    await c.stationPair({ device_id: "STATION-2", code: "123456", name: "Кабинет", room: "study" });
    await c.stationRevoke({ device_id: "STATION-1" });
    await c.stationRotate({ device_id: "STATION-2" });
    await c.users();
    await c.userSave({ username: "glasha", display_name: "", role: "member", person_id: "", disabled: false, password: "" });
    await c.tokenCreate({ name: "ha", days: 0 });
    await c.restart();
    expect(calls).toEqual([
      "GET /ui/api/settings", "POST /ui/api/settings/save", "GET /ui/api/admin/stations", "POST /ui/api/admin/stations/save",
      "POST /ui/api/admin/stations/order", "POST /ui/api/admin/stations/pair", "POST /ui/api/admin/stations/revoke",
      "POST /ui/api/admin/stations/rotate", "GET /ui/api/users", "POST /ui/api/users/save", "POST /ui/api/auth/tokens/create",
      "POST /ui/api/admin/restart",
    ]);
  });
});
