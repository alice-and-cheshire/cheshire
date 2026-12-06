import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from "react";

// Short notifications about the result of actions (volume, stop, announcement).

type Kind = "ok" | "error";
interface Toast { id: number; text: string; kind: Kind }
type Push = (text: string, kind?: Kind) => void;

const ToastCtx = createContext<Push>(() => {});

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const seq = useRef(0);
  const push = useCallback<Push>((text, kind = "ok") => {
    const id = ++seq.current;
    setToasts((t) => [...t.slice(-3), { id, text, kind }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), kind === "error" ? 7000 : 2500);
  }, []);
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="toasts" role="status" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`}>
            {t.text}
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

export const useToast = () => useContext(ToastCtx);

/**
 * A wrapper for a POST action: busy state for the button, a toast on success or error.
 * Returns true on success; the form uses it to decide whether to clear the field.
 */
export function useAction(): [(fn: () => Promise<unknown>, ok?: string) => Promise<boolean>, boolean] {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const run = useCallback(
    async (fn: () => Promise<unknown>, ok?: string) => {
      setBusy(true);
      try {
        await fn();
        if (ok) toast(ok);
        return true;
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
        return false;
      } finally {
        setBusy(false);
      }
    },
    [toast],
  );
  return [run, busy];
}
