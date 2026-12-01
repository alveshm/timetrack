import { useQuery } from "@tanstack/react-query";
import type { ApiClient, Health } from "@timetrack/api-client";
import { api as defaultApi } from "./api/client";

function isHealth(value: unknown): value is Health {
  return typeof value === "object" && value !== null && "status" in value && "checks" in value;
}

async function fetchStatus(api: ApiClient) {
  const [health, version] = await Promise.all([api.GET("/health"), api.GET("/version")]);
  // O 503 também traz um corpo Health. Qualquer outra resposta sem esse corpo
  // (por exemplo, um 502 do proxy em texto) é tratada como API fora do ar.
  const healthBody = health.data ?? (isHealth(health.error) ? health.error : undefined);
  if (!healthBody) {
    throw new Error(`API respondeu ${health.response.status}`);
  }
  return { health: healthBody, version: version.data };
}

export function SystemStatus({ api = defaultApi }: { api?: ApiClient }) {
  const { data, error, isPending } = useQuery({
    queryKey: ["system-status"],
    queryFn: () => fetchStatus(api),
    refetchInterval: 10_000,
    retry: false,
  });

  if (isPending) {
    return <section className="card">Verificando a API…</section>;
  }
  if (error) {
    return (
      <section className="card card-error" role="alert">
        API indisponível: {error.message}
      </section>
    );
  }

  const ok = data.health.status === "ok";
  return (
    <section className="card">
      <h2>Estado do sistema</h2>
      <p className={ok ? "status-ok" : "status-degraded"}>{ok ? "Tudo funcionando" : "Serviço degradado"}</p>
      <ul>
        {Object.entries(data.health.checks).map(([name, check]) => (
          <li key={name}>
            <strong>{name}</strong>: {check.status}
            {check.latencyMs !== undefined && ` (${check.latencyMs} ms)`}
            {check.error && ` · ${check.error}`}
          </li>
        ))}
      </ul>
      {data.version && (
        <p className="muted">
          API {data.version.version} · {data.version.commit}
        </p>
      )}
    </section>
  );
}
