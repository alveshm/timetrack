import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { Activity, ApiClient, JiraIssue, TimeEntry, TimerState } from "@timetrack/api-client";
import { type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useActivities } from "../api/activities";
import { IssuePicker } from "../issues/IssuePicker";
import { TIMER_QUERY_KEY } from "../timer/timerState";
import { WorklogSyncBadge } from "../worklogs/WorklogSync";
import {
  EntryError,
  type NewTimeEntry,
  type TimeEntryPatch,
  type useEntryMutations,
  newIdempotencyKey,
} from "./entries";
import { type NewBlock, isLocked, isRunning, overlapHint } from "./layout";
import {
  type DayKey,
  addDays,
  dayOf,
  formatClock,
  formatLongDay,
  formatMinuteOfDay,
  formatMinutes,
  isDayKey,
  parseClock,
  zonedTime,
} from "./time";

type Mutations = ReturnType<typeof useEntryMutations>;

/** O seletor precisa de uma JiraIssue; o bloco só traz chave, título e projeto. */
function issueOf(entry: TimeEntry): JiraIssue | null {
  const i = entry.jiraIssue;
  if (!i) return null;
  return {
    id: i.key,
    key: i.key,
    summary: i.summary,
    projectKey: i.projectKey,
    projectName: i.projectKey,
    issueType: "",
    statusCategory: "new",
    url: "",
  };
}

/**
 * Formulário de um bloco: escolher a issue (ou uma atividade interna), dia,
 * início, fim e descrição. Serve para criar (depois de desenhar no
 * calendário) e para editar ou excluir um bloco existente.
 */
