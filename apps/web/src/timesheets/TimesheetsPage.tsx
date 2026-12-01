import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, Me, TeamTimesheetSummary, Timesheet } from "@timetrack/api-client";
import { useState } from "react";
import { unwrap } from "../admin/common";
import { STATUS_LABEL, addWeeks, entryTarget, entryWhen, formatMinutes, mondayOf, weekLabel } from "./week";

const KEYS = {
  mine: (week: string) => ["timesheets", "mine", week] as const,
  team: (week: string) => ["timesheets", "team", week] as const,
  member: (userId: string, week: string) => ["timesheets", "team", week, userId] as const,
};

/**
 * Aprovação semanal: a pessoa envia a própria semana; gestores (e admins)
 * revisam a semana de quem é da equipe deles e aprovam ou devolvem.
 */
export function TimesheetsPage({ api, me, today = new Date() }: { api: ApiClient; me: Me; today?: Date }) {
  const [week, setWeek] = useState(() => mondayOf(today));
  const team = useQuery({
    queryKey: KEYS.team(week),
    queryFn: async () =>
      unwrap(await api.GET("/team-timesheets", { params: { query: { weekStart: week } } })).items,
  });
  const showTeam = me.role === "admin" || (team.data?.length ?? 0) > 0;

  return (
    <>
      <nav className="week-nav" aria-label="Semana">
        <button type="button" onClick={() => setWeek(addWeeks(week, -1))}>
          ← Semana anterior
        </button>
        <strong aria-live="polite">Semana de {weekLabel(week)}</strong>
        <button type="button" onClick={() => setWeek(addWeeks(week, 1))}>
          Próxima semana →
        </button>
        {week !== mondayOf(today) && (
          <button type="button" onClick={() => setWeek(mondayOf(today))}>
            Esta semana
          </button>
        )}
      </nav>
      <MyWeek api={api} week={week} />
      {showTeam && (
        <TeamWeeks api={api} week={week} items={team.data ?? []} error={team.error} isAdmin={me.role === "admin"} />
      )}
    </>
  );
}

function StatusBadge({ status }: { status: Timesheet["status"] }) {
  return <span className={`badge badge-${status}`}>{STATUS_LABEL[status]}</span>;
}

