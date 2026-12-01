import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, JiraConnection } from "@timetrack/api-client";
import { useEffect, useState } from "react";
import { api as defaultApi } from "../api/client";

const JIRA_QUERY_KEY = ["integrations", "jira"] as const;

/** Mensagens para o `?jira_error=` que a API manda quando a conexão falha. */
const ERRORS: Record<string, string> = {
  denied: "Você recusou o acesso na Atlassian. Nada foi conectado.",
  state: "O pedido de conexão venceu ou não é seu. Tente conectar de novo.",
  provider: "A Atlassian não respondeu como esperado. Tente de novo em instantes.",
  not_configured: "A integração com o Jira ainda não foi configurada pelo administrador.",
  no_site: "Sua conta Atlassian não tem acesso a nenhum site Jira.",
  multiple_sites:
    "Sua conta Atlassian enxerga mais de um site Jira. Peça ao administrador para definir JIRA_SITE_URL.",
  wrong_site: "Sua organização usa outro site Jira, e sua conta Atlassian não tem acesso a ele.",
  site_taken: "Este site Jira já está ligado a outra organização.",
  account_taken: "Esta conta Atlassian já está ligada a outra pessoa.",
  internal: "Erro interno ao conectar. Tente de novo.",
};

/** Lê e tira da URL o resultado da volta da Atlassian (`?jira=` ou `?jira_error=`). */
function useConnectResult() {
  const [result] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    return { connected: params.get("jira") === "connected", error: params.get("jira_error") };
  });
  useEffect(() => {
    if (!result.connected && !result.error) return;
    const url = new URL(window.location.href);
    url.searchParams.delete("jira");
    url.searchParams.delete("jira_error");
    window.history.replaceState(null, "", url);
  }, [result]);
  return result;
}

async function fetchConnection(api: ApiClient): Promise<JiraConnection> {
  const { data, response } = await api.GET("/integrations/jira");
  if (!data) throw new Error(`API respondeu ${response.status}`);
  return data;
}

function connectHref(conn: JiraConnection) {
  const returnTo = window.location.pathname;
  return `${conn.connectUrl}?${new URLSearchParams({ return_to: returnTo })}`;
}

export function JiraIntegration({ api = defaultApi }: { api?: ApiClient }) {
  const queryClient = useQueryClient();
  const result = useConnectResult();
  const { data: conn, error, isPending } = useQuery({
    queryKey: JIRA_QUERY_KEY,
    queryFn: () => fetchConnection(api),
    retry: false,
  });

  const verify = useMutation({
    mutationFn: async () => {
      const { data, error, response } = await api.POST("/integrations/jira/verify");
      if (!data) throw new Error(error?.message ?? `API respondeu ${response.status}`);
      return data;
    },
    onSuccess: (data) => queryClient.setQueryData(JIRA_QUERY_KEY, data),
  });
  const disconnect = useMutation({
    mutationFn: async () => {
      const { response } = await api.DELETE("/integrations/jira");
      if (!response.ok) throw new Error(`API respondeu ${response.status}`);
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: JIRA_QUERY_KEY }),
  });

  let body;
  if (isPending) {
    body = <p>Carregando…</p>;
  } else if (error) {
    body = (
      <p className="login-error" role="alert">
        Não foi possível ler a integração: {error.message}
      </p>
    );
  } else if (conn.status === "not_configured") {
    body = <p className="muted">A integração com o Jira ainda não foi configurada neste ambiente.</p>;
  } else if (conn.status === "not_connected") {
    body = (
      <>
        <p>Conecte sua conta Atlassian para lançar horas direto nas issues do Jira.</p>
        <a className="button" href={connectHref(conn)}>
          Conectar o Jira
        </a>
      </>
    );
  } else {
    const needsReauth = conn.status === "needs_reauth";
    body = (
      <>
        <p className={needsReauth ? "status-degraded" : "status-ok"}>
          {needsReauth ? "É preciso conectar de novo" : "Conectado"}
        </p>
        <p>
          {conn.account?.displayName} em{" "}
          <a href={conn.site?.url} target="_blank" rel="noreferrer">
            {conn.site?.name || conn.site?.url}
          </a>
        </p>
        {needsReauth && conn.lastError && <p className="muted">{conn.lastError}</p>}
        <div className="actions">
          {needsReauth ? (
            <a className="button" href={connectHref(conn)}>
              Conectar de novo
            </a>
          ) : (
            <button type="button" className="button" onClick={() => verify.mutate()} disabled={verify.isPending}>
              {verify.isPending ? "Testando…" : "Testar conexão"}
            </button>
          )}
          <button
            type="button"
            className="button"
            onClick={() => disconnect.mutate()}
            disabled={disconnect.isPending}
          >
            Desconectar
          </button>
        </div>
        {verify.isSuccess && verify.data.status === "connected" && <p className="status-ok">O Jira respondeu.</p>}
        {(verify.error || disconnect.error) && (
          <p className="login-error" role="alert">
            {(verify.error ?? disconnect.error)?.message}
          </p>
        )}
      </>
    );
  }

  return (
    <section className="card" aria-labelledby="jira-title">
      <h2 id="jira-title">Jira</h2>
      {result.connected && conn?.status === "connected" && <p className="status-ok">Jira conectado.</p>}
      {result.error && (
        <p className="login-error" role="alert">
          {ERRORS[result.error] ?? `Não foi possível conectar (${result.error}).`}
        </p>
      )}
      {body}
    </section>
  );
}
