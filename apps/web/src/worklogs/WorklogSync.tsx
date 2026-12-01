import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, JiraWorklogFailure, JiraWorklogSummary, JiraWorklogSync } from "@timetrack/api-client";
import { api as defaultApi } from "../api/client";

/**
 * Envio de horas ao Jira (M13). Cada bloco numa issue vira um worklog com a
 * conta de quem lançou; o worker envia em segundos. Aqui ficam o selo de cada
 * bloco (para o calendário) e o resumo da página inicial.
 */

export const WORKLOG_SUMMARY_KEY = ["integrations", "jira", "worklogs"] as const;

/** O que dizer para cada motivo de envio parado. */
const REASONS: Record<string, string> = {
  not_configured: "a integração com o Jira não está configurada",
  not_connected: "conecte o Jira; o envio volta sozinho depois",
  needs_reauth: "conecte o Jira de novo; o envio volta sozinho depois",
  issue_not_found: "a issue não existe mais ou você perdeu o acesso a ela",
  forbidden: "o Jira não deixa você registrar horas nesta issue",
  rejected: "o Jira recusou o worklog",
  too_short: "o Jira não aceita menos de 1 minuto",
  jira_unavailable: "o Jira não respondeu",
};

export function worklogReason(code?: string, error?: string) {
  return (code && REASONS[code]) || error || "erro desconhecido";
}

async function retry(api: ApiClient, entryId: string) {
  const { data, error, response } = await api.POST("/time-entries/{id}/jira-sync", {
    params: { path: { id: entryId } },
  });
  if (!data) throw new Error(error?.message ?? `API respondeu ${response.status}`);
  return data;
}

function useRetry(api: ApiClient) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (entryId: string) => retry(api, entryId),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: WORKLOG_SUMMARY_KEY }),
  });
}

/**
 * Selo de envio de um bloco ao Jira, com o botão de reenviar quando parou.
 * Não mostra nada em blocos sem worklog (atividade interna, timer rodando).
 */
export function WorklogSyncBadge({
  entryId,
  sync,
  api = defaultApi,
  onRetried,
}: {
  entryId: string;
  sync?: JiraWorklogSync;
  api?: ApiClient;
  onRetried?: (sync: JiraWorklogSync) => void;
}) {
  const again = useRetry(api);
  if (!sync) return null;
  const current = again.data ?? sync;
  if (current.status === "synced") {
    return (
      <span className="worklog-badge worklog-synced" title="O Jira tem este bloco">
        No Jira
      </span>
    );
  }
  if (current.status === "pending") {
    const retrying = current.errorCode === "jira_unavailable";
    return (
      <span className="worklog-badge worklog-pending" title={retrying ? worklogReason(current.errorCode) : undefined}>
        {retrying ? "Tentando de novo…" : "Enviando ao Jira…"}
      </span>
    );
  }
  return (
    <span className="worklog-badge worklog-failed" role="status">
      Não foi ao Jira: {worklogReason(current.errorCode, current.error)}
      <button
        type="button"
        className="link-button"
        disabled={again.isPending}
        onClick={() => again.mutate(entryId, { onSuccess: (s) => onRetried?.(s) })}
      >
        {again.isPending ? "Reenviando…" : "Reenviar"}
      </button>
    </span>
  );
}

async function fetchSummary(api: ApiClient): Promise<JiraWorklogSummary> {
  const { data, response } = await api.GET("/integrations/jira/worklogs");
  if (!data) throw new Error(`API respondeu ${response.status}`);
  return data;
}

const dateTime = new Intl.DateTimeFormat("pt-BR", { dateStyle: "short", timeStyle: "short" });

function FailureRow({ item, api }: { item: JiraWorklogFailure; api: ApiClient }) {
  const again = useRetry(api);
  return (
    <li>
      <strong>{item.jiraIssue?.key ?? "Issue"}</strong> {dateTime.format(new Date(item.startedAt))} ·{" "}
      {item.durationMin} min{item.deleted ? " (apagado; o worklog continua no Jira)" : ""}
      <br />
      <span className="muted">{worklogReason(item.errorCode, item.error)}</span>{" "}
      <button type="button" className="link-button" disabled={again.isPending} onClick={() => again.mutate(item.entryId)}>
        {again.isPending ? "Reenviando…" : "Reenviar"}
      </button>
      {again.error && (
        <span className="login-error" role="alert">
          {" "}
          {again.error.message}
        </span>
      )}
    </li>
  );
}

/** Resumo dos envios da pessoa ao Jira, com os parados para reenviar. */
export function WorklogSummaryCard({ api = defaultApi }: { api?: ApiClient }) {
  const { data, error } = useQuery({
    queryKey: WORKLOG_SUMMARY_KEY,
    queryFn: () => fetchSummary(api),
    // Pendentes saem em segundos: atualiza enquanto houver algum.
    refetchInterval: (q) => (q.state.data?.pending ? 5000 : false),
    retry: false,
  });
  if (error) {
    return (
      <section className="card" aria-labelledby="worklogs-title">
        <h2 id="worklogs-title">Horas no Jira</h2>
        <p className="login-error" role="alert">
          Não foi possível ler os envios: {error.message}
        </p>
      </section>
    );
  }
  if (!data || data.pending + data.synced + data.failed === 0) return null;
  return (
    <section className="card" aria-labelledby="worklogs-title">
      <h2 id="worklogs-title">Horas no Jira</h2>
      <p>
        <span className="status-ok">{data.synced} no Jira</span>
        {data.pending > 0 && <> · {data.pending} enviando</>}
        {data.failed > 0 && <span className="status-degraded"> · {data.failed} parados</span>}
      </p>
      {data.failedItems.length > 0 && (
        <ul className="worklog-failures">
          {data.failedItems.map((item) => (
            <FailureRow key={item.entryId} item={item} api={api} />
          ))}
        </ul>
      )}
    </section>
  );
}
