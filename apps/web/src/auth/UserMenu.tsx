import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { Me, Role } from "@timetrack/api-client";
import { SESSION_QUERY_KEY, logout } from "./session";

const ROLE_LABEL: Record<Role, string> = {
  member: "Membro",
  manager: "Gestor",
  admin: "Admin",
};

export function UserMenu({ me, fetchImpl }: { me: Me; fetchImpl?: typeof fetch }) {
  const queryClient = useQueryClient();
  const signOut = useMutation({
    mutationFn: () => logout(me.csrfToken, fetchImpl),
    onSuccess: () => queryClient.setQueryData(SESSION_QUERY_KEY, null),
  });

  return (
    <div className="user-menu">
      <span>
        <strong>{me.name}</strong> · {ROLE_LABEL[me.role]} · {me.organization.name}
      </span>
      <button type="button" onClick={() => signOut.mutate()} disabled={signOut.isPending}>
        Sair
      </button>
      {signOut.error && <span className="login-error">{signOut.error.message}</span>}
    </div>
  );
}
