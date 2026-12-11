import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, OutlookConnection } from "@timetrack/api-client";
import { useEffect, useState } from "react";
import { api as defaultApi } from "../api/client";
import { SUGGESTIONS_KEY } from "../calendar/suggestions";

const OUTLOOK_QUERY_KEY = ["integrations", "outlook"] as const;

/** Mensagens para o `?outlook_error=` que a API manda quando a conexão falha. */
const ERRORS: Record<string, string> = {
  denied: "Você recusou o acesso na Microsoft. Nada foi conectado.",
  state: "O pedido de conexão venceu ou não é seu. Tente conectar de novo.",
  provider: "A Microsoft não respondeu como esperado. Tente de novo em instantes.",
  not_configured: "A agenda do Outlook ainda não foi configurada pelo administrador.",
  internal: "Erro interno ao conectar. Tente de novo.",
};

/** Lê e tira da URL o resultado da volta da Microsoft (`?outlook=` ou `?outlook_error=`). */
function useConnectResult() {
  const [result] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    return { connected: params.get("outlook") === "connected", error: params.get("outlook_error") };
  });
  useEffect(() => {
    if (!result.connected && !result.error) return;
    const url = new URL(window.location.href);
    url.searchParams.delete("outlook");
    url.searchParams.delete("outlook_error");
    window.history.replaceState(null, "", url);
  }, [result]);
  return result;
}

function connectHref(conn: OutlookConnection) {
  return `${conn.connectUrl}?${new URLSearchParams({ return_to: window.location.pathname })}`;
}

function formatWhen(iso: string) {
  return new Intl.DateTimeFormat("pt-BR", { dateStyle: "short", timeStyle: "short" }).format(new Date(iso));
}

/**
 * Cartão da agenda do Outlook: conectar a conta Microsoft (à parte do login,
 * como o Jira), ver quando a agenda foi lida e pedir uma leitura agora.
 */
export function OutlookIntegration({ api = defaultApi }: { api?: ApiClient }) {
  const queryClient = useQueryClient();
  const result = useConnectResult();
  const {
    data: conn,
    error,
    isPending,
  } = useQuery({
    queryKey: OUTLOOK_QUERY_KEY,
    queryFn: async () => {
      const { data, response } = await api.GET("/integrations/outlook");
      if (!data) throw new Error(`API respondeu ${response.status}`);
      return data;
    },
    retry: false,
  });

  const sync = useMutation({
    mutationFn: async () => {
      const { data, error, response } = await api.POST("/integrations/outlook/sync");
      if (!data) throw new Error(error?.message ?? `API respondeu ${response.status}`);
      return data;
    },
    onSuccess: (data) => {
      queryClient.setQueryData(OUTLOOK_QUERY_KEY, data);
      // O worker lê em segundos: busca as sugestões de novo logo depois.
      window.setTimeout(() => void queryClient.invalidateQueries({ queryKey: SUGGESTIONS_KEY }), 5_000);
    },
  });
  const disconnect = useMutation({
    mutationFn: async () => {
      const { response } = await api.DELETE("/integrations/outlook");
      if (!response.ok) throw new Error(`API respondeu ${response.status}`);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: OUTLOOK_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: SUGGESTIONS_KEY });
    },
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
    body = <p className="muted">A agenda do Outlook ainda não foi configurada neste ambiente.</p>;
  } else if (conn.status === "not_connected") {
    body = (
      <>
        <p>
          Conecte sua conta Microsoft para ver suas reuniões do Outlook como sugestões tracejadas no calendário. O
          sistema só lê a agenda.
        </p>
        <a className="button" href={connectHref(conn)}>
          Conectar o Outlook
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
          {conn.account?.displayName}
          {conn.account?.email && ` (${conn.account.email})`}
        </p>
        {!needsReauth && (
          <p className="muted">
            {conn.lastSyncedAt ? `Agenda lida em ${formatWhen(conn.lastSyncedAt)}. ` : "Lendo a agenda pela primeira vez… "}
            {conn.notifications
              ? "Reuniões novas aparecem em cerca de um minuto."
              : "Reuniões novas aparecem em alguns minutos."}
          </p>
        )}
        {conn.lastError && <p className="muted">{conn.lastError}</p>}
        <div className="actions">
          {needsReauth ? (
            <a className="button" href={connectHref(conn)}>
              Conectar de novo
            </a>
          ) : (
            <button type="button" className="button" onClick={() => sync.mutate()} disabled={sync.isPending}>
              {sync.isPending ? "Pedindo…" : "Sincronizar agora"}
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
        {sync.isSuccess && <p className="status-ok">Leitura pedida. As reuniões aparecem em instantes.</p>}
        {(sync.error || disconnect.error) && (
          <p className="login-error" role="alert">
            {(sync.error ?? disconnect.error)?.message}
          </p>
        )}
      </>
    );
  }

  return (
    <section className="card" aria-labelledby="outlook-title">
      <h2 id="outlook-title">Agenda do Outlook</h2>
      {result.connected && conn?.status === "connected" && <p className="status-ok">Outlook conectado.</p>}
      {result.error && (
        <p className="login-error" role="alert">
          {ERRORS[result.error] ?? `Não foi possível conectar (${result.error}).`}
        </p>
      )}
      {body}
    </section>
  );
}
