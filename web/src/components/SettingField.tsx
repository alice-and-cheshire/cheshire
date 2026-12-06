import { useEffect, useId, useState, type ReactNode } from "react";
import type { SettingsSaveBody } from "../api/types";
import {
  buildSave, changeCount, initialForm, secretAction, secretMode, sourceText,
  type FieldSpec, type FormState, type SecretAction, type SecretMode,
} from "../lib/settingsForm";
import { settingHelp, settingLabel } from "../lib/settingText";
import { Card, Chip } from "./common";
import { useAction, useToast } from "./toast";

// A setting field and a section of several fields with its own «Сохранить» button. The label and the help
// are in Russian (lib/settingText.ts), the variable name and the value's source are small text next to them. A set
// secret has no field: «Заменить» opens one, «Стереть» marks it for deletion.

function SecretControl({ id, k, value, mode, onValue, onSecret }: {
  id: string; k: FieldSpec; value: string; mode: SecretMode; onValue: (v: string) => void; onSecret: (a: SecretAction) => void;
}) {
  if (!k.set) {
    return <input id={id} type="password" autoComplete="new-password" value={value} placeholder="не задан" onChange={(e) => onValue(e.currentTarget.value)} />;
  }
  if (mode === "replace") {
    return (
      <div className="secret-row">
        <input id={id} type="password" autoComplete="new-password" autoFocus value={value} placeholder="новое значение"
          onChange={(e) => onValue(e.currentTarget.value)} />
        <button type="button" className="button small" onClick={() => onSecret("cancel")}>Отмена</button>
      </div>
    );
  }
  if (mode === "clear") {
    return (
      <div className="secret-row">
        <span id={id} className="error-text small">будет стёрт при сохранении</span>
        <button type="button" className="button small" onClick={() => onSecret("cancel")}>Отмена</button>
      </div>
    );
  }
  return (
    <div className="secret-row">
      <span id={id} className="secret-set">задан · не показывается</span>
      <button type="button" className="button small" onClick={() => onSecret("replace")}>Заменить</button>
      <button type="button" className="button small danger" onClick={() => onSecret("clear")}>Стереть</button>
    </div>
  );
}

export function SettingField({ k, value, mode = "keep", changed, onValue, onSecret, label, help }: {
  k: FieldSpec; value: string; mode?: SecretMode; changed?: boolean;
  onValue: (v: string) => void; onSecret: (a: SecretAction) => void;
  label?: string; help?: string;
}) {
  const id = useId();
  let control: ReactNode;
  if (k.readonly) {
    control = (
      <div className="field-value" id={id}>
        {k.secret ? (k.set ? "задан · не показывается" : <span className="muted">не задан</span>)
          : k.value ? <code className="wrap">{k.value}</code> : <span className="muted">{k.default ? `${k.default} (по умолчанию)` : "—"}</span>}
      </div>
    );
  } else if (k.secret) {
    control = <SecretControl id={id} k={k} value={value} mode={mode} onValue={onValue} onSecret={onSecret} />;
  } else if (k.type === "bool" || k.type === "enum") {
    const opts = k.type === "bool" ? ["true", "false"] : k.options ?? [];
    control = (
      <select id={id} value={value} onChange={(e) => onValue(e.currentTarget.value)}>
        <option value="">{k.default ? `по умолчанию (${k.default})` : "не задано"}</option>
        {opts.map((o) => <option key={o} value={o}>{o}</option>)}
      </select>
    );
  } else if (k.type === "text") {
    control = <textarea id={id} rows={3} value={value} spellCheck={false} placeholder={k.default} onChange={(e) => onValue(e.currentTarget.value)} />;
  } else {
    const numeric = k.type === "int" || k.type === "float";
    control = (
      <input id={id} type="text" inputMode={numeric ? "decimal" : undefined} value={value} spellCheck={false}
        placeholder={k.default ? `по умолчанию: ${k.default}` : ""} onChange={(e) => onValue(e.currentTarget.value)} />
    );
  }
  const helpText = help ?? settingHelp(k.name, k.doc);
  const reset = !k.readonly && !k.secret && k.source === "store" && value !== "";
  return (
    <div className={`field${changed ? " changed" : ""}`}>
      <div className="field-head">
        <label htmlFor={id}>{label ?? settingLabel(k.name)}</label>
        <span className="field-meta">
          <code title={k.doc}>{k.name}</code>
          <span className={k.broken ? "error-text" : undefined}>{sourceText(k)}</span>
          {reset && (
            <button type="button" className="link-button" title="убрать сохранённое: действует значение по умолчанию" onClick={() => onValue("")}>
              сбросить
            </button>
          )}
        </span>
      </div>
      {control}
      {helpText && <p className="field-help">{helpText}</p>}
    </div>
  );
}

