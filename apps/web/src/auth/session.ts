import { useQuery } from "@tanstack/react-query";
import { CSRF_HEADER, type ApiClient, type Me } from "@timetrack/api-client";
import { setCsrfToken } from "../api/client";

export const SESSION_QUERY_KEY = ["session"] as const;

/** Rotas de login da API, fora do contrato (são navegação, não chamadas da SPA). */
export const LOGIN_URL = "/api/v1/auth/login";
export const LOGOUT_URL = "/api/v1/auth/logout";

/** Lê a pessoa logada. `null` quando não há sessão (401). */
export async function fetchSession(api: ApiClient): Promise<Me | null> {
  const { data, response } = await api.GET("/me");
  if (response.status === 401) {
    setCsrfToken(undefined);
    return null;
  }
  if (!data) {
    throw new Error(`API respondeu ${response.status}`);
  }
  setCsrfToken(data.csrfToken);
  return data;
}

export function useSession(api: ApiClient) {
  return useQuery({
    queryKey: SESSION_QUERY_KEY,
    queryFn: () => fetchSession(api),
    retry: false,
    staleTime: 5 * 60_000,
  });
}

/** Endereço que começa o login e volta para a página atual. */
export function loginHref(returnTo: string) {
  return `${LOGIN_URL}?${new URLSearchParams({ return_to: returnTo })}`;
}

/** Encerra a sessão na API. */
export async function logout(csrfToken: string, fetchImpl: typeof fetch = fetch) {
  const res = await fetchImpl(LOGOUT_URL, {
    method: "POST",
    credentials: "include",
    headers: { [CSRF_HEADER]: csrfToken },
  });
  if (!res.ok) {
    throw new Error(`Não foi possível sair (${res.status})`);
  }
  setCsrfToken(undefined);
}

const LOGIN_ERRORS: Record<string, string> = {
  denied: "O login foi cancelado na Microsoft.",
  inactive: "Sua conta está desativada. Fale com um administrador.",
  email_taken: "Seu e-mail já está ligado a outra conta Microsoft. Fale com um administrador.",
  state: "O login expirou ou foi aberto em outra aba. Tente de novo.",
  expired: "O login expirou. Tente de novo.",
  tenant: "Essa conta Microsoft não é da organização.",
};

/** Mensagem para o código em `?login_error=` que a API manda quando o login falha. */
export function loginErrorMessage(code: string | null): string | undefined {
  if (!code) return undefined;
  return LOGIN_ERRORS[code] ?? "Não foi possível entrar. Tente de novo em instantes.";
}
