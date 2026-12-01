import { createApiClient, csrfMiddleware } from "@timetrack/api-client";

let csrfToken: string | undefined;

/** Guarda o token anti-CSRF da sessão atual (lido de `GET /me`). */
export function setCsrfToken(token: string | undefined) {
  csrfToken = token;
}

export function getCsrfToken() {
  return csrfToken;
}

export const api = createApiClient();
api.use(csrfMiddleware(getCsrfToken));