/** The browser's warning when leaving a page with unsaved edits. */
export function useUnsavedGuard(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const on = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", on);
    return () => window.removeEventListener("beforeunload", on);
  }, [dirty]);
}

/** The fields of one form: values, actions on secrets, what changed. */
export function useSettingsForm(keys: FieldSpec[]) {
  const [form, setForm] = useState<FormState>(() => initialForm(keys));
  // The keys were re-read (saved, or a poll came): the form starts over; during render, without
  // an extra pass through an effect.
  const [formKeys, setFormKeys] = useState(keys);
  if (formKeys !== keys) {
    setFormKeys(keys);
    setForm(initialForm(keys));
  }
  const body = buildSave(keys, form);
  const changed = new Set([...Object.keys(body.values), ...(body.unset ?? [])]);
  return {
    form, body, changed, count: changeCount(body),
    reset: () => setForm(initialForm(keys)),
    field: (k: FieldSpec) => ({
      k, value: form.values[k.name] ?? "", mode: secretMode(form, k.name), changed: changed.has(k.name),
      onValue: (v: string) => setForm((f) => ({ ...f, values: { ...f.values, [k.name]: v } })),
      onSecret: (a: SecretAction) => setForm((f) => secretAction(f, k.name, a)),
    }),
  };
}

/**
 * A settings section with its own button: fields, «Сохранить» / «Отменить» and «не сохранено» in the header.
 * save returns the toast text; an error gives an error toast and the form stays as it is.
 */
export function SettingsSection({ title, hint, keys, save, extra, actions, readOnly, id }: {
  title: string; hint?: ReactNode; keys: FieldSpec[];
  save: (body: SettingsSaveBody) => Promise<string>;
  extra?: ReactNode;
  /** Buttons next to «Сохранить» (the provider check): they get what would go to the hub. */
  actions?: (body: SettingsSaveBody, dirty: boolean) => ReactNode;
  /** Nowhere to save (no store): the fields are read-only and there is no button. */
  readOnly?: string;
  id?: string;
}) {
  const f = useSettingsForm(keys);
  const [run, busy] = useAction();
  const toast = useToast();
  const dirty = f.count > 0;
  useUnsavedGuard(dirty);
  const editable = keys.some((k) => !k.readonly) && !readOnly;
  const onSave = async () => {
    let msg = "";
    if (await run(async () => { msg = await save(f.body); })) {
      if (msg) toast(msg);
    }
  };
  return (
    <Card title={<span id={id}>{title}</span>}
      extra={dirty ? <Chip tone="warn">не сохранено{f.count > 1 ? ` (${f.count})` : ""}</Chip> : undefined}>
      {hint && <p className="muted small">{hint}</p>}
      {extra}
      {keys.map((k) => <SettingField key={k.name} {...f.field(k)} />)}
      {readOnly && <p className="muted small">{readOnly}</p>}
      {(editable || actions) && (
        <div className="section-actions">
          {editable && (
            <button type="button" className="button primary" disabled={busy || !dirty} onClick={() => void onSave()}>
              {busy ? "Сохраняю…" : "Сохранить"}
            </button>
          )}
          {dirty && <button type="button" className="button" disabled={busy} onClick={f.reset}>Отменить</button>}
          {actions?.(f.body, dirty)}
        </div>
      )}
    </Card>
  );
}
