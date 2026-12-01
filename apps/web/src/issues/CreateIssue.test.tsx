import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  createApiClient,
  type JiraIssue,
  type JiraIssueCreated,
  type JiraProject,
  type TimerState,
} from "@timetrack/api-client";
import { useState } from "react";
import { TIMER_QUERY_KEY } from "../timer/timerState";
import { LAST_PROJECT_KEY } from "./CreateIssueForm";
import { IssuePicker } from "./IssuePicker";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const projects: JiraProject[] = [
  {
    id: "10100",
    key: "PROJ",
    name: "Projeto Principal",
    issueTypes: [
      { id: "2", name: "Bug" },
      { id: "1", name: "Tarefa" },
    ],
  },
  { id: "10200", key: "OPS", name: "Operações", issueTypes: [{ id: "7", name: "Chamado" }] },
];

const created: JiraIssue = {
  id: "20000",
  key: "OPS-9",
  summary: "Revisar contrato",
  projectKey: "OPS",
  projectName: "Operações",
  issueType: "Chamado",
  statusCategory: "new",
  status: "A fazer",
  url: "https://empresa.atlassian.net/browse/OPS-9",
};

const running: TimerState = {
  status: "running",
  accumulatedSec: 0,
  description: "",
  serverTime: "2026-12-01T12:00:00Z",
  jiraIssue: { key: "OPS-9", summary: "Revisar contrato", projectKey: "OPS" },
};

type Handlers = {
  create?: (body: Record<string, unknown>) => Response;
};

function setup({ create }: Handlers = {}) {
  const posts: Array<Record<string, unknown>> = [];
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      const url = new URL(req.url);
      if (url.pathname === "/api/v1/jira/issues/picker") {
        const q = url.searchParams.get("q");
        return json({ recent: [], assigned: [], results: [], ...(q ? { query: q, match: "text" } : {}) });
      }
      if (url.pathname === "/api/v1/jira/projects") return json({ projects });
      if (url.pathname === "/api/v1/jira/issues" && req.method === "POST") {
        const body = (await req.json()) as Record<string, unknown>;
        posts.push(body);
        return create
          ? create(body)
          : json({ issue: created, assigned: true, timer: running } satisfies JiraIssueCreated, 201);
      }
      throw new Error(`rota inesperada ${req.method} ${url.pathname}`);
    },
  });
  const onChange = vi.fn();
  function Harness() {
    const [value, setValue] = useState<JiraIssue | null>(null);
    return (
      <IssuePicker
        api={api}
        value={value}
        onChange={(i) => {
          onChange(i);
          setValue(i);
        }}
      />
    );
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  return { posts, onChange, client, input: screen.getByRole("combobox") };
}

async function openCreate(input: HTMLElement, text: string) {
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: text } });
  fireEvent.click(await screen.findByRole("option", { name: `+ Criar issue “${text}”` }));
  return screen.findByRole("form", { name: "Criar issue no Jira" });
}

beforeEach(() => window.localStorage.clear());

it("cria a issue pelo seletor, já escolhe e liga o timer", async () => {
  window.localStorage.setItem(LAST_PROJECT_KEY, "OPS");
  const { input, posts, onChange, client } = setup();
  await openCreate(input, "Revisar contrato");
  // O resumo vem do texto buscado; o projeto, do último usado.
  expect(screen.getByRole("textbox", { name: "Resumo" })).toHaveValue("Revisar contrato");
  await waitFor(() => expect(screen.getByRole("combobox", { name: "Projeto" })).toHaveValue("OPS"));
  expect(screen.getByRole("combobox", { name: "Tipo" })).toHaveValue("7");
  expect(screen.getByRole("checkbox", { name: "Atribuir a mim" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "Iniciar o timer nela" })).toBeChecked();

  fireEvent.change(screen.getByRole("textbox", { name: "Descrição (opcional)" }), { target: { value: " detalhes " } });
  fireEvent.click(screen.getByRole("button", { name: "Criar issue" }));

  await waitFor(() => expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ key: "OPS-9" })));
  expect(posts).toEqual([
    {
      projectKey: "OPS",
      issueTypeId: "7",
      summary: "Revisar contrato",
      description: "detalhes",
      assignToMe: true,
      startTimer: true,
    },
  ]);
  expect(screen.getByRole("link", { name: /OPS-9 Revisar contrato/ })).toBeInTheDocument();
  expect(client.getQueryData(TIMER_QUERY_KEY)).toEqual(running);
  expect(window.localStorage.getItem(LAST_PROJECT_KEY)).toBe("OPS");
});

