import { describe, expect, it } from "vitest";
import { Client } from "../api/client";
import { childModeLabel, fallbackLabel, noiseLabel, routeLabel, traitsLabel, weekdaysLabel } from "../lib/labels";

describe("labels of new fields", () => {
  it("alarm repeat days", () => {
    expect(weekdaysLabel([1, 2, 3, 4, 5])).toBe("пн–пт");
    expect(weekdaysLabel([7, 6])).toBe("сб, вс");
    expect(weekdaysLabel([1, 2, 3, 4, 5, 6, 7])).toBe("каждый день");
    expect(weekdaysLabel(undefined)).toBe("");
  });
  it("hub routes, noise and the synthesis fallback", () => {
    expect(routeLabel("alarm_snooze")).toBe("звонок: отложить");
    expect(routeLabel("voice_enroll")).toBe("запись голоса");
    expect(noiseLabel("pink")).toBe("розовый шум");
    expect(fallbackLabel("earcon")).toBe("только звук ошибки");
    expect(routeLabel("нечто новое")).toBe("нечто новое");
  });
});

describe("client: new actions", () => {
  it("POSTs go as JSON to the paths from ui-api.md", async () => {
    const calls: [string, string][] = [];
    const c = new Client(async (input, init) => {
      calls.push([input, String(init.body)]);
      return new Response('{"ok":true}', { status: 200 });
    });
    await c.alarm({ device_id: "A", action: "snooze", minutes: 10 });
    await c.dnd({ device_id: "A", on: true });
    await c.voiceEnroll({ device_id: "A", name: "Глаша" });
    await c.voiceDelete({ id: "p1" });
    await c.noise({ device_id: "A", color: "" });
    await c.sleep({ device_id: "A", minutes: 30 });
    expect(calls.map((x) => x[0])).toEqual([
      "/ui/api/alarm", "/ui/api/dnd", "/ui/api/voices/enroll", "/ui/api/voices/delete", "/ui/api/noise", "/ui/api/sleep",
    ]);
    expect(JSON.parse(calls[0]![1])).toEqual({ device_id: "A", action: "snooze", minutes: 10 });
  });
});

describe("traitsLabel / childModeLabel", () => {
  it("names age and gender", () => {
    expect(traitsLabel({ child: true, female: true })).toBe("ребёнок, девочка");
    expect(traitsLabel({ child: false, female: false, adult_confident: true })).toBe("взрослый, мужчина");
    expect(traitsLabel({ female: true })).toBe("скорее взрослый, женщина");
    expect(traitsLabel(undefined)).toBe("");
  });
  it("the reason for child mode", () => {
    expect(childModeLabel("profile")).toBe("по флагу профиля");
    expect(childModeLabel("новое")).toBe("новое");
  });
});
