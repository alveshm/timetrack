import createClient, { type ClientOptions } from "openapi-fetch";
import type { components, paths } from "./schema.gen";

export type { components, paths };

export type Health = components["schemas"]["Health"];
export type HealthStatus = components["schemas"]["HealthStatus"];
export type Version = components["schemas"]["Version"];
export type ApiError = components["schemas"]["Error"];

/**
 * Cria um cliente tipado da API. Por padrão aponta para `/api/v1`, que o Vite
 * encaminha para a API Go em desenvolvimento.
 */
export function createApiClient(options: ClientOptions = {}) {
  return createClient<paths>({ baseUrl: "/api/v1", credentials: "include", ...options });
}

export type ApiClient = ReturnType<typeof createApiClient>;
