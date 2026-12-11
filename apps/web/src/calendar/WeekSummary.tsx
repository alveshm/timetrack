import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, Me, TimeEntry, Timesheet } from "@timetrack/api-client";
import { type CSSProperties, type FormEvent, useState } from "react";
import { unwrap } from "../admin/common";
import { linkHandler } from "../navigation";
import { DEFAULT_GOALS, type Goals, WEEKDAY_SHORT, dayGoal, useGoals, weekGoal } from "../prefs/goals";
import { STATUS_LABEL } from "../timesheets/week";
import { useToast } from "../ui/toast";
import { ENTRIES_KEY } from "./entries";
import { breakdown } from "./breakdown";
import { minutesOnDay } from "./layout";
import { type DayKey, formatMinutes, formatWeekday } from "./time";

function hueStyle(hue: number | null): CSSProperties {
  return hue == null ? {} : ({ "--hue": hue } as CSSProperties);
}

/**
 * Painel ao lado do calendário: meta da semana com os dias, horas por projeto
 * e por issue, envio ao Jira e a aprovação da semana (com o botão de enviar).
 */
export function WeekSummary({
  api,
  me,
  days,
  entries,
  fromMs,
  toMs,
  nowMs,
  today,
}: {
  api: ApiClient;
  me: Me;
  days: DayKey[];
  entries: TimeEntry[];
  fromMs: number;
  toMs: number;
  nowMs: number;
  today: DayKey;
}) {
  const timeZone = me.timezone || "America/Sao_Paulo";
  const [goals, saveGoals] = useGoals(me.id);
  const [editingGoals, setEditingGoals] = useState(false);
  const total = days.reduce((sum, d) => sum + minutesOnDay(entries, d, timeZone, nowMs), 0);
  const goal = weekGoal(goals);
  const pct = goal > 0 ? Math.min(100, (total / goal) * 100) : 0;
  const { projects, issues } = breakdown(entries, fromMs, toMs, nowMs);
  const maxProject = projects[0]?.minutes ?? 1;

  const sync = { synced: 0, pending: 0, failed: 0 };
  for (const e of entries) if (e.jiraSync) sync[e.jiraSync.status]++;

  return (
    <aside className="week-summary" aria-label="Resumo da semana">
      <section className="panel" aria-labelledby="goal-title">
        <div className="panel-head">
          <h3 id="goal-title">Meta da semana</h3>
          <button type="button" className="link-button" onClick={() => setEditingGoals((v) => !v)}>
            {editingGoals ? "Fechar" : "Ajustar"}
          </button>
        </div>
        <p className="goal-total">
          <strong data-testid="week-total">{formatMinutes(total)}</strong>
          <span className="muted"> de {formatMinutes(goal)}</span>
        </p>
        <div
          className={total >= goal && goal > 0 ? "progress progress-done" : "progress"}
          role="progressbar"
          aria-label="Progresso da meta da semana"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(pct)}
        >
          <span style={{ width: `${pct}%` }} />
        </div>
        <p className="muted goal-left">
          {goal === 0
            ? "Sem meta definida."
            : total >= goal
              ? "Meta da semana batida."
              : `Faltam ${formatMinutes(goal - total)}.`}
        </p>
        <div className="goal-days" aria-label="Horas por dia">
          {days.map((d) => {
            const min = minutesOnDay(entries, d, timeZone, nowMs);
            const g = dayGoal(goals, d);
            const h = g > 0 ? Math.min(100, (min / g) * 100) : min > 0 ? 100 : 0;
            const state = g === 0 ? "off" : min >= g ? "met" : d < today ? "short" : "open";
            return (
              <div
                key={d}
                className={`goal-day goal-day-${state}${d === today ? " goal-day-today" : ""}`}
                title={`${formatWeekday(d)}: ${formatMinutes(min)}${g ? ` de ${formatMinutes(g)}` : ""}`}
              >
                <span className="goal-day-bar">
                  <span style={{ height: `${h}%` }} />
                </span>
                <span className="goal-day-name">{formatWeekday(d).slice(0, 3)}</span>
              </div>
            );
          })}
        </div>
        {editingGoals && (
          <GoalsForm
            goals={goals}
            onSave={(g) => {
              saveGoals(g);
              setEditingGoals(false);
            }}
          />
        )}
      </section>

      <TimesheetPanel api={api} weekStart={days[0]!} hasEntries={entries.length > 0} />

      <section className="panel" aria-labelledby="projects-title">
        <h3 id="projects-title">Por projeto</h3>
        {projects.length === 0 ? (
          <p className="muted">Nada lançado nesta semana.</p>
        ) : (
          <ul className="bars">
            {projects.map((p) => (
              <li key={p.id} style={hueStyle(p.hue)} className={p.hue == null ? "bar-activity" : undefined}>
                <span className="bar-label">
                  <span className="dot" aria-hidden="true" />
                  {p.label}
                </span>
                <span className="bar-value">{formatMinutes(p.minutes)}</span>
                <span className="bar-track" aria-hidden="true">
                  <span style={{ width: `${(p.minutes / maxProject) * 100}%` }} />
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>

      {issues.length > 0 && (
        <section className="panel" aria-labelledby="issues-title">
          <h3 id="issues-title">Onde foi o tempo</h3>
          <ul className="top-issues">
            {issues.slice(0, 5).map((i) => (
              <li key={i.id} style={hueStyle(i.hue)}>
                <span className="dot" aria-hidden="true" />
                <span className="top-issue-text">
                  <strong>{i.label}</strong>
                  <span className="muted">{i.title}</span>
                </span>
                <span className="bar-value">{formatMinutes(i.minutes)}</span>
              </li>
            ))}
          </ul>
        </section>
      )}

      {sync.synced + sync.pending + sync.failed > 0 && (
        <section className="panel" aria-labelledby="sync-title">
          <h3 id="sync-title">Envio ao Jira</h3>
          <p className="sync-line">
            <span className="pill pill-ok">{sync.synced} no Jira</span>
            {sync.pending > 0 && <span className="pill">{sync.pending} na fila</span>}
            {sync.failed > 0 && <span className="pill pill-warn">{sync.failed} parados</span>}
          </p>
          {sync.failed > 0 && (
            <p className="muted">
              Abra o bloco para ver o motivo ou veja todos em{" "}
              <a href="/conexoes" onClick={linkHandler("/conexoes")}>
                Conexões
              </a>
              .
            </p>
          )}
        </section>
      )}
    </aside>
  );
}

function GoalsForm({ goals, onSave }: { goals: Goals; onSave: (g: Goals) => void }) {
  const [hours, setHours] = useState(() => String(goals.dailyMin / 60).replace(".", ","));
  const [workDays, setWorkDays] = useState<number[]>(goals.workDays);
  const [error, setError] = useState<string | null>(null);

  function submit(e: FormEvent) {
    e.preventDefault();
    const h = Number(hours.replace(",", "."));
    if (!Number.isFinite(h) || h < 0 || h > 24) return setError("Informe as horas por dia, de 0 a 24.");
    onSave({ dailyMin: Math.round(h * 60), workDays: [...workDays].sort((a, b) => a - b) });
  }

  return (
    <form className="goals-form" onSubmit={submit}>
      <label className="field">
        Horas por dia útil
        <input inputMode="decimal" value={hours} onChange={(e) => setHours(e.target.value)} />
      </label>
      <fieldset className="weekday-toggles">
        <legend>Dias úteis</legend>
        {WEEKDAY_SHORT.map((name, i) => {
          const d = i + 1;
          const on = workDays.includes(d);
          return (
            <label key={d} className={on ? "toggle toggle-on" : "toggle"}>
              <input
                type="checkbox"
                checked={on}
                onChange={() => setWorkDays((w) => (on ? w.filter((x) => x !== d) : [...w, d]))}
              />
              {name}
            </label>
          );
        })}
      </fieldset>
      {error && (
        <p className="form-error" role="alert">
          {error}
        </p>
      )}
      <div className="goals-actions">
        <button
          type="button"
          className="link-button"
          onClick={() => {
            setHours(String(DEFAULT_GOALS.dailyMin / 60));
            setWorkDays(DEFAULT_GOALS.workDays);
          }}
        >
          Voltar ao padrão
        </button>
        <button type="submit" className="button button-primary button-sm">
          Salvar meta
        </button>
      </div>
      <p className="muted hint-sm">A meta fica guardada neste navegador.</p>
    </form>
  );
}

/** Situação da semana na aprovação, com enviar e desfazer o envio. */
function TimesheetPanel({ api, weekStart, hasEntries }: { api: ApiClient; weekStart: DayKey; hasEntries: boolean }) {
  const queryClient = useQueryClient();
  const toast = useToast();
  const key = ["timesheets", "mine", weekStart] as const;
  const sheet = useQuery({
    queryKey: key,
    queryFn: async () => unwrap(await api.GET("/timesheets/{weekStart}", { params: { path: { weekStart } } })),
    retry: false,
  });
  const onDone = (data: Timesheet) => {
    queryClient.setQueryData(key, data);
    void queryClient.invalidateQueries({ queryKey: ENTRIES_KEY });
  };
  const withdraw = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/timesheets/{weekStart}/withdraw", { params: { path: { weekStart } } })),
    onSuccess: (data) => {
      onDone(data);
      toast.show({ message: "Envio cancelado. A semana voltou para rascunho.", tone: "info" });
    },
    onError: (e) => toast.show({ message: e.message, tone: "error" }),
  });
  const submit = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/timesheets/{weekStart}/submit", { params: { path: { weekStart } } })),
    onSuccess: (data) => {
      onDone(data);
      toast.show({
        message: "Semana enviada para aprovação.",
        tone: "success",
        action: { label: "Desfazer", onClick: () => withdraw.mutate() },
      });
    },
  });

  // Sem a rota (ou com erro), o painel some: a página de aprovação continua lá.
  if (sheet.error || !sheet.data) return null;
  const s = sheet.data;
  const canSubmit = (s.status === "draft" || s.status === "returned") && hasEntries;

  return (
    <section className="panel" aria-labelledby="sheet-title">
      <div className="panel-head">
        <h3 id="sheet-title">Aprovação</h3>
        <span className={`badge badge-${s.status}`}>{STATUS_LABEL[s.status]}</span>
      </div>
      {s.status === "returned" && s.comment && (
        <p className="sheet-comment" role="note">
          {s.comment}
        </p>
      )}
      {s.status === "submitted" && <p className="muted">Os blocos ficam travados até a decisão.</p>}
      {s.status === "approved" && <p className="muted">Semana aprovada.</p>}
      {canSubmit && (
        <button
          type="button"
          className="button button-block"
          onClick={() => submit.mutate()}
          disabled={submit.isPending}
        >
          {submit.isPending ? "Enviando…" : "Enviar semana para aprovação"}
        </button>
      )}
      {submit.error && (
        <p className="form-error" role="alert">
          {submit.error.message}
        </p>
      )}
      <p className="hint-sm">
        <a href="/aprovacao" onClick={linkHandler("/aprovacao")}>
          Ver a aprovação semanal
        </a>
      </p>
    </section>
  );
}

