import { useState, type ReactNode } from "react";
import { fmtAbs, fmtRel } from "../lib/format";
import { useNow } from "../lib/hooks";
import type { Level } from "../lib/health";

/** Relative time, with the absolute one (Berlin) in the tooltip. */
export function RelTime({ at, prefix }: { at?: string | null; prefix?: string }) {
  const now = useNow(1000);
  if (!at) return <span className="muted">—</span>;
  return (
    <time dateTime={at} title={`${fmtAbs(at)} (Берлин)`}>
      {prefix ? `${prefix} ` : ""}
      {fmtRel(at, now)}
    </time>
  );
}

export function Chip({ children, tone, title }: { children: ReactNode; tone?: Level | "info" | "muted" | "accent"; title?: string }) {
  return (
    <span className={`chip${tone ? ` tone-${tone}` : ""}`} title={title}>
      {children}
    </span>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}

export function ErrorBox({ error, onRetry }: { error: Error; onRetry?: () => void }) {
  return (
    <div className="error-box" role="alert">
      <span>{error.message}</span>
      {onRetry && (
        <button type="button" className="button small" onClick={onRetry}>
          Повторить
        </button>
      )}
    </div>
  );
}

export function Card({ title, extra, children, className }: { title?: ReactNode; extra?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`card${className ? ` ${className}` : ""}`}>
      {(title || extra) && (
        <div className="card-heading">
          {title && <h2>{title}</h2>}
          {extra}
        </div>
      )}
      {children}
    </section>
  );
}

/** A copy button: the clipboard API exists only in a secure context, otherwise select the text. */
export function CopyButton({ text, label = "Копировать" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      const ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    setDone(true);
    setTimeout(() => setDone(false), 1500);
  };
  return (
    <button type="button" className="button small" onClick={copy} aria-live="polite">
      {done ? "Скопировано" : label}
    </button>
  );
}

/** A "label: value" row for property lists. */
export function Prop({ label, children, level, title }: { label: string; children: ReactNode; level?: Level; title?: string }) {
  return (
    <div className={`prop${level && level !== "ok" && level !== "none" ? ` lvl-${level}` : ""}`} title={title}>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}
