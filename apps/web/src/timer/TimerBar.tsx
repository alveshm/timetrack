import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, TimerState } from "@timetrack/api-client";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { api as defaultApi } from "../api/client";
import {
  type Notify,
  type OpenTimerEvents,
  TIMER_QUERY_KEY,
  askNotificationPermission,
  browserNotify,
  elapsedSec,
  formatElapsed,
  openTimerEvents,
} from "./timerState";

function targetLabel(state: TimerState) {
  if (state.jiraIssue) return { key: state.jiraIssue.key, title: state.jiraIssue.summary };
  if (state.activity) return { key: state.activity.name, title: "" };
  return null;
}

function formatClock(iso: string) {
  return new Date(iso).toLocaleTimeString("pt-BR", { hour: "2-digit", minute: "2-digit" });
}

type TimerBody = { jiraIssueKey?: string; activityId?: string };

/**
 * Barra fixa no topo com o timer da pessoa: issue atual, tempo corrido e os
 * botões de play, pause e parar. O estado mora no servidor; a barra carrega
 * `GET /timer` e acompanha `GET /timer/events`, então todas as abas e
 * aparelhos mostram o mesmo timer.
 */
export function TimerBar({
  api = defaultApi,
  openEvents = openTimerEvents,
  notify = browserNotify,
}: {
  api?: ApiClient;
  openEvents?: OpenTimerEvents;
  notify?: Notify;
}) {
  const queryClient = useQueryClient();
  const { data: state, dataUpdatedAt, error } = useQuery({
    queryKey: TIMER_QUERY_KEY,
    queryFn: async () => {
      const { data, response } = await api.GET("/timer");
      if (!data) throw new Error(`API respondeu ${response.status}`);
      return data;
    },
    retry: false,
  });

  useEffect(
    () =>
      openEvents((s) => {
        queryClient.setQueryData<TimerState>(TIMER_QUERY_KEY, s);
      }),
    [openEvents, queryClient],
  );

  // Relógio da barra: anda a cada segundo enquanto o timer roda.
  const [now, setNow] = useState(() => Date.now());
  const running = state?.status === "running";
  useEffect(() => {
    if (!running) return;
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [running]);

  const offsetMs = state ? Date.parse(state.serverTime) - dataUpdatedAt : 0;
  const elapsed = state ? formatElapsed(elapsedSec(state, now, offsetMs)) : "";
  const target = state ? targetLabel(state) : null;

  // O título da aba mostra o tempo corrido, para ver o timer de qualquer janela.
  const baseTitle = useRef(document.title);
  useEffect(() => {
    const base = baseTitle.current;
    if (state && state.status !== "idle" && target) {
      document.title = `${state.status === "running" ? "▶" : "⏸"} ${elapsed} ${target.key} · ${base}`;
    } else {
      document.title = base;
    }
  }, [state, elapsed, target]);
  useEffect(() => {
    const base = baseTitle.current;
    return () => {
      document.title = base;
    };
  }, []);

  // Aviso de timer esquecido: uma notificação por aviso.
  const notified = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (state?.status === "running" && state.forgottenAt && notified.current !== state.forgottenAt) {
      notified.current = state.forgottenAt;
      notify("O timer ainda está rodando", `${target?.key ?? "Timer"}: ${elapsed}. Ainda está trabalhando nisso?`);
    }
  }, [state, target, elapsed, notify]);

  const [notice, setNotice] = useState<string | null>(null);
  const [issueKey, setIssueKey] = useState("");

  const act = useMutation({
    mutationFn: async (action: { kind: "start"; body: TimerBody } | { kind: "pause" } | { kind: "stop" }) => {
      const res =
        action.kind === "start"
          ? await api.POST("/timer/start", { body: action.body })
          : action.kind === "pause"
            ? await api.POST("/timer/pause")
            : await api.POST("/timer/stop");
      if (!res.data) {
        const err = res.error as { message?: string } | undefined;
        throw new Error(err?.message ?? `API respondeu ${res.response.status}`);
      }
      return res.data;
    },
    onMutate: () => setNotice(null),
    onSuccess: (data) => {
      queryClient.setQueryData<TimerState>(TIMER_QUERY_KEY, data);
      if (data.discardedShortSegment) {
        setNotice("O trecho tinha menos de 1 minuto e foi descartado.");
      }
    },
  });

  function start(body: TimerBody) {
    askNotificationPermission();
    act.mutate({ kind: "start", body });
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    const key = issueKey.trim();
    if (!key) return;
    start({ jiraIssueKey: key });
    setIssueKey("");
  }

  if (error) {
    return (
      <section className="timer-bar" aria-label="Timer">
        <p className="login-error" role="alert">
          Não foi possível ler o timer: {error.message}
        </p>
      </section>
    );
  }
  if (!state) {
    return (
      <section className="timer-bar" aria-label="Timer">
        <span className="muted">Carregando o timer…</span>
      </section>
    );
  }

  const busy = act.isPending;
  return (
    <section className={`timer-bar timer-${state.status}`} aria-label="Timer">
      <div className="timer-main">
        {target ? (
          <div className="timer-target">
            <strong>{target.key}</strong>
            {target.title && <span className="timer-title">{target.title}</span>}
          </div>
        ) : (
          <span className="muted">Nenhum timer rodando</span>
        )}
        {state.status !== "idle" && (
          <span className="timer-elapsed" role="timer" aria-live="off">
            {elapsed}
          </span>
        )}
        <div className="actions">
          {state.status === "running" && (
            <button type="button" className="button" onClick={() => act.mutate({ kind: "pause" })} disabled={busy}>
              ⏸ Pausar
            </button>
          )}
          {state.status === "paused" && (
            <button type="button" className="button button-primary" onClick={() => start({})} disabled={busy}>
              ▶ Continuar
            </button>
          )}
          {state.status !== "idle" && (
            <button type="button" className="button" onClick={() => act.mutate({ kind: "stop" })} disabled={busy}>
              ⏹ Parar
            </button>
          )}
        </div>
      </div>

      <form className="timer-start" onSubmit={onSubmit}>
        <label htmlFor="timer-issue" className="visually-hidden">
          Chave da issue
        </label>
        <input
          id="timer-issue"
          value={issueKey}
          onChange={(e) => setIssueKey(e.target.value)}
          placeholder={state.status === "running" ? "Trocar para a issue… (PROJ-123)" : "Issue do Jira (PROJ-123)"}
          autoComplete="off"
        />
        <button type="submit" className="button" disabled={busy || !issueKey.trim()}>
          ▶ Iniciar
        </button>
      </form>

      {state.status === "running" && state.forgottenAt && (
        <p className="timer-warning" role="status">
          Este timer está rodando desde {state.entry ? formatClock(state.entry.startedAt) : "cedo"}. Ainda está
          trabalhando nisso?
        </p>
      )}
      {state.status === "paused" && state.autoPausedAt && (
        <p className="timer-warning" role="status">
          O timer ficou ligado e foi pausado à meia-noite. Revise o último bloco no calendário.
        </p>
      )}
      {notice && <p className="muted">{notice}</p>}
      {act.error && (
        <p className="login-error" role="alert">
          {act.error.message}
        </p>
      )}
    </section>
  );
}
