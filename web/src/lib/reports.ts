import type { ReportStatus, ReportView } from "../api/reports";
import type { SettingKey } from "../api/types";
import { plural } from "./format";
import type { IntegrationRow } from "./integrations";
import { integrationHref } from "./nav";

// The «Жалобы» page and the GitHub row of Integrations: words for statuses, sources and the summary.

export const STATUS_TEXT: Record<ReportStatus, string> = {
  draft: "ждёт проверки", sent: "отправлена", failed: "не отправилась", discarded: "отклонена",
};

export const STATUS_TONE: Record<ReportStatus, "warn" | "ok" | "bad" | "muted"> = {
  draft: "warn", sent: "ok", failed: "bad", discarded: "muted",
};

export function statusText(s: string): string {
  return STATUS_TEXT[s as ReportStatus] ?? s;
}

export function statusTone(s: string): "warn" | "ok" | "bad" | "muted" {
  return STATUS_TONE[s as ReportStatus] ?? "muted";
}

export function sourceText(s: string): string {
  return s === "voice" ? "голосом" : s === "ui" ? "из журнала" : s;
}

/** Reports that need an admin: drafts and failed deliveries. */
export function pending(list: ReportView[]): number {
  return list.filter((r) => r.editable).length;
}

/** «2 жалобы ждут · 1 не отправилась». */
export function reportsSummary(list: ReportView[]): string {
  if (!list.length) return "жалоб нет";
  const drafts = list.filter((r) => r.status === "draft").length;
  const failed = list.filter((r) => r.status === "failed").length;
  const parts = [`${list.length} ${plural(list.length, ["жалоба", "жалобы", "жалоб"])}`];
  if (drafts) parts.push(`${drafts} ${plural(drafts, ["ждёт", "ждут", "ждут"])} проверки`);
  if (failed) parts.push(`${failed} не ${plural(failed, ["отправилась", "отправились", "отправились"])}`);
  return parts.join(" · ");
}

const isSet = (keys: SettingKey[] | undefined, name: string) => Boolean(keys?.find((k) => k.name === name)?.set);
const valueOf = (keys: SettingKey[] | undefined, name: string) => {
  const k = keys?.find((x) => x.name === name);
  return k?.value || k?.default || "";
};

/** GitHub on the Integrations index: without a token complaints go nowhere. */
export function githubRow(keys: SettingKey[] | undefined): IntegrationRow {
  const row = { id: "github", href: integrationHref.github(), title: "GitHub", kind: "жалобы разработчикам" };
  if (!isSet(keys, "CHESHIRE_GITHUB_TOKEN")) return { ...row, status: "unset", summary: "нужен токен: без него жалобы не отправляются" };
  const review = valueOf(keys, "CHESHIRE_ISSUES_REVIEW") === "true";
  return { ...row, status: "ok", summary: `${valueOf(keys, "CHESHIRE_ISSUES_REPO")} · ${review ? "после проверки" : "сразу"}` };
}
