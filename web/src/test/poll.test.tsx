// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { pollHarness } from "./pollHarness";

// Polling behaviour that survives a change of implementation (usePoll on its own timers →
// TanStack Query): a hidden tab means no polling of the hub; on return, a request at once; a key
// change cancels the previous request; refresh makes a new request; a one-off query is not repeated.

let hidden = false;
beforeEach(() => {
  hidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => hidden });
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (hidden ? "hidden" : "visible") });
  vi.useFakeTimers();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function setHidden(h: boolean) {
  hidden = h;
  // As in a browser: an event on document bubbles up to window (where focusManager listens to it).
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}

/** A loader that counts calls and answers with the call number. */
function counter() {
  const signals: AbortSignal[] = [];
  const load = vi.fn(async (signal: AbortSignal) => {
    signals.push(signal);
    return signals.length;
  });
  return { load, signals };
}

// An answer arrives within a few timer turns (TanStack Query notifies through
// setTimeout): 10 ms of fake time is plenty.
const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(10); });

describe("polling", () => {
  it("on schedule while the tab is visible; hidden means silence; on return, at once", async () => {
    const { load } = counter();
    const { result } = renderHook(() => pollHarness.use(["a"], load, 5000), { wrapper: pollHarness.wrapper() });
    await flush();
    expect(load).toHaveBeenCalledTimes(1);
    expect(result.current.data).toBe(1);
    expect(result.current.at).toBeTypeOf("number");
    await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
    expect(load).toHaveBeenCalledTimes(2);
    act(() => setHidden(true));
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(load).toHaveBeenCalledTimes(2);
    act(() => setHidden(false));
    await flush();
    expect(load).toHaveBeenCalledTimes(3);
    expect(result.current.data).toBe(3);
  });

  it("opened with a hidden tab: the first request when it is shown", async () => {
    hidden = true;
    const { load } = counter();
    renderHook(() => pollHarness.use(["b"], load, 5000), { wrapper: pollHarness.wrapper() });
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(load).toHaveBeenCalledTimes(0);
    act(() => setHidden(false));
    await flush();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("a one-off query is repeated neither by time nor on returning to the tab", async () => {
    const { load } = counter();
    renderHook(() => pollHarness.use(["c"], load, 0), { wrapper: pollHarness.wrapper() });
    await flush();
    act(() => setHidden(true));
    act(() => setHidden(false));
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("a key change cancels the previous request and drops its data", async () => {
    const signals: AbortSignal[] = [];
    const load = vi.fn((signal: AbortSignal) => {
      signals.push(signal);
      return new Promise<string>((resolve) => { if (signals.length > 1) resolve("второй"); });
    });
    const { result, rerender } = renderHook(({ k }) => pollHarness.use([k], load, 0), {
      wrapper: pollHarness.wrapper(), initialProps: { k: "x" },
    });
    await flush();
    expect(result.current.loading).toBe(true);
    rerender({ k: "y" });
    await flush();
    expect(signals[0]!.aborted).toBe(true);
    expect(result.current.data).toBe("второй");
    expect(result.current.loading).toBe(false);
  });

  it("refresh is a new request; an error stays with the previous data, a success clears it", async () => {
    let fail = false;
    let n = 0;
    const load = vi.fn(async () => {
      n++;
      if (fail) throw new Error("хаб недоступен");
      return n;
    });
    const { result } = renderHook(() => pollHarness.use(["d"], load, 0), { wrapper: pollHarness.wrapper() });
    await flush();
    expect(result.current.data).toBe(1);
    fail = true;
    act(() => result.current.refresh());
    await flush();
    expect(load).toHaveBeenCalledTimes(2);
    expect(result.current.error?.message).toBe("хаб недоступен");
    expect(result.current.data).toBe(1);
    fail = false;
    act(() => result.current.refresh());
    await flush();
    expect(result.current.error).toBeFalsy();
    expect(result.current.data).toBe(3);
  });
});
