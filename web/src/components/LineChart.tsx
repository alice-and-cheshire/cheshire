import { useEffect, useMemo, useRef, useState } from "react";
import { fmtAbs, fmtHM, fmtNum } from "../lib/format";
import { downsample, niceTicks, timeTicks, type Agg, type Value } from "../lib/series";

// A light SVG time series chart: one Y axis, up to three series (the colours are
// the first three slots of the categorical palette, distinguishable with colour blindness too),
// a crosshair with a tooltip by mouse, finger and arrow keys.

export interface ChartSeries {
  label: string;
  values: Value[];
  /** Palette slot 1..3: tied to the meaning of the series, not to its order. */
  slot: 1 | 2 | 3;
  agg?: Agg;
}

interface Props {
  title: string;
  times: number[];
  series: ChartSeries[];
  from: number;
  to: number;
  fmt?: (v: number) => string;
  /** The lower bound of the axis: 0 for rates and percentages. */
  yMin?: number;
  yMax?: number;
  /** The threshold above which (or below, with warnBelow) a value is bad: a dashed line. */
  warn?: number;
  height?: number;
}

const M = { l: 44, r: 10, t: 8, b: 22 };

function nearest(times: number[], t: number): number {
  let lo = 0;
  let hi = times.length - 1;
  while (hi - lo > 1) {
    const mid = (lo + hi) >> 1;
    if (times[mid]! < t) lo = mid;
    else hi = mid;
  }
  return Math.abs(times[lo]! - t) <= Math.abs(times[hi]! - t) ? lo : hi;
}

function path(times: number[], values: Value[], x: (t: number) => number, y: (v: number) => number): string {
  let d = "";
  let pen = false;
  for (let i = 0; i < times.length; i++) {
    const v = values[i];
    if (v === null || v === undefined) {
      pen = false;
      continue;
    }
    d += `${pen ? "L" : "M"}${x(times[i]!).toFixed(1)},${y(v).toFixed(1)}`;
    pen = true;
  }
  return d;
}

function lastValue(values: Value[]): number | null {
  for (let i = values.length - 1; i >= 0; i--) if (values[i] !== null && values[i] !== undefined) return values[i]!;
  return null;
}

