import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  ApiClient,
  JiraCreateError,
  JiraIssue,
  JiraIssueCreated,
  JiraProject,
  TimerState,
} from "@timetrack/api-client";
import { type FormEvent, useEffect, useId, useState } from "react";
import { TIMER_QUERY_KEY } from "../timer/timerState";

/** Onde fica o último projeto usado, para vir escolhido na próxima vez. */
export const LAST_PROJECT_KEY = "timetrack.jira.lastProject";

const ERRORS: Record<string, string> = {
  jira_not_configured: "A integração com o Jira ainda não foi configurada neste ambiente.",
  jira_not_connected: "Conecte o Jira para criar issues.",
  jira_needs_reauth: "Conecte o Jira de novo para criar issues.",
  jira_unavailable: "O Jira não respondeu. Tente de novo em instantes.",
  jira_project_unknown: "Esse projeto ou tipo não existe mais, ou você não pode criar issues nele.",
};

type ApiError = Partial<JiraCreateError>;

class CreateError extends Error {
  constructor(
    message: string,
    readonly body: ApiError,
  ) {
    super(message);
  }
}

function readLastProject() {
  try {
    return window.localStorage.getItem(LAST_PROJECT_KEY);
  } catch {
    return null;
  }
}

function saveLastProject(key: string) {
  try {
    window.localStorage.setItem(LAST_PROJECT_KEY, key);
  } catch {
    // Sem armazenamento (aba anônima): só não lembra o projeto.
  }
}

/** Tipo padrão: Tarefa (ou Task), senão o primeiro. */
function defaultType(project: JiraProject | undefined) {
  if (!project) return "";
  return (project.issueTypes.find((t) => /^(tarefa|task)$/i.test(t.name)) ?? project.issueTypes[0])?.id ?? "";
}

export type CreateIssueResult = {
  issue: JiraIssue;
  /** Aviso para mostrar junto da issue escolhida (atribuição ou timer que falhou). */
  notice: string | null;
};

/**
 * Formulário curto para criar uma issue no Jira com a conta da pessoa:
 * projeto, tipo, resumo e descrição opcional. Com "Iniciar o timer" marcado,
 * a issue nasce com o timer rodando nela.
 */
export function CreateIssueForm({
  api,
  initialSummary,
  onCreated,
  onCancel,
}: {
  api: ApiClient;
  initialSummary: string;
  onCreated: (result: CreateIssueResult) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const queryClient = useQueryClient();
  const [projectKey, setProjectKey] = useState("");
  const [typeId, setTypeId] = useState("");
  const [summary, setSummary] = useState(initialSummary);
  const [description, setDescription] = useState("");
  const [assignToMe, setAssignToMe] = useState(true);
  const [startTimer, setStartTimer] = useState(true);

  const projects = useQuery({
    queryKey: ["jira", "projects"],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET("/jira/projects", { signal });
      if (data) return data.projects;
      const code = error?.code ?? "";
      throw new Error(ERRORS[code] ?? error?.message ?? `API respondeu ${response.status}`);
    },
    staleTime: 5 * 60_000,
    retry: false,
  });

  // Quando a lista chega: o último projeto usado (se ainda existir) e o tipo padrão.
  useEffect(() => {
    if (!projects.data || projectKey) return;
    const last = readLastProject();
    const first = projects.data.find((p) => p.key === last) ?? projects.data[0];
    if (first) {
      setProjectKey(first.key);
      setTypeId(defaultType(first));
    }
  }, [projects.data, projectKey]);

  const project = projects.data?.find((p) => p.key === projectKey);

  const create = useMutation({
    mutationFn: async (): Promise<JiraIssueCreated> => {
      const { data, error, response } = await api.POST("/jira/issues", {
        body: {
          projectKey,
          issueTypeId: typeId,
          summary: summary.trim(),
          ...(description.trim() ? { description: description.trim() } : {}),
          assignToMe,
          startTimer,
        },
      });
      if (data) return data;
      const body = (error ?? {}) as ApiError;
      throw new CreateError(ERRORS[body.code ?? ""] ?? body.message ?? `API respondeu ${response.status}`, body);
    },
    onSuccess: (data) => {
      saveLastProject(projectKey);
      if (data.timer) queryClient.setQueryData<TimerState>(TIMER_QUERY_KEY, data.timer);
      void queryClient.invalidateQueries({ queryKey: ["jira", "picker"] });
      const notes: string[] = [];
      if (assignToMe && !data.assigned) notes.push("O Jira não deixou atribuir a issue a você.");
      if (data.timerError) notes.push(`O timer não foi iniciado: ${data.timerError.message}.`);
      onCreated({ issue: data.issue, notice: notes.length ? notes.join(" ") : null });
    },
  });

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (!projectKey || !typeId || !summary.trim() || create.isPending) return;
    create.mutate();
  }

  const failure = create.error instanceof CreateError ? create.error : null;
  const busy = create.isPending;

  return (
    <form className="issue-create" onSubmit={onSubmit} aria-labelledby={`${id}-title`}>
      <h3 id={`${id}-title`}>Criar issue no Jira</h3>
      {projects.isPending ? (
        <p className="muted" role="status">
          Carregando projetos…
        </p>
      ) : projects.error ? (
        <p className="login-error" role="alert">
          {projects.error.message}
        </p>
      ) : projects.data.length === 0 ? (
        <p className="login-error" role="alert">
          Você não tem permissão para criar issues em nenhum projeto do Jira.
        </p>
      ) : (
        <div className="issue-create-row">
          <label>
            Projeto
            <select
              value={projectKey}
              onChange={(e) => {
                setProjectKey(e.target.value);
                setTypeId(defaultType(projects.data.find((p) => p.key === e.target.value)));
              }}
            >
              {projects.data.map((p) => (
                <option key={p.id} value={p.key}>
                  {p.name} ({p.key})
                </option>
              ))}
            </select>
          </label>
          <label>
            Tipo
            <select value={typeId} onChange={(e) => setTypeId(e.target.value)}>
              {project?.issueTypes.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </select>
          </label>
        </div>
      )}
      <label>
        Resumo
        <input
          value={summary}
          onChange={(e) => setSummary(e.target.value.replace(/[\r\n]+/g, " "))}
          maxLength={255}
          required
          autoFocus
        />
      </label>
      <label>
        Descrição (opcional)
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} maxLength={10000} rows={3} />
      </label>
      <div className="issue-create-checks">
        <label className="checkbox">
          <input type="checkbox" checked={assignToMe} onChange={(e) => setAssignToMe(e.target.checked)} />
          Atribuir a mim
        </label>
        <label className="checkbox">
          <input type="checkbox" checked={startTimer} onChange={(e) => setStartTimer(e.target.checked)} />
          Iniciar o timer nela
        </label>
      </div>
      {failure && (
        <div className="login-error" role="alert">
          <p>{failure.message}</p>
          {failure.body.createUrl && (
            <p>
              <a href={failure.body.createUrl} target="_blank" rel="noreferrer">
                Criar no Jira
              </a>{" "}
              e depois busque a issue aqui pela chave.
            </p>
          )}
        </div>
      )}
      <div className="actions">
        <button
          type="submit"
          className="button button-primary"
          disabled={busy || !project || !typeId || !summary.trim()}
        >
          {busy ? "Criando…" : "Criar issue"}
        </button>
        <button type="button" className="button" onClick={onCancel} disabled={busy}>
          Cancelar
        </button>
      </div>
    </form>
  );
}
