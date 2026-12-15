import { useEffect, useId } from "react";
import { SHORTCUTS } from "./shortcuts";

export function ShortcutsDialog({ onClose }: { onClose: () => void }) {
  const titleId = useId();
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return (
    <div className="dialog-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="dialog dialog-sm" role="dialog" aria-modal="true" aria-labelledby={titleId}>
        <h2 id={titleId}>Atalhos de teclado</h2>
        <table className="shortcuts">
          <tbody>
            {SHORTCUTS.map((s) => (
              <tr key={s.label}>
                <td>
                  {s.keys.map((k) => (
                    <kbd key={k}>{k}</kbd>
                  ))}
                </td>
                <td>
                  {s.label}
                  <span className="muted"> · {s.where}</span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        <div className="dialog-actions">
          <span className="spacer" />
          <button type="button" className="button" onClick={onClose} autoFocus>
            Fechar
          </button>
        </div>
      </div>
    </div>
  );
}
