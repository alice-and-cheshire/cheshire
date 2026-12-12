import { useState } from "react";
import { ApiError } from "../api/client";
import { reportsApi, type ReportView } from "../api/reports";
import { Card, Chip, Empty, ErrorBox, Prop, RelTime } from "../components/common";
import { ConfirmButton } from "../components/ConfirmButton";
import { PageHeader } from "../components/PageHeader";
import { useAction, useToast } from "../components/toast";
import { fmtAbs } from "../lib/format";
import { usePoll } from "../lib/hooks";
import { integrationHref } from "../lib/nav";
import { pending, reportsSummary, sourceText, statusText, statusTone } from "../lib/reports";
import { href } from "../lib/router";

// «Жалобы» (admin, docs/ui-api.md "Problem reports"): what people complained about by voice and what an
// admin reported from a turn page, as GitHub issues. By default they go out at once; a draft (review on)
// or a failed delivery can be edited and sent from here.

const REPORTS_INTERVAL_MS = 15_000;

export function ReportsPage({ parts }: { parts: string[] }) {
  const id = parts[1];
  return id ? <ReportPage key={id} id={id} /> : <ReportsIndex />;
}

function ReportsIndex() {
  const poll = usePoll(["reports"], (s) => reportsApi.list(s), REPORTS_INTERVAL_MS);
  const v = poll.data;
  return (
    <div className="page">
      <PageHeader title="Жалобы"
        sub={v && <>{reportsSummary(v.reports)} · задачи уходят в <code>{v.repo}</code>{v.review ? " после проверки" : " сразу"}</>} />
      {v && !v.configured && (
        <div className="banner" role="status">
          <span>Отправка жалоб не настроена: колонка отвечает «Отправка жалоб не настроена». Нужен токен GitHub.</span>
          <a className="button small" href={integrationHref.github()}>Настроить</a>
        </div>
      )}
      {poll.error && !v && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      {!v && !poll.error && <Empty>Загружаю жалобы…</Empty>}
      {v && (
        <Card title="Все жалобы" extra={pending(v.reports) > 0 && <Chip tone="warn">{pending(v.reports)} ждут</Chip>}>
          {v.reports.length === 0 ? (
            <p className="muted small">
              Жалоб пока нет. Их пишут голосом («Алиса, запиши жалобу: …», «пожалуйся разработчикам, что …») или кнопкой
              «Сообщить о проблеме» на странице хода в «Разговорах».
            </p>
          ) : (
            <div className="scroll-x">
              <table className="table compact">
                <thead><tr><th>Когда</th><th>Задача</th><th>Станция</th><th>Как</th><th>Статус</th></tr></thead>
                <tbody>
                  {v.reports.map((r) => (
                    <tr key={r.id}>
                      <td className="small"><RelTime at={r.created_at} /></td>
                      <td><a href={href(["reports", r.id])}>{r.title || "без заголовка"}</a></td>
                      <td className="small">{r.station || <span className="muted">—</span>}</td>
                      <td className="small">{sourceText(r.source)}</td>
                      <td>
                        <Chip tone={statusTone(r.status)} title={r.error}>{statusText(r.status)}</Chip>
                        {r.issue_url && <> <a className="small" href={r.issue_url} target="_blank" rel="noreferrer">задача ↗</a></>}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      )}
    </div>
  );
}

function ReportPage({ id }: { id: string }) {
  const poll = usePoll(["report", id], (s) => reportsApi.get(id, s), 0);
  const [report, setReport] = useState<ReportView>();
  const r = report ?? poll.data;
  const back = <a className="back" href={href(["reports"])}>← Жалобы</a>;
  if (!r) {
    const notFound = poll.error instanceof ApiError && poll.error.status === 404;
    return (
      <div className="page">
        {back}
        {poll.loading && <Empty>Загружаю жалобу…</Empty>}
        {notFound && <Empty>Жалобы {id} нет — возможно, её удалили.</Empty>}
        {poll.error && !notFound && <ErrorBox error={poll.error} onRetry={poll.refresh} />}
      </div>
    );
  }
  return (
    <div className="page">
      {back}
      <PageHeader title={r.title || "Жалоба"}
        sub={<>{fmtAbs(r.created_at)} · {sourceText(r.source)}{r.station && <> · {r.station}</>}</>} />
      <div className="page-grid">
        <Card title="Состояние">
          <dl className="props">
            <Prop label="Статус" level={r.status === "failed" ? "bad" : undefined}>
              <Chip tone={statusTone(r.status)}>{statusText(r.status)}</Chip>
              {r.error && <div className="error-text small">{r.error}</div>}
            </Prop>
            <Prop label="Задача">
              {r.issue_url ? <a href={r.issue_url} target="_blank" rel="noreferrer">{r.issue_url}</a> : <span className="muted">ещё нет</span>}
            </Prop>
            <Prop label="Жалоба">{r.complaint ? <>«{r.complaint}»</> : <span className="muted">без слов: ход отмечен из журнала</span>}</Prop>
            <Prop label="Ход">{r.turn_id ? <a href={href(["turns", r.turn_id])}><code>{r.turn_id}</code></a> : <span className="muted">—</span>}</Prop>
            <Prop label="Обновлена"><RelTime at={r.updated_at} /></Prop>
          </dl>
          <p className="muted small">Хаб хранит только очищенный текст: имена, комнаты и устройства заменены метками.</p>
        </Card>
        {r.editable ? <Editor report={r} onChange={setReport} /> : (
          <Card title="Текст задачи">
            <pre className="report-body">{r.body}</pre>
            <div className="actions"><ReportActions report={r} onChange={setReport} /></div>
          </Card>
        )}
      </div>
    </div>
  );
}

/** A draft or a failed report: the title and body can be edited before sending. */
function Editor({ report, onChange }: { report: ReportView; onChange: (r: ReportView) => void }) {
  const [title, setTitle] = useState(report.title);
  const [body, setBody] = useState(report.body);
  const [run, busy] = useAction();
  const toast = useToast();
  const dirty = title !== report.title || body !== report.body;
  const save = () => run(async () => onChange(await reportsApi.save({ id: report.id, title, body })), "Сохранено");
  const send = () => run(async () => {
    if (dirty) await reportsApi.save({ id: report.id, title, body });
    try {
      const sent = await reportsApi.send(report.id);
      onChange(sent);
      toast("Задача создана на GitHub");
    } catch (e) {
      // A failed delivery answers 502 with the report in its failed state: show it, the toast says why.
      if (e instanceof ApiError && e.status === 502) {
        onChange(await reportsApi.get(report.id));
      }
      throw e;
    }
  });
  return (
    <Card title="Текст задачи">
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void send(); }}>
        <div className="field">
          <label htmlFor="report-title">Заголовок</label>
          <input id="report-title" type="text" maxLength={80} value={title} onChange={(e) => setTitle(e.target.value)} required />
        </div>
        <div className="field">
          <label htmlFor="report-body">Текст (Markdown)</label>
          <textarea id="report-body" rows={18} spellCheck={false} value={body} onChange={(e) => setBody(e.target.value)} />
          <p className="field-help">Перед отправкой хаб ещё раз прогонит текст через очистку личного.</p>
        </div>
        <div className="actions">
          <button type="submit" className="button primary" disabled={busy}>{busy ? "Отправляю…" : report.status === "failed" ? "Отправить снова" : "Отправить в GitHub"}</button>
          <button type="button" className="button" disabled={busy || !dirty} onClick={() => void save()}>Сохранить</button>
          <ReportActions report={report} onChange={onChange} />
        </div>
      </form>
    </Card>
  );
}

/** «Отклонить» for drafts and failed ones, «Удалить» for every report. */
function ReportActions({ report, onChange }: { report: ReportView; onChange: (r: ReportView) => void }) {
  const [run, busy] = useAction();
  return (
    <>
      {report.editable && (
        <ConfirmButton confirm="Отклонить" busy={busy} onConfirm={() => run(async () => onChange(await reportsApi.discard(report.id)), "Жалоба отклонена")}>
          Отклонить
        </ConfirmButton>
      )}
      <ConfirmButton confirm="Удалить" tone="danger" busy={busy}
        onConfirm={() => run(async () => { await reportsApi.remove(report.id); location.hash = href(["reports"]); }, "Жалоба удалена")}>
        Удалить
      </ConfirmButton>
    </>
  );
}

/** «Сообщить о проблеме» on a turn page: a report from this turn and the ones before it. */
export function ReportTurnButton({ turnId }: { turnId: string }) {
  const [open, setOpen] = useState(false);
  const [comment, setComment] = useState("");
  const [run, busy] = useAction();
  if (!open) return <button type="button" className="button" onClick={() => setOpen(true)}>Сообщить о проблеме</button>;
  const create = () => run(async () => {
    const r = await reportsApi.create({ turn_id: turnId, comment: comment.trim() || undefined });
    location.hash = href(["reports", r.id]);
  });
  return (
    <form className="stack report-turn" onSubmit={(e) => { e.preventDefault(); void create(); }}>
      <div className="field">
        <label htmlFor="report-comment">Что не так (необязательно)</label>
        <textarea id="report-comment" rows={3} maxLength={2000} value={comment} onChange={(e) => setComment(e.target.value)}
          placeholder="Лампа не включилась, хотя в журнале всё хорошо" />
        <p className="field-help">Хаб приложит этот ход и предыдущие на той же колонке, уберёт личное и попросит модель описать проблему. Это может занять до минуты.</p>
      </div>
      <div className="actions">
        <button type="submit" className="button primary" disabled={busy}>{busy ? "Готовлю…" : "Создать жалобу"}</button>
        <button type="button" className="button" disabled={busy} onClick={() => setOpen(false)}>Отмена</button>
      </div>
    </form>
  );
}
