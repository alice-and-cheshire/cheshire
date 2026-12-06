import { useEffect, useEffectEvent, useId, useRef, useState } from "react";
import { api } from "../api/client";
import type { Station } from "../api/types";
import { useAction, useToast } from "./toast";

// The station's controls. Their state is local and lives as long as
// the component: the overview poll every 5 s changes only the props and does not recreate
// the form, so typed text and the slider position are not lost.

const CONFIRM_TIMEOUT_MS = 15_000;
const KEY_DEBOUNCE_MS = 350;

/**
 * The volume slider. While it is being dragged, or until the hub confirms the value sent,
 * it shows its own value rather than the one from the overview: otherwise it would jump
 * back on every poll.
 */
export function VolumeControl({ station, onSent }: { station: Station; onSent?: () => void }) {
  const id = useId();
  const toast = useToast();
  const server = station.volume;
  const [local, setLocal] = useState<number | null>(null);
  const dragging = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  const timers = useRef<{ key?: ReturnType<typeof setTimeout>; confirm?: ReturnType<typeof setTimeout> }>({});
  const disabled = !station.online;

  // The hub reported what was sent: the local value is no longer needed.
  useEffect(() => {
    if (local !== null && !dragging.current && server === local) setLocal(null);
  }, [server, local]);

  const send = (level: number) => {
    clearTimeout(timers.current.confirm);
    timers.current.confirm = setTimeout(() => setLocal(null), CONFIRM_TIMEOUT_MS);
    api.volume({ device_id: station.device_id, level }).then(
      () => onSent?.(),
      (e: Error) => {
        setLocal(null);
        toast(`Громкость: ${e.message}`, "error");
      },
    );
  };

  // The change handler lives as long as the slider, and send is fresh on every render.
  const sendLatest = useEffectEvent(send);

  // The native change fires when the slider is released (mouse, finger) and on every
  // arrow key press: key presses are coalesced, a release is sent at once.
  useEffect(() => {
    const el = input.current;
    if (!el) return;
    const onChange = () => {
      const pointer = dragging.current;
      dragging.current = false;
      const v = Number(el.value);
      clearTimeout(timers.current.key);
      if (pointer) sendLatest(v);
      else timers.current.key = setTimeout(() => sendLatest(v), KEY_DEBOUNCE_MS);
    };
    el.addEventListener("change", onChange);
    return () => el.removeEventListener("change", onChange);
  }, []);

  useEffect(() => () => {
    clearTimeout(timers.current.key);
    clearTimeout(timers.current.confirm);
  }, []);

  const shown = local ?? server;
  const unknown = shown === undefined;
  return (
    <div className={`volume${unknown ? " unknown" : ""}`}>
      <label htmlFor={id}>Громкость</label>
      <input
        ref={input}
        id={id}
        type="range"
        min={0}
        max={100}
        step={1}
        value={shown ?? 50}
        disabled={disabled}
        aria-valuetext={unknown ? "неизвестна" : `${shown}`}
        onPointerDown={() => { dragging.current = true; }}
        onChange={(e) => setLocal(Number(e.currentTarget.value))}
      />
      <output htmlFor={id} className={local !== null && local !== server ? "pending" : ""} title={local !== null && local !== server ? "ждём подтверждения станции" : undefined}>
        {unknown ? "?" : shown}
      </output>
    </div>
  );
}

/** The text form for the Midi's display (clock). */
export function DisplayForm({ station, compact }: { station: Station; compact?: boolean }) {
  const [text, setText] = useState("");
  const [seconds, setSeconds] = useState(15);
  const [scroll, setScroll] = useState(false);
  const [run, busy] = useAction();
  const id = useId();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const t = text.trim();
    if (!t) return;
    await run(
      () => api.display({ device_id: station.device_id, text: t, scroll, duration_ms: Math.round(seconds * 1000) }),
      `«${t}» на дисплее: ${station.name ?? station.device_id}`,
    );
  };
  return (
    <form className={`display-form${compact ? " compact" : ""}`} onSubmit={submit}>
      <label htmlFor={`${id}-t`}>Текст на дисплее</label>
      <input id={`${id}-t`} type="text" maxLength={120} placeholder="Например: 4°" value={text} onChange={(e) => setText(e.target.value)} required />
      <div className="row">
        <label className="inline">
          Секунды
          <input type="number" min={1} max={120} value={seconds} onChange={(e) => setSeconds(Math.min(120, Math.max(1, Number(e.target.value) || 1)))} />
        </label>
        <label className="inline check">
          <input type="checkbox" checked={scroll} onChange={(e) => setScroll(e.target.checked)} />
          бегущая строка
        </label>
        <button className="button" type="submit" disabled={busy || !station.online || !text.trim()}>
          Показать
        </button>
      </div>
    </form>
  );
}
