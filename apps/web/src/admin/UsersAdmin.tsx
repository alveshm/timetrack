import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, Role, User } from "@timetrack/api-client";
import { useState, type FormEvent } from "react";
import { ADMIN_KEYS, ROLE_OPTIONS, unwrap, useUsers } from "./common";

type Patch = { id: string; role?: Role; active?: boolean; timezone?: string };

export function UsersAdmin({ api, meId }: { api: ApiClient; meId: string }) {
  const queryClient = useQueryClient();
  const list = useUsers(api);
  const invalidate = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ADMIN_KEYS.users }),
      queryClient.invalidateQueries({ queryKey: ADMIN_KEYS.teams }),
    ]);

  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [role, setRole] = useState<Role>("member");
  const create = useMutation({
    mutationFn: async () => unwrap(await api.POST("/users", { body: { email, name, role } })),
    onSuccess: () => {
      setEmail("");
      setName("");
      setRole("member");
      return invalidate();
    },
  });
  const update = useMutation({
    mutationFn: async ({ id, ...body }: Patch) =>
      unwrap(await api.PATCH("/users/{userId}", { params: { path: { userId: id } }, body })),
    onSettled: invalidate,
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate();
  };

  return (
    <section className="card" aria-labelledby="users-title">
      <h2 id="users-title">Pessoas</h2>
      <p className="muted">
        Quem entra com a conta Microsoft é cadastrado sozinho. Cadastre antes para já definir o papel; o login liga a
        conta pelo e-mail.
      </p>
      <form className="inline-form" onSubmit={onSubmit}>
        <label>
          E-mail
          <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} required />
        </label>
        <label>
          Nome
          <input value={name} onChange={(e) => setName(e.target.value)} required maxLength={200} />
        </label>
        <label>
          Papel
          <select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {ROLE_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
        <button type="submit" className="button" disabled={create.isPending}>
          Cadastrar pessoa
        </button>
      </form>
      {create.error && <p className="form-error" role="alert">{create.error.message}</p>}
      {update.error && <p className="form-error" role="alert">{update.error.message}</p>}

      {list.isPending && <p>Carregando…</p>}
      {list.error && <p className="form-error" role="alert">{list.error.message}</p>}
      {list.data && (
        <div className="table-wrap">
          <table className="admin-table">
            <thead>
              <tr>
                <th>Pessoa</th>
                <th>Papel</th>
                <th>Fuso</th>
                <th>Situação</th>
                <th aria-label="Ações" />
              </tr>
            </thead>
            <tbody>
              {list.data.map((u) => (
                <UserRow key={u.id} user={u} isMe={u.id === meId} onChange={(p) => update.mutate({ id: u.id, ...p })} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function UserRow({ user, isMe, onChange }: { user: User; isMe: boolean; onChange: (p: Omit<Patch, "id">) => void }) {
  const [timezone, setTimezone] = useState(user.timezone);
  return (
    <tr className={user.active ? undefined : "inactive"}>
      <td>
        <strong>{user.name}</strong>
        {isMe && " (você)"}
        <br />
        <span className="muted">{user.email}</span>
      </td>
      <td>
        <select
          aria-label={`Papel de ${user.name}`}
          value={user.role}
          disabled={isMe}
          onChange={(e) => onChange({ role: e.target.value as Role })}
        >
          {ROLE_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </td>
      <td>
        <input
          aria-label={`Fuso de ${user.name}`}
          value={timezone}
          onChange={(e) => setTimezone(e.target.value)}
          onBlur={() => timezone !== user.timezone && onChange({ timezone })}
        />
      </td>
      <td>{!user.active ? "Desativada" : user.linked ? "Ativa" : "Ainda não entrou"}</td>
      <td className="actions">
        {!isMe && (
          <button type="button" onClick={() => onChange({ active: !user.active })}>
            {user.active ? "Desativar" : "Reativar"}
          </button>
        )}
      </td>
    </tr>
  );
}
