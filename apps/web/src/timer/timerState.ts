import type { TimerState } from "@timetrack/api-client";

export const TIMER_QUERY_KEY = ["timer"] as const;

/** Abre o fluxo de eventos do timer e chama onState a cada estado. Devolve a função que fecha. */
export type OpenTimerEvents = (onState: (state: TimerState) => void) => () => void;

/** Abre `GET /timer/events` com o EventSource do navegador (que reconecta sozinho). */
export const openTimerEvents: OpenTimerEvents = (onState) => {
  if (typeof EventSource === "undefined") return () => {};
  const source = new EventSource("/api/v1/timer/events", { withCredentials: true });
  source.addEventListener("timer", (event) => {
    try {
      onState(JSON.parse((event as MessageEvent<string>).data) as TimerState);
    } catch {
      // Evento malformado: o próximo traz o estado inteiro de novo.
    }
  });
  return () => source.close();
};

/** Mostra uma notificação do navegador, se a pessoa deixou. */
export type Notify = (title: string, body: string) => void;

export const browserNotify: Notify = (title, body) => {
  if (typeof Notification !== "undefined" && Notification.permission === "granted") {
    new Notification(title, { body, tag: "timetrack-timer" });
  }
};

export function askNotificationPermission() {
  if (typeof Notification !== "undefined" && Notification.permission === "default") {
    void Notification.requestPermission();
  }
}

/** 3725 segundos viram "1:02:05". */
export function formatElapsed(totalSec: number) {
  const s = Math.max(0, Math.floor(totalSec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  return `${h}:${String(m).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
}

/**
 * Segundos da sessão: trechos já fechados mais o trecho rodando. offsetMs é
 * quanto o relógio do servidor está à frente do navegador.
 */
export function elapsedSec(state: TimerState, nowMs: number, offsetMs: number) {
  let total = state.accumulatedSec;
  if (state.status === "running" && state.entry) {
    total += (nowMs + offsetMs - Date.parse(state.entry.startedAt)) / 1000;
  }
  return total;
}
