import { useState, type ReactNode } from "react";

// Confirmation of a dangerous action: the button turns into «Удалить / Отмена» in place, without
// a modal. There used to be seven copies of the same state pair and buttons.

interface PromptProps {
  /** The text of the red button: what exactly will happen («Удалить», «Отвязать»). */
  confirm: ReactNode;
  onConfirm: () => void;
  onCancel: () => void;
  busy?: boolean;
  /** Small table buttons (default) or the usual page header ones. */
  small?: boolean;
}

/** An "action / Отмена" pair, for rows where the confirmation replaces the whole set of buttons. */
export function ConfirmPrompt({ confirm, onConfirm, onCancel, busy, small = true }: PromptProps) {
  const size = small ? " small" : "";
  return (
    <span className="confirm">
      <button type="button" className={`button${size} danger`} disabled={busy} onClick={onConfirm}>{confirm}</button>
      <button type="button" className={`button${size}`} onClick={onCancel}>Отмена</button>
    </span>
  );
}

interface ButtonProps {
  /** The button's label before confirmation. */
  children: ReactNode;
  confirm: ReactNode;
  /** The action; after it (successful or not: a toast shows the error) the button is single again. */
  onConfirm: () => unknown;
  busy?: boolean;
  small?: boolean;
  /** The button's style before confirmation: "primary", "danger". */
  tone?: string;
  title?: string;
}

/** A button that asks first. */
export function ConfirmButton({ children, confirm, onConfirm, busy, small = true, tone, title }: ButtonProps) {
  const [open, setOpen] = useState(false);
  if (open) {
    return (
      <ConfirmPrompt confirm={confirm} busy={busy} small={small} onCancel={() => setOpen(false)}
        onConfirm={() => void Promise.resolve(onConfirm()).finally(() => setOpen(false))} />
    );
  }
  const cls = ["button", small && "small", tone].filter(Boolean).join(" ");
  return <button type="button" className={cls} title={title} onClick={() => setOpen(true)}>{children}</button>;
}
