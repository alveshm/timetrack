import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, JiraIssue, Me, TimerState } from "@timetrack/api-client";
import { useEffect, useMemo, useRef, useState } from "react";
import { useActivities } from "../api/activities";
import { api as defaultApi } from "../api/client";
import { ENTRIES_KEY } from "../calendar/entries";
import { IssuePicker } from "../issues/IssuePicker";
import { isPlainKey } from "../layout/shortcuts";
import { RECENT_DAYS, type TimerBody, recentTargets } from "./recent";
import { PauseIcon, PlayIcon, StopIcon } from "../layout/icons";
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
  if (state.activity) return { key: state.activity.name, title: "Atividade interna" };
  return null;
}

function formatClock(iso: string) {
  return new Date(iso).toLocaleTimeString("pt-BR", { hour: "2-digit", minute: "2-digit" });
}

/** Intervalo fixo (montado uma vez) dos lançamentos recentes. */
function useRecentRange() {
  const [range] = useState(() => {
    const day = 24 * 3_600_000;
    const end = Math.ceil(Date.now() / day) * day + day;
    return { from: new Date(end - (RECENT_DAYS + 1) * day).toISOString(), to: new Date(end).toISOString() };
  });
  return range;
}

/**
 * Barra fixa no topo com o timer da pessoa: issue atual, tempo corrido e os
 * botões de play, pause e parar. Para começar, busca a issue pelo seletor,
 * escolhe uma atividade interna ou clica num alvo recente. O estado mora no
 * servidor; a barra carrega `GET /timer` e acompanha `GET /timer/events`,
 * então todas as abas e aparelhos mostram o mesmo timer.
 */
export function TimerBar({
  api = defaultApi,
  openEvents = openTimerEvents,
  notify = browserNotify,
  baseTitle,
}: {
  api?: ApiClient;
  openEvents?: OpenTimerEvents;
  notify?: Notify;
  me?: Me;
  /** Título da aba sem o timer; sem ele, vale o título que a aba tinha ao abrir. */
  baseTitle?: string;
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

  const range = useRecentRange();
  const recentQuery = useQuery({
    queryKey: [...ENTRIES_KEY, range.from, range.to],
    queryFn: async ({ signal }) => {
      const { data } = await api.GET("/time-entries", { params: { query: range }, signal });
      return data?.items ?? [];
    },
    staleTime: 60_000,
  });
  const activities = useActivities(api);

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
  const initialTitle = useRef(document.title);
  const base = baseTitle ?? initialTitle.current;
  useEffect(() => {
    if (state && state.status !== "idle" && target) {
      document.title = `${state.status === "running" ? "▶" : "⏸"} ${elapsed} ${target.key} · ${base}`;
    } else {
      document.title = base;
    }
  }, [state, elapsed, target, base]);
  useEffect(() => {
    const initial = initialTitle.current;
    return () => {
      document.title = initial;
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
  const [switching, setSwitching] = useState(false);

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
      setSwitching(false);
      if (data.discardedShortSegment) {
        setNotice("O trecho tinha menos de 1 minuto e foi descartado.");
      }
    },
  });

  function start(body: TimerBody) {
    askNotificationPermission();
    act.mutate({ kind: "start", body });
  }

  // P pausa ou continua o timer de qualquer página.
  const status = state?.status;
  const busy = act.isPending;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.key !== "p" && e.key !== "P") || !isPlainKey(e) || busy) return;
      if (status === "running") act.mutate({ kind: "pause" });
      else if (status === "paused") start({});
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [status, busy]);

  const current: TimerBody | undefined = state?.jiraIssue
    ? { jiraIssueKey: state.jiraIssue.key }
    : state?.activity
      ? { activityId: state.activity.id }
      : undefined;
  const recents = useMemo(
    () => recentTargets(recentQuery.data ?? [], state?.status === "idle" ? undefined : current),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [recentQuery.data, state?.status, current?.jiraIssueKey, current?.activityId],
  );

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

  const idle = state.status === "idle";
  const showPicker = idle || switching;
  const activityList = activities.data ?? [];

  return (
    <section className={`timer-bar timer-${state.status}`} aria-label="Timer">
      <div className="timer-main">
        <span className="timer-dot" aria-hidden="true" />
        {showPicker ? (
          <div className="timer-start">
            <IssuePicker
              api={api}
              value={null}
              onChange={(issue: JiraIssue | null) => issue && start({ jiraIssueKey: issue.key })}
              label={idle ? "Iniciar o timer numa issue" : "Trocar o timer para outra issue"}
              hideLabel
              allowCreate={false}
              autoFocus={switching}
              className="timer-picker"
              placeholder={
                idle
                  ? "Em que você vai trabalhar? Busque a issue (PROJ-123, texto ou link)"
                  : "Trocar para outra issue… (PROJ-123, texto ou link)"
              }
            />
            {activityList.length > 0 && (
              <select
                className="timer-activity"
                aria-label="Iniciar o timer numa atividade interna"
                value=""
                onChange={(e) => e.target.value && start({ activityId: e.target.value })}
                disabled={busy}
              >
                <option value="">Atividade interna…</option>
                {activityList.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name}
                  </option>
                ))}
              </select>
            )}
          </div>
        ) : (
          <div className="timer-target">
            <strong className="timer-key">{target?.key}</strong>
            {target?.title && <span className="timer-title">{target.title}</span>}
          </div>
        )}
        {!idle && (
          <span className="timer-elapsed" role="timer" aria-live="off">
            {elapsed}
          </span>
        )}
        {!idle && (
          <div className="timer-actions">
            {state.status === "running" && (
              <button type="button" className="button" onClick={() => act.mutate({ kind: "pause" })} disabled={busy}>
                <PauseIcon size={14} />
                Pausar
              </button>
            )}
            {state.status === "paused" && (
              <button type="button" className="button button-primary" onClick={() => start({})} disabled={busy}>
                <PlayIcon size={14} />
                Continuar
              </button>
            )}
            <button
              type="button"
              className="button button-stop"
              onClick={() => act.mutate({ kind: "stop" })}
              disabled={busy}
            >
              <StopIcon size={14} />
              Parar
            </button>
            <button
              type="button"
              className="button button-ghost"
              aria-expanded={switching}
              onClick={() => setSwitching((v) => !v)}
            >
              {switching ? "Cancelar troca" : "Trocar"}
            </button>
          </div>
        )}
      </div>

      {recents.length > 0 && (showPicker || state.status === "paused") && (
        <div className="timer-recents" role="group" aria-label="Retomar uma issue recente">
          <span className="timer-recents-label">Recentes</span>
          {recents.map((r) => (
            <button
              key={r.id}
              type="button"
              className="chip"
              title={`Dar play em ${r.label}${r.title ? ` · ${r.title}` : ""}`}
              onClick={() => start(r.body)}
              disabled={busy}
            >
              <PlayIcon size={10} />
              <span className="chip-key">{r.label}</span>
              {r.title && <span className="chip-title">{r.title}</span>}
            </button>
          ))}
        </div>
      )}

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
      {notice && <p className="muted timer-notice">{notice}</p>}
      {act.error && (
        <p className="login-error timer-notice" role="alert">
          {act.error.message}
        </p>
      )}
    </section>
  );
}
