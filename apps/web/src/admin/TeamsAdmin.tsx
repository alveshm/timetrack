import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, Team, User } from "@timetrack/api-client";
import { useState, type FormEvent } from "react";
import { ADMIN_KEYS, ensureOk, unwrap, useUsers } from "./common";

export function TeamsAdmin({ api }: { api: ApiClient }) {
  const queryClient = useQueryClient();
  const list = useQuery({
    queryKey: ADMIN_KEYS.teams,
    queryFn: async () => unwrap(await api.GET("/teams")).items,
  });
  const users = useUsers(api);
  const invalidate = () => queryClient.invalidateQueries({ queryKey: ADMIN_KEYS.teams });

  const [name, setName] = useState("");
  const create = useMutation({
    mutationFn: async () => unwrap(await api.POST("/teams", { body: { name } })),
    onSuccess: () => {
      setName("");
      return invalidate();
    },
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate();
  };

  return (
    <section className="card" aria-labelledby="teams-title">
      <h2 id="teams-title">Equipes</h2>
      <p className="muted">Gestores de uma equipe veem e aprovam as horas dos membros dela.</p>
      <form className="inline-form" onSubmit={onSubmit}>
        <label>
          Nome da equipe
          <input value={name} onChange={(e) => setName(e.target.value)} required maxLength={120} />
        </label>
        <button type="submit" className="button" disabled={create.isPending}>
          Criar equipe
        </button>
      </form>
      {create.error && <p className="form-error" role="alert">{create.error.message}</p>}

      {list.isPending && <p>Carregando…</p>}
      {list.error && <p className="form-error" role="alert">{list.error.message}</p>}
      {list.data && list.data.length === 0 && <p className="muted">Nenhuma equipe criada.</p>}
      {list.data?.map((t) => (
        <TeamCard key={t.id} api={api} team={t} users={users.data ?? []} onChanged={invalidate} />
      ))}
    </section>
  );
}

function TeamCard({
  api,
  team,
  users,
  onChanged,
}: {
  api: ApiClient;
  team: Team;
  users: User[];
  onChanged: () => Promise<void>;
}) {
  const path = { teamId: team.id };
  const [name, setName] = useState(team.name);
  const [newMember, setNewMember] = useState("");
  const [newIsManager, setNewIsManager] = useState(false);

  const mutation = useMutation({
    mutationFn: async (action: () => Promise<void>) => action(),
    onSettled: onChanged,
  });
  const run = (action: () => Promise<void>) => mutation.mutate(action);

  const rename = () =>
    run(async () => {
      unwrap(await api.PATCH("/teams/{teamId}", { params: { path }, body: { name } }));
    });
  const remove = () =>
    run(async () => {
      ensureOk(await api.DELETE("/teams/{teamId}", { params: { path } }));
    });
  const putMember = (userId: string, isManager: boolean) =>
    run(async () => {
      unwrap(
        await api.PUT("/teams/{teamId}/members/{userId}", {
          params: { path: { ...path, userId } },
          body: { isManager },
        }),
      );
    });
  const removeMember = (userId: string) =>
    run(async () => {
      unwrap(await api.DELETE("/teams/{teamId}/members/{userId}", { params: { path: { ...path, userId } } }));
    });

  const memberIds = new Set(team.members.map((m) => m.userId));
  const candidates = users.filter((u) => u.active && !memberIds.has(u.id));

  const onAdd = (e: FormEvent) => {
    e.preventDefault();
    if (!newMember) return;
    putMember(newMember, newIsManager);
    setNewMember("");
    setNewIsManager(false);
  };

  return (
    <article className="team" aria-label={`Equipe ${team.name}`}>
      <div className="team-header">
        <form
          className="inline-form"
          onSubmit={(e) => {
            e.preventDefault();
            rename();
          }}
        >
          <input aria-label={`Nome da equipe ${team.name}`} value={name} onChange={(e) => setName(e.target.value)} required />
          {name !== team.name && <button type="submit">Salvar nome</button>}
        </form>
        <button type="button" onClick={remove}>
          Apagar equipe
        </button>
      </div>
      {mutation.error && <p className="form-error" role="alert">{mutation.error.message}</p>}
      {team.members.length === 0 ? (
        <p className="muted">Sem membros.</p>
      ) : (
        <ul className="members">
          {team.members.map((m) => (
            <li key={m.userId}>
              <span>
                {m.name} <span className="muted">{m.email}</span>
              </span>
              <label className="checkbox">
                <input
                  type="checkbox"
                  checked={m.isManager}
                  onChange={(e) => putMember(m.userId, e.target.checked)}
                />
                Gestor
              </label>
              <button type="button" onClick={() => removeMember(m.userId)}>
                Remover
              </button>
            </li>
          ))}
        </ul>
      )}
      <form className="inline-form" onSubmit={onAdd}>
        <select aria-label={`Pessoa para a equipe ${team.name}`} value={newMember} onChange={(e) => setNewMember(e.target.value)}>
          <option value="">Escolha uma pessoa…</option>
          {candidates.map((u) => (
            <option key={u.id} value={u.id}>
              {u.name} ({u.email})
            </option>
          ))}
        </select>
        <label className="checkbox">
          <input type="checkbox" checked={newIsManager} onChange={(e) => setNewIsManager(e.target.checked)} />
          Gestor
        </label>
        <button type="submit" disabled={!newMember}>
          Adicionar
        </button>
      </form>
    </article>
  );
}