export function LineChart({ title, times, series, from, to, fmt = (v) => fmtNum(v, 1), yMin, yMax, warn, height = 150 }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(320);
  const [hover, setHover] = useState<number | null>(null);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width;
      if (w && Math.abs(w - width) > 1) setWidth(Math.floor(w));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [width]);

  const data = useMemo(
    () => downsample(times, series.map((s) => s.values), Math.max(60, Math.floor((width - M.l - M.r) / 2)), series.map((s) => s.agg ?? "avg")),
    [times, series, width],
  );

  const all = data.series.flat().filter((v): v is number => v !== null);
  const hasData = all.length > 0;
  let lo = Math.min(...all, ...(warn !== undefined ? [warn] : []));
  let hi = Math.max(...all, ...(warn !== undefined ? [warn] : []));
  if (yMin !== undefined) lo = Math.min(yMin, lo);
  if (yMax !== undefined) hi = Math.max(yMax, hi);
  // A flat zero (no xruns) gives an axis of 0..1, not one symmetric around zero.
  if (hasData && lo === hi && yMin !== undefined && lo === yMin) hi = lo + 1;
  const ticks = hasData ? niceTicks(lo, hi, 3) : [];
  const y0 = ticks[0] ?? 0;
  const y1 = ticks[ticks.length - 1] ?? 1;
  const iw = Math.max(10, width - M.l - M.r);
  const ih = height - M.t - M.b;
  const x = (t: number) => M.l + ((t - from) / (to - from || 1)) * iw;
  const y = (v: number) => M.t + ih - ((v - y0) / (y1 - y0 || 1)) * ih;
  const tticks = timeTicks(from, to, Math.max(2, Math.floor(iw / 70)));

  const idx = hover !== null && hover < data.times.length ? hover : null;
  const onMove = (e: React.PointerEvent<SVGRectElement>) => {
    if (!data.times.length) return;
    const r = e.currentTarget.getBoundingClientRect();
    const t = from + ((e.clientX - r.left) / r.width) * (to - from);
    setHover(nearest(data.times, t));
  };
  const onKey = (e: React.KeyboardEvent) => {
    if (!data.times.length) return;
    const n = data.times.length;
    if (e.key === "ArrowLeft") setHover((h) => Math.max(0, (h ?? n) - 1));
    else if (e.key === "ArrowRight") setHover((h) => Math.min(n - 1, (h ?? n - 2) + 1));
    else if (e.key === "Escape") setHover(null);
    else return;
    e.preventDefault();
  };

  const summary = hasData
    ? `${title}: ${series.map((s) => `${s.label} сейчас ${fmtVal(lastValue(s.values), fmt)}`).join(", ")}; диапазон ${fmt(Math.min(...all))} … ${fmt(Math.max(...all))}`
    : `${title}: нет данных`;

  return (
    <figure className="chart">
      <figcaption>
        <span className="chart-title">{title}</span>
        <span className="legend">
          {series.map((s) => (
            <span key={s.label} className="legend-item">
              {series.length > 1 && <span className={`swatch s${s.slot}`} aria-hidden="true" />}
              {series.length > 1 && <span className="legend-label">{s.label}</span>}
              <span className="legend-value">{fmtVal(lastValue(s.values), fmt)}</span>
            </span>
          ))}
        </span>
      </figcaption>
      <div className="chart-box" ref={box} tabIndex={hasData ? 0 : -1} onKeyDown={onKey} onBlur={() => setHover(null)} role="img" aria-label={summary}>
        {!hasData ? (
          <div className="chart-empty" style={{ height }}>нет данных за период</div>
        ) : (
          <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden="true">
            {ticks.map((v) => (
              <g key={v}>
                <line className="grid" x1={M.l} x2={M.l + iw} y1={y(v)} y2={y(v)} />
                <text className="axis" x={M.l - 6} y={y(v)} dy="0.32em" textAnchor="end">{fmt(v)}</text>
              </g>
            ))}
            {tticks.map((t) => (
              <text key={t} className="axis" x={x(t)} y={height - 6} textAnchor="middle">{fmtHM(t)}</text>
            ))}
            {warn !== undefined && warn >= y0 && warn <= y1 && <line className="warn-line" x1={M.l} x2={M.l + iw} y1={y(warn)} y2={y(warn)} />}
            {series.map((s, si) => (
              <path key={s.label} className={`line s${s.slot}`} d={path(data.times, data.series[si]!, x, y)} />
            ))}
            {idx !== null && (
              <g>
                <line className="crosshair" x1={x(data.times[idx]!)} x2={x(data.times[idx]!)} y1={M.t} y2={M.t + ih} />
                {series.map((s, si) => {
                  const v = data.series[si]![idx];
                  return v === null || v === undefined ? null : <circle key={s.label} className={`dot s${s.slot}`} cx={x(data.times[idx]!)} cy={y(v)} r={4} />;
                })}
              </g>
            )}
            <rect className="hit" x={M.l} y={0} width={iw} height={height} onPointerMove={onMove} onPointerDown={onMove} onPointerLeave={() => setHover(null)} />
          </svg>
        )}
        {idx !== null && hasData && (
          <div className="chart-tip" style={{ left: Math.min(Math.max(x(data.times[idx]!), 70), width - 70) }}>
            <div className="tip-time">{fmtAbs(data.times[idx]!)}</div>
            {series.map((s, si) => (
              <div key={s.label} className="tip-row">
                {series.length > 1 && <span className={`swatch s${s.slot}`} aria-hidden="true" />}
                {series.length > 1 && <span>{s.label}</span>}
                <strong>{fmtVal(data.series[si]![idx] ?? null, fmt)}</strong>
              </div>
            ))}
          </div>
        )}
      </div>
    </figure>
  );
}

function fmtVal(v: number | null, fmt: (v: number) => string): string {
  return v === null ? "—" : fmt(v);
}
