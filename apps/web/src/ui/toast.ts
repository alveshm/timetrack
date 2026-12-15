import { type ReactNode, createContext, useContext } from "react";

export type ToastTone = "info" | "success" | "error";

export type ToastInput = {
  message: ReactNode;
  tone?: ToastTone;
  /** Botão do aviso, por exemplo "Desfazer". Clicar fecha o aviso. */
  action?: { label: string; onClick: () => void };
  /** Quanto tempo fica na tela (padrão 6 s; avisos com ação ficam 8 s). */
  durationMs?: number;
};

export type Toast = ToastInput & { id: number };

export type ToastApi = { show: (t: ToastInput) => number; dismiss: (id: number) => void };

export const ToastContext = createContext<ToastApi | null>(null);

const noop: ToastApi = { show: () => 0, dismiss: () => {} };

/** Mostra avisos. Fora do ToastProvider (em testes de um componente só), não faz nada. */
export function useToast(): ToastApi {
  return useContext(ToastContext) ?? noop;
}
