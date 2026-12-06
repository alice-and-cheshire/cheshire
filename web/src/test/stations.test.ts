import { describe, expect, it } from "vitest";
import { adminMock } from "../api/mock_admin";
import type { AdminStations } from "../api/types";

const list = () => adminMock("GET", "/ui/api/admin/stations", {})![0] as AdminStations;

describe("station registry in the mock hub", () => {
  it("pairing: a wrong code is 400, the right one puts the station in the registry with a token and the request is gone", () => {
    const before = list();
    expect(before.pending.map((p) => p.device_id)).toEqual(["R00000000TEST2", "R00000000TEST3", "R00000000TEST1"]);
    expect(adminMock("POST", "/ui/api/admin/stations/pair", { device_id: "R00000000TEST3", code: "000000" })![1]).toBe(400);
    expect(adminMock("POST", "/ui/api/admin/stations/pair", { device_id: "NOPE", code: "123456" })![1]).toBe(404);
    expect(adminMock("POST", "/ui/api/admin/stations/pair", { device_id: "R00000000TEST3", code: "123456", name: "Кухня", room: "kitchen" })![1]).toBe(200);
    const after = list();
    expect(after.pending.map((p) => p.device_id)).toEqual(["R00000000TEST2", "R00000000TEST1"]);
    expect(after.stations.find((s) => s.device_id === "R00000000TEST3")).toEqual({ device_id: "R00000000TEST3", name: "Кухня", room: "kitchen", token: true });
  });
  it("revoke and new token: a new token is always shown to the admin", () => {
    adminMock("POST", "/ui/api/admin/stations/revoke", { device_id: "R00000000TEST1" });
    expect(list().stations.find((s) => s.device_id === "R00000000TEST1")?.token).toBe(false);
    const shown = adminMock("POST", "/ui/api/admin/stations/rotate", { device_id: "R00000000TEST2" })![0] as { token?: string };
    expect(shown.token).toBeTruthy();
  });
});
