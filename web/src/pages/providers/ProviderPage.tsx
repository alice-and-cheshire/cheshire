import { useMemo, useState } from "react";
import {
  clearLegacy, kindFields, providersApi, toProviderChange,
  type ProviderKind, type ProviderSelfTest, type ProviderSetting, type ProvidersView, type TestResult,
} from "../../api/providers";
import type { SettingsSaveBody } from "../../api/types";
import { Card, Chip, Prop, RelTime } from "../../components/common";
import { PageHeader } from "../../components/PageHeader";
import { RestartBar } from "../../components/RestartBar";
import { SettingsSection } from "../../components/SettingField";
import { useAction, useToast } from "../../components/toast";
import { fmtMs } from "../../lib/format";
import { breadcrumbs, PROVIDER_TITLES, type ProviderPageKind } from "../../lib/nav";
import { providerRow } from "../../lib/providerRows";
import { settingLabel } from "../../lib/settingText";

// The page of one provider kind: what works now, the self-test, the settings and «Проверить»
// with the typed values, before saving. The hub reads settings at start.

const HINT: Record<ProviderPageKind, string> = {
  llm: "Anthropic (Claude) или любой OpenAI-совместимый Chat Completions: OpenAI, Ollama, vLLM, Nebius Token Factory.",
  stt: "Любой OpenAI-совместимый /audio/transcriptions, который принимает Ogg/Opus: speaches, faster-whisper-server, OpenAI.",
  tts: "Поток речи по WebSocket (stream, протокол vLLM-Omni) или OpenAI-совместимый /audio/speech с ответом pcm.",
  search: "Tavily: свежие новости, цены, расписания. Без ключа поиск выключен.",
};

const STEP_LABELS: Record<string, string> = { check: "ключ и сервер", generate: "ответ модели", tts: "синтез", stt: "распознавание" };

const isProvider = (k: ProviderPageKind): k is ProviderKind => k !== "search";

function TestView({ r }: { r: TestResult }) {
  return (
    <div className="test-result" role="status">
      <strong>{r.ok ? "Работает" : "Не работает"} <Chip tone={r.ok ? "ok" : "bad"}>{r.provider}</Chip></strong>
      <dl className="props">
        {r.steps.map((s) => (
          <Prop key={s.name} label={STEP_LABELS[s.name] ?? s.name} level={s.ok ? undefined : "bad"}>
            <Chip tone={s.ok ? "ok" : "bad"}>{fmtMs(s.ms)}</Chip>
            {s.detail && <span> «{s.detail}»</span>}
            {s.error && <span className="error-text small"> {s.error}</span>}
          </Prop>
        ))}
      </dl>
      {r.warning && <span className="small">{r.warning}</span>}
    </div>
  );
}

/** What works now: from the hub's answer and the last self-test. */
function Running({ kind, view, st }: { kind: ProviderKind; view: ProvidersView; st?: ProviderSelfTest }) {
  const info = view.running[kind];
  const health = kind === "llm" ? st?.llm_ok : kind === "stt" ? st?.stt_ok : st?.tts_ok;
  const ms = kind === "llm" ? st?.llm_ms : kind === "stt" ? st?.stt_ms : st?.tts_ms;
  return (
    <dl className="props">
      <Prop label="Сейчас" level={info.missing ? "bad" : undefined}>
        {info.missing ? <span>не настроено: задайте «{settingLabel(info.missing)}» <code className="muted small">{info.missing}</code></span> : <>
          <Chip tone="accent">{info.provider}</Chip>
          {"model" in info && info.model && <span> {info.model}</span>}
          {"effort" in info && info.effort && <span className="muted"> · {info.effort}</span>}
          {"voice" in info && info.voice && <span className="muted"> · голос {info.voice}</span>}
        </>}
      </Prop>
      {"base_url" in info && info.base_url && <Prop label="Адрес"><code className="wrap">{info.base_url}</code></Prop>}
      {"url" in info && info.url && <Prop label="Адрес"><code className="wrap">{info.url}</code></Prop>}
      <Prop label="Самопроверка" level={health === false ? "bad" : undefined}>
        {health === undefined ? <span className="muted">—</span> : <Chip tone={health ? "ok" : "bad"} title={ms !== undefined ? fmtMs(ms) : undefined}>{health ? "в порядке" : "сбой"}</Chip>}
        {st?.at && <> <RelTime at={st.at} /></>}
      </Prop>
    </dl>
  );
}

