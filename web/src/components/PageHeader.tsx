import { useEffect, type ReactNode } from "react";
import type { Crumb } from "../lib/nav";
import type { Status } from "../lib/integrations";
import { STATUS_LABEL, STATUS_TONE } from "../lib/integrations";
import { Chip } from "./common";

// The header of a section page: the path (breadcrumbs), the title, a line under it and actions on the right.
// It also sets the browser tab title: a nested page knows its own name, the section does not.

export function Breadcrumbs({ trail }: { trail: Crumb[] }) {
  if (trail.length === 0) return null;
  return (
    <nav className="crumbs" aria-label="Путь">
      <ol>
        {trail.map((c, i) => (
          <li key={i}>
            {c.href ? <a href={c.href}>{c.label}</a> : <span aria-current="page">{c.label}</span>}
          </li>
        ))}
      </ol>
    </nav>
  );
}

export function PageHeader({ trail = [], title, sub, actions, status }: {
  trail?: Crumb[]; title: string; sub?: ReactNode; actions?: ReactNode; status?: Status;
}) {
  useEffect(() => {
    document.title = `${title} · Cheshire`;
  }, [title]);
  return (
    <>
      <Breadcrumbs trail={trail} />
      <div className="page-heading">
        <div>
          <h1>
            {title}
            {status && <> <StatusChip status={status} /></>}
          </h1>
          {sub && <div className="muted small page-sub">{sub}</div>}
        </div>
        {actions && <div className="actions">{actions}</div>}
      </div>
    </>
  );
}

export function StatusChip({ status, title }: { status: Status; title?: string }) {
  return <Chip tone={STATUS_TONE[status]} title={title}>{STATUS_LABEL[status]}</Chip>;
}

export interface NavItem {
  key: string;
  href: string;
  title: string;
  kind?: string;
  summary?: ReactNode;
  status?: Status;
  detail?: string;
  /** To the right of the state: a counter and the like. */
  extra?: ReactNode;
}

/** A section index: link rows to the nested pages. */
export function NavList({ items, label }: { items: NavItem[]; label: string }) {
  return (
    <ul className="nav-list" aria-label={label}>
      {items.map((it) => (
        <li key={it.key}>
          <a className="nav-row" href={it.href}>
            <span className="nav-main">
              <span className="nav-title">
                <strong>{it.title}</strong>
                {it.kind && <span className="muted small">{it.kind}</span>}
              </span>
              {it.summary && <span className="nav-summary small">{it.summary}</span>}
            </span>
            {it.extra}
            {it.status && <StatusChip status={it.status} title={it.detail} />}
            <span className="nav-chevron" aria-hidden="true">›</span>
          </a>
        </li>
      ))}
    </ul>
  );
}
