import type { ApiClient, JiraIssue } from "@timetrack/api-client";
import { useState } from "react";
import { api as defaultApi } from "../api/client";
import { IssuePicker } from "./IssuePicker";

const CONNECT_PATH = "/api/v1/integrations/jira/connect";

/**
 * Cartão da tela inicial para experimentar o seletor de issues. O mesmo
 * componente entra no formulário de bloco do calendário (M11).
 */
export function IssuePickerCard({ api = defaultApi }: { api?: ApiClient }) {
  const [issue, setIssue] = useState<JiraIssue | null>(null);
  const connectHref = `${CONNECT_PATH}?${new URLSearchParams({ return_to: window.location.pathname })}`;
  return (
    <section className="card" aria-labelledby="issue-picker-title">
      <h2 id="issue-picker-title">Escolher issue</h2>
      <p className="muted">
        É assim que você vai escolher a issue de um bloco: recentes e atribuídas a você ao abrir, ou busque pela chave,
        pelo título ou colando o link.
      </p>
      <IssuePicker api={api} value={issue} onChange={setIssue} connectHref={connectHref} />
    </section>
  );
}