it("escolhe Tarefa como tipo padrão e troca o tipo junto com o projeto", async () => {
  const { input, posts } = setup({
    create: () => json({ issue: created, assigned: false } satisfies JiraIssueCreated, 201),
  });
  await openCreate(input, "Ajustar relatório");
  await waitFor(() => expect(screen.getByRole("combobox", { name: "Projeto" })).toHaveValue("PROJ"));
  expect(screen.getByRole("combobox", { name: "Tipo" })).toHaveValue("1");
  fireEvent.change(screen.getByRole("combobox", { name: "Projeto" }), { target: { value: "OPS" } });
  expect(screen.getByRole("combobox", { name: "Tipo" })).toHaveValue("7");
  fireEvent.change(screen.getByRole("combobox", { name: "Projeto" }), { target: { value: "PROJ" } });
  expect(screen.getByRole("combobox", { name: "Tipo" })).toHaveValue("1");

  fireEvent.click(screen.getByRole("checkbox", { name: "Iniciar o timer nela" }));
  fireEvent.click(screen.getByRole("button", { name: "Criar issue" }));
  await screen.findByRole("link", { name: /OPS-9/ });
  expect(posts[0]).toMatchObject({ projectKey: "PROJ", issueTypeId: "1", startTimer: false, assignToMe: true });
  // O Jira não deixou atribuir: a pessoa fica sabendo.
  expect(screen.getByRole("status")).toHaveTextContent("O Jira não deixou atribuir a issue a você.");
});

it("com campo obrigatório que o formulário não tem, oferece criar no Jira", async () => {
  const createUrl = "https://empresa.atlassian.net/secure/CreateIssueDetails!init.jspa?pid=10100";
  const { input, onChange } = setup({
    create: () =>
      json(
        {
          code: "jira_required_fields",
          message: "esse projeto exige campos que só dá para preencher no Jira: Cliente",
          fields: ["Cliente"],
          createUrl,
        },
        422,
      ),
  });
  await openCreate(input, "Proposta");
  await waitFor(() => expect(screen.getByRole("combobox", { name: "Projeto" })).toHaveValue("PROJ"));
  fireEvent.click(screen.getByRole("button", { name: "Criar issue" }));

  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Cliente");
  expect(screen.getByRole("link", { name: "Criar no Jira" })).toHaveAttribute("href", createUrl);
  expect(onChange).not.toHaveBeenCalled();
});

it("avisa quando a issue foi criada mas o timer não começou", async () => {
  const { input } = setup({
    create: () =>
      json(
        {
          issue: created,
          assigned: true,
          timerError: { code: "overlap", message: "você já tem um lançamento agora ou mais tarde" },
        } satisfies JiraIssueCreated,
        201,
      ),
  });
  await openCreate(input, "Revisar contrato");
  await waitFor(() => expect(screen.getByRole("combobox", { name: "Projeto" })).toHaveValue("PROJ"));
  fireEvent.click(screen.getByRole("button", { name: "Criar issue" }));
  expect(await screen.findByRole("status")).toHaveTextContent(
    "O timer não foi iniciado: você já tem um lançamento agora ou mais tarde.",
  );
});

it("cancelar volta para a busca, e a opção também sai pelo teclado", async () => {
  const { input } = setup();
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: "algo novo" } });
  const option = await screen.findByRole("option", { name: "+ Criar issue “algo novo”" });
  expect(option).toHaveAttribute("aria-selected", "true");
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByRole("form", { name: "Criar issue no Jira" });

  fireEvent.click(screen.getByRole("button", { name: "Cancelar" }));
  expect(await screen.findByRole("combobox")).toBeInTheDocument();
  expect(screen.queryByRole("form")).toBeNull();
});
