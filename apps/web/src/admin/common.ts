import { useQuery } from "@tanstack/react-query";
import type { ApiClient, ApiError } from "@timetrack/api-client";

/** Rótulos dos papéis, iguais aos do menu da pessoa. */
export const ROLE_OPTIONS = [
  { value: "member", label: "Membro" },
  { value: "manager", label: "Gestor" },
  { value: "admin", label: "Admin" },
] as const;

/**
 * Devolve `data` de uma resposta do openapi-fetch, ou lança um erro com a
 * mensagem da API (que já vem em português).
 */
export function unwrap<T>(res: { data?: T; error?: unknown; response: Response }): T {
  if (res.error !== undefined || res.data === undefined) {
    const err = res.error as Partial<ApiError> | undefined;
    throw new Error(err?.message ?? `A API respondeu ${res.response.status}`);
  }
  return res.data;
}

/** Como `unwrap`, para respostas sem corpo (204). */
export function ensureOk(res: { error?: unknown; response: Response }): void {
  if (!res.response.ok) {
    const err = res.error as Partial<ApiError> | undefined;
    throw new Error(err?.message ?? `A API respondeu ${res.response.status}`);
  }
}

export const ADMIN_KEYS = {
  activities: ["admin", "activities"] as const,
  users: ["admin", "users"] as const,
  teams: ["admin", "teams"] as const,
};

/** Pessoas da organização (só admin). Usada nas abas de pessoas e de equipes. */
export function useUsers(api: ApiClient) {
  return useQuery({
    queryKey: ADMIN_KEYS.users,
    queryFn: async () => unwrap(await api.GET("/users")).items,
  });
}
