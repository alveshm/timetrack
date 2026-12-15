import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { Me, Role } from "@timetrack/api-client";
import { LogOutIcon } from "../layout/icons";
import { SESSION_QUERY_KEY, logout } from "./session";

const ROLE_LABEL: Record<Role, string> = {
  member: "Membro",
  manager: "Gestor",
  admin: "Admin",
};

/** Iniciais do nome para o avatar ("Ana Souza" → "AS"). */
function initials(name: string) {
  const parts = name.trim().split(/\s+/).filter(Boolean);
  const first = parts[0]?.[0] ?? "?";
  const last = parts.length > 1 ? (parts[parts.length - 1]?.[0] ?? "") : "";
  return (first + last).toUpperCase();
}

export function UserMenu({ me, fetchImpl }: { me: Me; fetchImpl?: typeof fetch }) {
  const queryClient = useQueryClient();
  const signOut = useMutation({
    mutationFn: () => logout(me.csrfToken, fetchImpl),
    onSuccess: () => queryClient.setQueryData(SESSION_QUERY_KEY, null),
  });

  return (
    <div className="user-menu">
      <span className="avatar" aria-hidden="true">
        {initials(me.name)}
      </span>
      <span className="user-menu-text">
        <strong>{me.name}</strong>
        <span>
          {ROLE_LABEL[me.role]} · {me.organization.name}
        </span>
      </span>
      <button
        type="button"
        className="icon-button"
        onClick={() => signOut.mutate()}
        disabled={signOut.isPending}
        title="Sair"
      >
        <LogOutIcon />
        <span className="visually-hidden">Sair</span>
      </button>
      {signOut.error && <span className="login-error">{signOut.error.message}</span>}
    </div>
  );
}