/** The legacy key names, if set: only to look at and to clear the stored value. */
function Legacy({ list, writable, onSaved }: { list: ProviderSetting[]; writable: boolean; onSaved: () => void }) {
  const [run, busy] = useAction();
  if (list.length === 0) return null;
  return (
    <Card title="Прежние имена" extra={<Chip tone="muted">{list.length}</Chip>}>
      <p className="muted small">Новое имя главнее прежнего; прежние работают, пока новое не задано.</p>
      <dl className="props">
        {list.map((s) => (
          <Prop key={s.key} label={settingLabel(s.key)} title={s.doc}>
            {s.secret ? "задан" : <code>{s.value}</code>}{" "}
            <span className="muted small">{s.key} · {s.source === "env" ? "из окружения" : "сохранено"}</span>
            {s.source === "store" && writable && (
              <> <button type="button" className="button small danger" disabled={busy} title="убрать сохранённое значение прежнего имени из базы"
                onClick={() => void run(async () => { await providersApi.save(clearLegacy(s)); onSaved(); }, `${s.key}: стёрто`)}>
                Стереть
              </button></>
            )}
          </Prop>
        ))}
      </dl>
    </Card>
  );
}

export function ProviderPage({ kind, view, st, onSaved }: {
  kind: ProviderPageKind; view: ProvidersView; st?: ProviderSelfTest; onSaved: () => void;
}) {
  const toast = useToast();
  const [run, busy] = useAction();
  const [result, setResult] = useState<TestResult>();
  const fields = useMemo(() => kindFields(view.settings, kind), [view, kind]);
  const legacy = view.settings.filter((s) => s.kind === kind && s.legacy && s.set);
  const row = providerRow(kind, view, st);
  const save = async (body: SettingsSaveBody) => {
    const r = await providersApi.save(toProviderChange(kind, body));
    setResult(undefined);
    // The address changed: the stored key does not move to it.
    if (r.cleared?.length) toast(`Адрес сменился, сохранённый ключ стёрт (${r.cleared.join(", ")}): введите заново`, "error");
    onSaved();
    return "Сохранено: применится после перезапуска хаба";
  };
  return (
    <div className="page">
      <PageHeader trail={breadcrumbs(["providers", kind])} title={PROVIDER_TITLES[kind]} status={row.status} sub={HINT[kind]} />
      {view.restart_required && <RestartBar pending />}
      <div className="page-grid">
        <div className="stack-lg">
          {isProvider(kind) && (
            <Card title="Сейчас">
              <Running kind={kind} view={view} st={st} />
              {result && <TestView r={result} />}
            </Card>
          )}
          <Legacy list={legacy} writable={view.writable} onSaved={onSaved} />
        </div>
        <SettingsSection title="Настройки" keys={fields} save={save}
          readOnly={view.writable ? undefined : "Хранилища настроек нет: менять — переменными окружения хаба (их имена — у полей, docs/providers.md)."}
          actions={isProvider(kind) ? (body, dirty) => (
            <button type="button" className="button" disabled={busy}
              title={dirty ? "проверить с введёнными значениями, не сохраняя" : "проверить то, что задано"}
              onClick={() => void run(async () => setResult(await providersApi.test(toProviderChange(kind, body))))}>
              {busy ? "Проверяю…" : dirty ? "Проверить введённое" : "Проверить"}
            </button>
          ) : undefined} />
      </div>
    </div>
  );
}
