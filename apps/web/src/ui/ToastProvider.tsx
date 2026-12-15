import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { type Toast, ToastContext, type ToastInput } from "./toast";

/** Avisos curtos no canto da tela (excluído, copiado...), com um botão opcional. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(1);

  const dismiss = useCallback((id: number) => setToasts((list) => list.filter((t) => t.id !== id)), []);
  const show = useCallback((t: ToastInput) => {
    const id = nextId.current++;
    // No máximo três avisos ao mesmo tempo: o mais antigo sai.
    setToasts((list) => [...list.slice(-2), { ...t, id }]);
    return id;
  }, []);
  const api = useMemo(() => ({ show, dismiss }), [show, dismiss]);

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div className="toasts" aria-live="polite" aria-relevant="additions">
        {toasts.map((t) => (
          <ToastItem key={t.id} toast={t} dismiss={dismiss} />
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function ToastItem({ toast, dismiss }: { toast: Toast; dismiss: (id: number) => void }) {
  const duration = toast.durationMs ?? (toast.action ? 8000 : 6000);
  const { id } = toast;
  useEffect(() => {
    const timeout = window.setTimeout(() => dismiss(id), duration);
    return () => window.clearTimeout(timeout);
  }, [id, duration, dismiss]);
  const onDismiss = () => dismiss(id);

  return (
    <div className={`toast toast-${toast.tone ?? "info"}`} role={toast.tone === "error" ? "alert" : "status"}>
      <span className="toast-message">{toast.message}</span>
      {toast.action && (
        <button
          type="button"
          className="toast-action"
          onClick={() => {
            toast.action!.onClick();
            onDismiss();
          }}
        >
          {toast.action.label}
        </button>
      )}
      <button type="button" className="toast-close" aria-label="Fechar aviso" onClick={onDismiss}>
        ×
      </button>
    </div>
  );
}
