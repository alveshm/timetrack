import { useQuery } from "@tanstack/react-query";
import { CSRF_HEADER, type ApiClient, type Me } from "@timetrack/api-client";
import { setCsrfToken } from "../api/client";

export const SESSION_QUERY_KEY = ["session"] as const;

/** Rotas de login da API. Ficam fora do contrato OpenAPI (ver docs/login.md). */
export const METHODS_URL = "/api/v1/auth/methods";
export const LOGIN_URL = "/api/v1/auth/login";
export const SIGNUP_URL = "/api/v1/auth/signup";
export const PASSWORD_LOGIN_URL = "/api/v1/auth/password-login";
export const LOGOUT_URL = "/api/v1/auth/logout";

/** Jeitos de entrar ligados na API. */
export interface AuthMethods {
  microsoft: boolean;
  password: boolean;
  signup: boolean;
  /** Domínios aceitos no cadastro; vazio aceita qualquer um. */
  signupDomains: string[];
}

export async function fetchMethods(fetchImpl: typeof fetch = fetch): Promise<AuthMethods> {
  const res = await fetchImpl(METHODS_URL, { credentials: "include" });
  if (!res.ok) {
    throw new Error(`API respondeu ${res.status}`);
  }
  return res.json();
}

/** Erro devolvido pelas rotas de login, com o código da API (por exemplo `email_taken`). */
export class AuthError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly status: number,
  ) {
    super(message);
  }
}

async function postJSON(url: string, body: unknown, fetchImpl: typeof fetch) {
  const res = await fetchImpl(url, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (res.ok) return;
  let code = "internal";
  let message = "Não foi possível falar com a API. Tente de novo em instantes.";
  try {
    const data = (await res.json()) as { code?: string; message?: string };
    if (data.code) code = data.code;
    if (data.message && code !== "internal") message = data.message;
  } catch {
    // Corpo sem JSON (por exemplo, um 502 do proxy): fica a mensagem genérica.
  }
  throw new AuthError(message.charAt(0).toUpperCase() + message.slice(1) + ".", code, res.status);
}

/** Entra com e-mail e senha; a API grava o cookie de sessão. */
export function passwordLogin(email: string, password: string, fetchImpl: typeof fetch = fetch) {
  return postJSON(PASSWORD_LOGIN_URL, { email, password }, fetchImpl);
}

/** Cria a conta com e-mail e senha e já entra com ela. */
export function signup(name: string, email: string, password: string, fetchImpl: typeof fetch = fetch) {
  return postJSON(SIGNUP_URL, { name, email, password }, fetchImpl);
}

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
  email_taken: "Seu e-mail já está ligado a outra conta. Fale com um administrador.",
  state: "O login expirou ou foi aberto em outra aba. Tente de novo.",
  expired: "O login expirou. Tente de novo.",
  tenant: "Essa conta Microsoft não é da organização.",
};

/** Mensagem para o código em `?login_error=` que a API manda quando o login falha. */
export function loginErrorMessage(code: string | null): string | undefined {
  if (!code) return undefined;
  return LOGIN_ERRORS[code] ?? "Não foi possível entrar. Tente de novo em instantes.";
}
