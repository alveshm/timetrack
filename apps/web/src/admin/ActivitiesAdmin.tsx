import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { Activity, ApiClient } from "@timetrack/api-client";
import { useState, type FormEvent } from "react";
import { ADMIN_KEYS, unwrap } from "./common";

type Patch = { id: string; name?: string; billable?: boolean; active?: boolean };

export function ActivitiesAdmin({ api }: { api: ApiClient }) {
  const queryClient = useQueryClient();
  const list = useQuery({
    queryKey: ADMIN_KEYS.activities,
    queryFn: async () => unwrap(await api.GET("/activities", { params: { query: { includeInactive: true } } })).items,
  });
  const invalidate = () => queryClient.invalidateQueries({ queryKey: ADMIN_KEYS.activities });

  const [name, setName] = useState("");
  const [billable, setBillable] = useState(false);
  const create = useMutation({
    mutationFn: async () => unwrap(await api.POST("/activities", { body: { name, billable } })),
    onSuccess: () => {
      setName("");
      setBillable(false);
      return invalidate();
    },
  });
  const update = useMutation({
    mutationFn: async ({ id, ...body }: Patch) =>
      unwrap(await api.PATCH("/activities/{activityId}", { params: { path: { activityId: id } }, body })),
    onSettled: invalidate,
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate();
  };

  return (
    <section className="card" aria-labelledby="activities-title">
      <h2 id="activities-title">Atividades internas</h2>
      <p className="muted">Para trabalho sem issue no Jira, como reunião interna ou treinamento.</p>
      <form className="inline-form" onSubmit={onSubmit}>
        <label>
          Nome
          <input value={name} onChange={(e) => setName(e.target.value)} required maxLength={120} />
        </label>
        <label className="checkbox">
          <input type="checkbox" checked={billable} onChange={(e) => setBillable(e.target.checked)} />
          Cobrável
        </label>
        <button type="submit" className="button" disabled={create.isPending}>
          Adicionar atividade
        </button>
      </form>
      {create.error && <p className="form-error" role="alert">{create.error.message}</p>}
      {update.error && <p className="form-error" role="alert">{update.error.message}</p>}

      {list.isPending && <p>Carregando…</p>}
      {list.error && <p className="form-error" role="alert">{list.error.message}</p>}
      {list.data && list.data.length === 0 && <p className="muted">Nenhuma atividade cadastrada.</p>}
      {list.data && list.data.length > 0 && (
        <div className="table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>Nome</th>
                <th>Cobrável</th>
                <th>Situação</th>
                <th aria-label="Ações" />
              </tr>
            </thead>
            <tbody>
              {list.data.map((a) => (
                <ActivityRow key={a.id} activity={a} onChange={(p) => update.mutate({ id: a.id, ...p })} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function ActivityRow({ activity, onChange }: { activity: Activity; onChange: (p: Omit<Patch, "id">) => void }) {
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(activity.name);
  return (
    <tr className={activity.active ? undefined : "inactive"}>
      <td>
        {editing ? (
          <form
            className="inline-form"
            onSubmit={(e) => {
              e.preventDefault();
              onChange({ name });
              setEditing(false);
            }}
          >
            <input aria-label="Novo nome" value={name} onChange={(e) => setName(e.target.value)} required maxLength={120} />
            <button type="submit">Salvar</button>
          </form>
        ) : (
          activity.name
        )}
      </td>
      <td>
        <input
          type="checkbox"
          aria-label={`${activity.name} é cobrável`}
          checked={activity.billable}
          onChange={(e) => onChange({ billable: e.target.checked })}
        />
      </td>
      <td>{activity.active ? "Ativa" : "Desativada"}</td>
      <td className="actions">
        {!editing && (
          <button type="button" onClick={() => setEditing(true)}>
            Renomear
          </button>
        )}
        <button type="button" onClick={() => onChange({ active: !activity.active })}>
          {activity.active ? "Desativar" : "Reativar"}
        </button>
      </td>
    </tr>
  );
}
