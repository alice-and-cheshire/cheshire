import { api } from "../api/client";
import { ConfirmButton } from "./ConfirmButton";
import { useAction } from "./toast";

// The "restart needed" bar of the pages that write settings into the database: the hub reads them at start.
// The button takes the same path as a SIGTERM from k8s: the hub exits, the restart policy brings it up.

export function RestartBar({ pending, idle }: { pending: boolean; idle?: string }) {
  const [run, busy] = useAction();
  return (
    <div className={`restart-bar${pending ? " pending" : ""}`} role="status">
      <span>
        {pending
          ? <><strong>Сохранено.</strong> Новые настройки заработают после перезапуска хаба.</>
          : idle ?? "Хаб читает настройки при старте: сохранённое действует после перезапуска."}
      </span>
      <ConfirmButton confirm="Перезапустить сейчас" busy={busy} tone={pending ? "primary" : undefined}
        onConfirm={() => run(() => api.restart(), "Хаб перезапускается: станции переподключатся сами")}>
        Перезапустить хаб
      </ConfirmButton>
    </div>
  );
}
