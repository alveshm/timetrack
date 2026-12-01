import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createApiClient, type JiraIssue, type JiraIssuePicker } from "@timetrack/api-client";
import { useState } from "react";
import { IssuePicker } from "./IssuePicker";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function issue(key: string, summary: string, extra: Partial<JiraIssue> = {}): JiraIssue {
  const project = key.split("-")[0] ?? key;
  return {
    id: String(10000 + Number(key.split("-")[1])),
    key,
    summary,
    projectKey: project,
    projectName: "Projeto " + project,
    issueType: "Tarefa",
    statusCategory: "new",
    status: "A fazer",
    url: `https://empresa.atlassian.net/browse/${key}`,
    ...extra,
  };
}

const empty: JiraIssuePicker = { recent: [], assigned: [], results: [] };

function renderPicker(handler: (q: string | null) => Response | Promise<Response>) {
  const queries: Array<string | null> = [];
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      const url = new URL(req.url);
      expect(url.pathname).toBe("/api/v1/jira/issues/picker");
      const q = url.searchParams.get("q");
      queries.push(q);
      return handler(q);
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
        connectHref="/api/v1/integrations/jira/connect?return_to=%2F"
      />
    );
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  return { queries, onChange, input: screen.getByRole("combobox", { name: "Issue do Jira" }) };
}

it("ao abrir mostra recentes e atribuídas, e escolhe com o teclado", async () => {
  const { input, onChange, queries } = renderPicker(() =>
    json({
      ...empty,
      recent: [issue("PROJ-1", "Relatório mensal", { statusCategory: "indeterminate", status: "Em andamento" })],
      assigned: [issue("OPS-2", "Deploy semanal")],
    }),
  );
  fireEvent.focus(input);

  const recent = await screen.findByRole("group", { name: "Recentes" });
  expect(within(recent).getByRole("option", { name: /PROJ-1 Relatório mensal/ })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  expect(within(screen.getByRole("group", { name: "Atribuídas a você" })).getByText("OPS-2")).toBeInTheDocument();
  expect(queries).toEqual([null]);

  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(screen.getByRole("option", { name: /OPS-2/ })).toHaveAttribute("aria-selected", "true");
  fireEvent.keyDown(input, { key: "Enter" });

  expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ key: "OPS-2" }));
  const link = screen.getByRole("link", { name: /OPS-2 Deploy semanal/ });
  expect(link).toHaveAttribute("href", "https://empresa.atlassian.net/browse/OPS-2");

  // Trocar volta para a busca.
  fireEvent.click(screen.getByRole("button", { name: "Trocar" }));
  expect(onChange).toHaveBeenLastCalledWith(null);
  expect(await screen.findByRole("combobox")).toBeInTheDocument();
});

it("busca pelo texto digitado depois de uma pausa e escolhe com o mouse", async () => {
  const { input, onChange, queries } = renderPicker((q) =>
    q === "relat"
      ? json({ ...empty, query: "relat", match: "text", results: [issue("PROJ-12", "Relatórios de horas")] })
      : json(empty),
  );
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: "r" } });
  fireEvent.change(input, { target: { value: "rel" } });
  fireEvent.change(input, { target: { value: "relat" } });

  const option = await screen.findByRole("option", { name: /PROJ-12/ });
  expect(screen.getByRole("group", { name: "Resultados" })).toBeInTheDocument();
  // Só a busca final chegou à API (além da abertura sem texto).
  expect(queries.filter((q) => q !== null)).toEqual(["relat"]);

  fireEvent.click(option);
  expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ key: "PROJ-12" }));
});

it("aceita link colado", async () => {
  const link = "https://empresa.atlassian.net/browse/PROJ-7";
  renderPicker((q) =>
    q === link ? json({ ...empty, query: link, match: "link", results: [issue("PROJ-7", "Planejar sprint")] }) : json(empty),
  );
  const input = screen.getByRole("combobox");
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: link } });
  expect(await screen.findByRole("group", { name: "Issue do link" })).toBeInTheDocument();
  expect(screen.getByRole("option", { name: /PROJ-7 Planejar sprint/ })).toBeInTheDocument();
});

it("avisa quando nada é encontrado", async () => {
  const { input } = renderPicker((q) => json(q ? { ...empty, query: q, match: "key" } : empty));
  fireEvent.focus(input);
  expect(await screen.findByText("Nenhuma issue recente ou atribuída a você.")).toBeInTheDocument();
  fireEvent.change(input, { target: { value: "PROJ-99" } });
  expect(await screen.findByText("Nenhuma issue encontrada para “PROJ-99”.")).toBeInTheDocument();
});

it("oferece conectar o Jira quando a pessoa não conectou", async () => {
  const { input } = renderPicker(() => json({ code: "jira_not_connected", message: "conecte" }, 409));
  fireEvent.focus(input);
  expect(await screen.findByRole("alert")).toHaveTextContent("Conecte o Jira para escolher issues.");
  expect(screen.getByRole("link", { name: "Conectar o Jira" })).toHaveAttribute(
    "href",
    "/api/v1/integrations/jira/connect?return_to=%2F",
  );
});

it("mostra o erro de link de outro site", async () => {
  const { input } = renderPicker((q) =>
    q ? json({ code: "jira_other_site", message: "outro site" }, 422) : json(empty),
  );
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: "https://outra.atlassian.net/browse/X-1" } });
  await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Esse link é de outro site Jira."));
});