function EntriesTable({ sheet }: { sheet: Timesheet }) {
  if (sheet.entries.length === 0) return <p className="muted">Nenhum lançamento nesta semana.</p>;
  return (
    <div className="table-wrap">
      <table className="admin-table">
        <thead>
          <tr>
            <th>Dia</th>
            <th>Horário</th>
            <th>Issue ou atividade</th>
            <th>Descrição</th>
            <th>Duração</th>
          </tr>
        </thead>
        <tbody>
          {sheet.entries.map((e) => {
            const when = entryWhen(e, sheet.timezone);
            return (
              <tr key={e.id}>
                <td>{when.day}</td>
                <td>{when.time}</td>
                <td>{entryTarget(e)}</td>
                <td>{e.description}</td>
                <td>{e.durationMin == null ? "rodando" : formatMinutes(e.durationMin)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function MyWeek({ api, week }: { api: ApiClient; week: string }) {
  const queryClient = useQueryClient();
  const sheet = useQuery({
    queryKey: KEYS.mine(week),
    queryFn: async () => unwrap(await api.GET("/timesheets/{weekStart}", { params: { path: { weekStart: week } } })),
  });
  const onDone = (data: Timesheet) => queryClient.setQueryData(KEYS.mine(week), data);
  const submit = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/timesheets/{weekStart}/submit", { params: { path: { weekStart: week } } })),
    onSuccess: onDone,
  });
  const withdraw = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/timesheets/{weekStart}/withdraw", { params: { path: { weekStart: week } } })),
    onSuccess: onDone,
  });
  const error = submit.error ?? withdraw.error;
  const s = sheet.data;

  return (
    <section className="card" aria-labelledby="my-week-title">
      <h2 id="my-week-title">Minha semana</h2>
      {sheet.isPending && <p>Carregando…</p>}
      {sheet.error && (
        <p className="form-error" role="alert">
          {sheet.error.message}
        </p>
      )}
      {s && (
        <>
          <p className="sheet-summary">
            <StatusBadge status={s.status} /> <span>Total: {formatMinutes(s.totalMin)}</span>
            {s.decidedBy && (
              <span className="muted">
                {s.status === "approved" ? "Aprovada" : "Devolvida"} por {s.decidedBy.name}
              </span>
            )}
          </p>
          {s.status === "returned" && s.comment && (
            <p className="sheet-comment" role="note">
              <strong>O que corrigir:</strong> {s.comment}
            </p>
          )}
          {s.status === "submitted" && (
            <p className="muted">Os lançamentos ficam travados até a aprovação. Cancele o envio para corrigir algo.</p>
          )}
          {s.status === "approved" && <p className="muted">Semana aprovada: os lançamentos não mudam mais.</p>}
          <EntriesTable sheet={s} />
          <div className="actions">
            {(s.status === "draft" || s.status === "returned") && (
              <button
                type="button"
                className="button"
                disabled={submit.isPending || s.entryCount === 0}
                onClick={() => submit.mutate()}
              >
                Enviar para aprovação
              </button>
            )}
            {s.status === "submitted" && (
              <button type="button" disabled={withdraw.isPending} onClick={() => withdraw.mutate()}>
                Cancelar envio
              </button>
            )}
          </div>
          {error && (
            <p className="form-error" role="alert">
              {error.message}
            </p>
          )}
        </>
      )}
    </section>
  );
}

function TeamWeeks({
  api,
  week,
  items,
  error,
  isAdmin,
}: {
  api: ApiClient;
  week: string;
  items: TeamTimesheetSummary[];
  error: Error | null;
  isAdmin: boolean;
}) {
  const [open, setOpen] = useState<string | null>(null);
  const waiting = items.filter((i) => i.status === "submitted").length;
  return (
    <section className="card" aria-labelledby="team-week-title">
      <h2 id="team-week-title">Equipe</h2>
      <p className="muted">
        {waiting === 0 ? "Nenhuma semana esperando aprovação." : `${waiting} semana(s) esperando aprovação.`}
      </p>
      {error && (
        <p className="form-error" role="alert">
          {error.message}
        </p>
      )}
      {items.length > 0 && (
        <div className="table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>Pessoa</th>
                <th>Total</th>
                <th>Situação</th>
                <th aria-label="Ações" />
              </tr>
            </thead>
            <tbody>
              {items.map((i) => (
                <tr key={i.user.id}>
                  <td>{i.user.name}</td>
                  <td>{formatMinutes(i.totalMin)}</td>
                  <td>
                    <StatusBadge status={i.status} />
                  </td>
                  <td className="actions">
                    <button
                      type="button"
                      aria-expanded={open === i.user.id}
                      onClick={() => setOpen(open === i.user.id ? null : i.user.id)}
                    >
                      {open === i.user.id ? "Fechar" : `Revisar ${i.user.name}`}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {open && <MemberWeek key={open} api={api} week={week} userId={open} isAdmin={isAdmin} />}
    </section>
  );
}

function MemberWeek({ api, week, userId, isAdmin }: { api: ApiClient; week: string; userId: string; isAdmin: boolean }) {
  const queryClient = useQueryClient();
  const [comment, setComment] = useState("");
  const path = { userId, weekStart: week };
  const sheet = useQuery({
    queryKey: KEYS.member(userId, week),
    queryFn: async () => unwrap(await api.GET("/team-timesheets/{userId}/{weekStart}", { params: { path } })),
  });
  const onDone = (data: Timesheet) => {
    queryClient.setQueryData(KEYS.member(userId, week), data);
    setComment("");
    return queryClient.invalidateQueries({ queryKey: KEYS.team(week), exact: true });
  };
  const approve = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/team-timesheets/{userId}/{weekStart}/approve", { params: { path }, body: { comment } })),
    onSuccess: onDone,
  });
  const giveBack = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/team-timesheets/{userId}/{weekStart}/return", { params: { path }, body: { comment } })),
    onSuccess: onDone,
  });
  const error = approve.error ?? giveBack.error ?? sheet.error;
  const s = sheet.data;

  return (
    <article className="team" aria-label={s ? `Semana de ${s.user.name}` : "Semana"}>
      {sheet.isPending && <p>Carregando…</p>}
      {s && (
        <>
          <h3>
            {s.user.name} · {formatMinutes(s.totalMin)} <StatusBadge status={s.status} />
          </h3>
          {s.comment && <p className="sheet-comment">Comentário: {s.comment}</p>}
          <EntriesTable sheet={s} />
          {(s.status === "submitted" || (s.status === "approved" && isAdmin)) && (
            <form className="decision" onSubmit={(e) => e.preventDefault()}>
              <label>
                Comentário {s.status === "submitted" ? "(obrigatório para devolver)" : "(motivo da devolução)"}
                <textarea value={comment} maxLength={2000} rows={2} onChange={(e) => setComment(e.target.value)} />
              </label>
              <div className="actions">
                {s.status === "submitted" && (
                  <button type="button" className="button" disabled={approve.isPending} onClick={() => approve.mutate()}>
                    Aprovar semana
                  </button>
                )}
                <button
                  type="button"
                  disabled={giveBack.isPending || comment.trim() === ""}
                  onClick={() => giveBack.mutate()}
                >
                  Devolver para correção
                </button>
              </div>
            </form>
          )}
        </>
      )}
      {error && (
        <p className="form-error" role="alert">
          {error.message}
        </p>
      )}
    </article>
  );
}