export function EntryDialog({
  api,
  timeZone,
  entry,
  block,
  mutations,
  entries = [],
  connectHref,
  onClose,
  title: titleOverride,
  intro,
  initialDescription = "",
  onCreated,
  extraActions,
  template,
  onDuplicate,
  onDeleted,
}: {
  api: ApiClient;
  timeZone: string;
  entry?: TimeEntry;
  block?: NewBlock;
  mutations: Mutations;
  /** Blocos da semana, para explicar uma sobreposição com o timer. */
  entries?: TimeEntry[];
  connectHref?: string;
  onClose: () => void;
  /** Título e texto de abertura no lugar dos padrões (lançar uma reunião do Outlook). */
  title?: string;
  intro?: ReactNode;
  /** Descrição de um bloco novo (o assunto da reunião sugerida). */
  initialDescription?: string;
  /** Chamado com o lançamento criado, antes de fechar. */
  onCreated?: (entry: TimeEntry) => void;
  /** Botões a mais na barra de ações (por exemplo "Ignorar reunião"). */
  extraActions?: ReactNode;
  /** Bloco novo a partir de outro (duplicar): mesma issue ou atividade e descrição. */
  template?: TimeEntry;
  /** Mostra "Duplicar" num bloco existente. */
  onDuplicate?: (entry: TimeEntry) => void;
  /** Chamado com o bloco excluído (para oferecer "Desfazer"). */
  onDeleted?: (entry: TimeEntry) => void;
}) {
  const titleId = useId();
  const queryClient = useQueryClient();
  const startMs0 = entry ? Date.parse(entry.startedAt) : (block?.startMs ?? Date.now());
  const endMs0 = entry ? (entry.endedAt ? Date.parse(entry.endedAt) : null) : (block?.endMs ?? startMs0 + 3_600_000);
  const locked = entry ? isLocked(entry) : false;
  const running = entry ? isRunning(entry) : false;

  const [day, setDay] = useState<DayKey>(() => dayOf(startMs0, timeZone));
  const [start, setStart] = useState(() => formatClock(startMs0, timeZone));
  const [end, setEnd] = useState(() => (endMs0 == null ? "" : formatClock(endMs0, timeZone)));
  const source = entry ?? template;
  const [kind, setKind] = useState<"issue" | "activity">(source?.activity ? "activity" : "issue");
  const [issue, setIssue] = useState<JiraIssue | null>(() => (source ? issueOf(source) : null));
  const [activityId, setActivityId] = useState(source?.activity?.id ?? "");
  const [initial] = useState(() => ({ day, start, end }));
  const [description, setDescription] = useState(source?.description ?? initialDescription);
  const [error, setError] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  // Uma chave por formulário aberto: salvar de novo depois de uma falha de rede não duplica.
  const [idempotencyKey] = useState(newIdempotencyKey);
  const activities = useActivities(api);
  const activityList: Activity[] = activities.data ?? [];

  const dialogRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  // Horários do formulário em instantes; fim antes do início passa da meia-noite.
  const startMin = parseClock(start);
  const endMin = running ? null : parseClock(end);
  let startMs: number | null = null;
  let endMs: number | null = null;
  if (isDayKey(day) && startMin != null) {
    startMs = zonedTime(day, startMin, timeZone);
    if (endMin != null) endMs = zonedTime(endMin <= startMin ? addDays(day, 1) : day, endMin, timeZone);
  }
  const durationMin = startMs != null && endMs != null ? (endMs - startMs) / 60_000 : null;
  const crossesMidnight = startMin != null && endMin != null && endMin <= startMin;

  const startTimer = useMutation({
    mutationFn: async (jiraIssueKey: string) => {
      const res = await api.POST("/timer/start", { body: { jiraIssueKey } });
      if (!res.data) {
        const err = res.error as { message?: string } | undefined;
        throw new Error(err?.message ?? `A API respondeu ${res.response.status}.`);
      }
      return res.data;
    },
    onSuccess: (data) => {
      queryClient.setQueryData<TimerState>(TIMER_QUERY_KEY, data);
      onClose();
    },
    onError: (e) => setError(e.message),
  });

  const busy =
    mutations.create.isPending || mutations.update.isPending || mutations.remove.isPending || startTimer.isPending;

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    if (startMs == null) return setError("Informe o dia e o horário de início.");
    if (!running && (endMs == null || durationMin == null)) return setError("Informe o horário de fim.");
    if (durationMin != null && durationMin > 24 * 60) return setError("Um bloco dura no máximo 24 horas.");
    if (kind === "issue" && !issue) return setError("Escolha a issue do Jira.");
    if (kind === "activity" && !activityId) return setError("Escolha a atividade.");

    try {
      if (!entry) {
        const body: NewTimeEntry = {
          startedAt: new Date(startMs).toISOString(),
          endedAt: new Date(endMs!).toISOString(),
          description,
          ...(kind === "issue" ? { jiraIssueKey: issue!.key } : { activityId }),
        };
        const created = await mutations.create.mutateAsync({ body, idempotencyKey });
        onCreated?.(created);
      } else {
        const patch: TimeEntryPatch = {};
        const optimistic: Partial<TimeEntry> = {};
        // Compara o que está escrito, não os instantes: o timer grava segundos que o formulário não mostra.
        const startChanged = day !== initial.day || start !== initial.start;
        if (startChanged) patch.startedAt = new Date(startMs).toISOString();
        if (!running && endMs != null && (startChanged || end !== initial.end)) {
          patch.endedAt = new Date(endMs).toISOString();
        }
        if (description !== entry.description) patch.description = description;
        if (kind === "issue" && issue && issue.key !== entry.jiraIssue?.key) {
          patch.jiraIssueKey = issue.key;
          optimistic.jiraIssue = { key: issue.key, summary: issue.summary, projectKey: issue.projectKey };
          optimistic.activity = undefined;
        }
        if (kind === "activity" && activityId !== entry.activity?.id) {
          patch.activityId = activityId;
          const a = activityList.find((x) => x.id === activityId);
          if (a) optimistic.activity = { id: a.id, name: a.name };
          optimistic.jiraIssue = undefined;
        }
        if (Object.keys(patch).length > 0) await mutations.update.mutateAsync({ entry, patch, optimistic });
      }
      onClose();
    } catch (err) {
      const hint =
        err instanceof EntryError && err.code === "overlap" && endMs != null
          ? overlapHint(
              entries.filter((x) => x.id !== entry?.id),
              endMs,
              timeZone,
            )
          : null;
      setError(hint ?? (err instanceof Error ? err.message : String(err)));
    }
  }

  async function onDelete() {
    if (!entry) return;
    if (!confirmDelete) {
      setConfirmDelete(true);
      return;
    }
    setError(null);
    try {
      await mutations.remove.mutateAsync(entry);
      onDeleted?.(entry);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  const title = titleOverride ?? (entry ? (locked ? "Lançamento" : "Editar lançamento") : "Novo lançamento");

  return (
    <div className="dialog-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div ref={dialogRef} className="dialog" role="dialog" aria-modal="true" aria-labelledby={titleId}>
        <h2 id={titleId}>{title}</h2>
        {intro}
        {locked && (
          <p className="muted" role="status">
            Este lançamento já foi {entry?.status === "approved" ? "aprovado" : "enviado para aprovação"} e não pode
            mudar.
          </p>
        )}
        {entry?.jiraSync && (
          <p className="entry-worklog">
            <WorklogSyncBadge api={api} entryId={entry.id} sync={entry.jiraSync} />
          </p>
        )}
        <form className="entry-form" onSubmit={onSubmit}>
          <fieldset disabled={locked || busy}>
            {activityList.length > 0 && (
              <div className="segmented" role="radiogroup" aria-label="Lançar em">
                <label className={kind === "issue" ? "segmented-on" : undefined}>
                  <input
                    type="radio"
                    name="kind"
                    value="issue"
                    checked={kind === "issue"}
                    onChange={() => setKind("issue")}
                  />
                  Issue do Jira
                </label>
                <label className={kind === "activity" ? "segmented-on" : undefined}>
                  <input
                    type="radio"
                    name="kind"
                    value="activity"
                    checked={kind === "activity"}
                    onChange={() => setKind("activity")}
                  />
                  Atividade interna
                </label>
              </div>
            )}

            {kind === "issue" ? (
              <IssuePicker
                api={api}
                value={issue}
                onChange={setIssue}
                connectHref={connectHref}
                autoFocus={!entry && !template}
              />
            ) : (
              <label className="field">
                Atividade
                <select value={activityId} onChange={(e) => setActivityId(e.target.value)}>
                  <option value="">Escolha…</option>
                  {activityList.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                    </option>
                  ))}
                </select>
              </label>
            )}

            <div className="entry-times">
              <label className="field">
                Dia
                <input type="date" value={day} onChange={(e) => setDay(e.target.value)} required />
              </label>
              <label className="field">
                Início
                <input type="time" step={300} value={start} onChange={(e) => setStart(e.target.value)} required />
              </label>
              <label className="field">
                Fim
                {running ? (
                  <input type="text" value="timer rodando" disabled />
                ) : (
                  <input type="time" step={300} value={end} onChange={(e) => setEnd(e.target.value)} required />
                )}
              </label>
            </div>
            <p className="muted entry-duration">
              {isDayKey(day) && formatLongDay(day)}
              {durationMin != null && durationMin > 0 && ` · ${formatMinutes(durationMin)}`}
              {crossesMidnight && endMin != null && ` · termina no dia seguinte às ${formatMinuteOfDay(endMin)}`}
            </p>

            <label className="field">
              Descrição
              <textarea
                value={description}
                maxLength={2000}
                rows={3}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="O que foi feito (opcional)"
              />
            </label>
          </fieldset>

          {error && (
            <p className="form-error" role="alert">
              {error}
            </p>
          )}

          <div className="dialog-actions">
            {entry && !locked && !running && (
              <button type="button" className="button button-danger" onClick={onDelete} disabled={busy}>
                {confirmDelete ? "Confirmar exclusão" : "Excluir"}
              </button>
            )}
            {entry?.jiraIssue && !running && (
              <button
                type="button"
                className="button"
                onClick={() => startTimer.mutate(entry.jiraIssue!.key)}
                disabled={busy}
              >
                ▶ Timer nesta issue
              </button>
            )}
            {entry && !running && onDuplicate && (
              <button
                type="button"
                className="button"
                onClick={() => onDuplicate(entry)}
                disabled={busy}
                title="Novo bloco com a mesma issue e descrição, logo depois deste"
              >
                Duplicar
              </button>
            )}
            {extraActions}
            <span className="spacer" />
            <button type="button" className="button" onClick={onClose}>
              {locked ? "Fechar" : "Cancelar"}
            </button>
            {!locked && (
              <button type="submit" className="button button-primary" disabled={busy}>
                {busy ? "Salvando…" : "Salvar"}
              </button>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}
