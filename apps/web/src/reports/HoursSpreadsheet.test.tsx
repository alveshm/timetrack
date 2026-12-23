import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, type Spreadsheet, type SpreadsheetLink } from "@timetrack/api-client";
import { HoursSpreadsheet } from "./HoursSpreadsheet";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function renderWith(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <HoursSpreadsheet api={api} />
    </QueryClientProvider>,
  );
}

const empty: Spreadsheet = { template: null, months: [], projects: [], sources: [], links: [] };

const activityId = "0193a000-0000-7000-8000-0000000000a1";
const ready: Spreadsheet = {
  template: { fileName: "Ana Horas.xlsx", uploadedAt: "2026-12-20T15:00:00Z" },
  months: [
    { month: "2026-10", sheet: "OUTUBRO", systemMinutes: 0, templateMinutes: 0 },
    { month: "2026-11", sheet: "NOVEMBRO", systemMinutes: 60, templateMinutes: 480 },
    { month: "2026-12", sheet: "DEZEMBRO", systemMinutes: 330, templateMinutes: 0 },
  ],
  projects: [
    { name: "Loja Virtual", inPanel: true },
    { name: "Suporte Interno", inPanel: false },
  ],
  sources: [
    {
      issue: { key: "PROJ-1", summary: "Carrinho", projectKey: "PROJ", projectName: "Projeto" },
      minutes: [{ month: "2026-12", minutes: 200 }],
    },
    {
      issue: { key: "PROJ-2", summary: "Chamados", projectKey: "PROJ", projectName: "Projeto" },
      minutes: [{ month: "2026-12", minutes: 100 }],
      project: "Suporte Interno",
      via: "issue",
    },
    { activity: { id: activityId, name: "Treinamento" }, minutes: [{ month: "2026-12", minutes: 30 }] },
    {
      issue: { key: "OLD-1", summary: "Antiga", projectKey: "OLD", projectName: "Antigo" },
      minutes: [{ month: "2026-11", minutes: 60 }],
      project: "Loja Virtual",
      via: "name",
    },
  ],
  links: [{ kind: "issue", ref: "PROJ-2", project: "Suporte Interno" }],
};

function downloadMonths() {
  const href = new URL(screen.getByRole("link", { name: "Baixar planilha" }).getAttribute("href")!, "http://test");
  expect(href.pathname).toBe("/api/v1/spreadsheet/file.xlsx");
  return href.searchParams.getAll("month");
}

it("envia o modelo e mostra os meses dele", async () => {
  const seen: Request[] = [];
  renderWith(async (req) => {
    seen.push(req);
    return json(req.method === "PUT" ? ready : empty);
  });

  expect(await screen.findByRole("button", { name: "Enviar planilha (.xlsx)" })).toBeInTheDocument();
  const file = new File(["conteúdo"], "Ana Horas.xlsx");
  fireEvent.change(screen.getByLabelText("Arquivo da planilha"), { target: { files: [file] } });

  expect(await screen.findByText("Ana Horas.xlsx")).toBeInTheDocument();
  const put = seen.find((r) => r.method === "PUT")!;
  const url = new URL(put.url);
  expect(url.pathname).toBe("/api/v1/spreadsheet/template");
  expect(url.searchParams.get("fileName")).toBe("Ana Horas.xlsx");
  expect(put.headers.get("Content-Type")).toBe("application/vnd.openxmlformats-officedocument.spreadsheetml.sheet");
});

it("mostra por que o arquivo não serve", async () => {
  renderWith(async (req) =>
    req.method === "PUT"
      ? json({ code: "invalid_template", message: "o arquivo não é uma planilha .xlsx" }, 400)
      : json(empty),
  );
  await screen.findByRole("button", { name: "Enviar planilha (.xlsx)" });
  fireEvent.change(screen.getByLabelText("Arquivo da planilha"), { target: { files: [new File(["x"], "x.csv")] } });
  expect(await screen.findByRole("alert")).toHaveTextContent("o arquivo não é uma planilha .xlsx");
});

it("marca os meses com horas novas e avisa antes de trocar os já preenchidos", async () => {
  renderWith(async () => json(ready));

  expect(await screen.findByLabelText("dezembro de 2026")).toBeChecked();
  expect(screen.getByLabelText("outubro de 2026")).not.toBeChecked();
  expect(screen.getByLabelText("novembro de 2026")).not.toBeChecked();
  expect(downloadMonths()).toEqual(["2026-12"]);
  // Só aparecem as origens dos meses marcados.
  expect(screen.queryByText(/Antigo/)).not.toBeInTheDocument();

  fireEvent.click(screen.getByLabelText("novembro de 2026"));
  expect(downloadMonths()).toEqual(["2026-11", "2026-12"]);
  expect(screen.getByText(/as 8h00 que já estão no modelo serão trocadas pelas 1h00 do sistema/)).toBeInTheDocument();
  expect(screen.getByLabelText("Projeto da planilha para Antigo (OLD)")).toHaveDisplayValue("Pelo nome: Loja Virtual");

  fireEvent.click(screen.getByLabelText("novembro de 2026"));
  fireEvent.click(screen.getByLabelText("dezembro de 2026"));
  expect(screen.getByRole("button", { name: "Baixar planilha" })).toBeDisabled();
});

it("liga os projetos do Jira e as atividades aos da planilha", async () => {
  const links: SpreadsheetLink[] = [];
  let state = ready;
  renderWith(async (req) => {
    if (req.method !== "PUT") return json(state);
    const body = (await req.json()) as SpreadsheetLink;
    links.push(body);
    state = {
      ...state,
      links: [...state.links, body],
      sources: state.sources.map((s) =>
        s.issue?.projectKey === body.ref && !s.project ? { ...s, project: body.project!, via: "project" } : s,
      ),
    };
    return new Response(null, { status: 204 });
  });

  expect(await screen.findByText(/3h50 ainda sem projeto da planilha/)).toBeInTheDocument();
  expect(screen.getByText(/O painel do seu modelo não soma o projeto Suporte Interno/)).toBeInTheDocument();
  expect(screen.getByLabelText("Projeto da planilha para PROJ-2")).toHaveValue("Suporte Interno");

  const project = screen.getByLabelText("Projeto da planilha para Projeto (PROJ)");
  expect(project).toHaveDisplayValue("Escolha o projeto");
  fireEvent.change(project, { target: { value: "Loja Virtual" } });
  expect(await screen.findByText(/0h30 ainda sem projeto da planilha/)).toBeInTheDocument();
  expect(project).toHaveValue("Loja Virtual");
  expect(screen.getByLabelText("Projeto da planilha para PROJ-1")).toHaveDisplayValue("Igual ao projeto: Loja Virtual");

  fireEvent.change(screen.getByLabelText("Projeto da planilha para PROJ-2"), { target: { value: "" } });
  fireEvent.change(screen.getByLabelText("Projeto da planilha para Treinamento (atividade interna)"), {
    target: { value: "Suporte Interno" },
  });
  await waitFor(() =>
    expect(links).toEqual([
      { kind: "project", ref: "PROJ", project: "Loja Virtual" },
      { kind: "issue", ref: "PROJ-2", project: null },
      { kind: "activity", ref: activityId, project: "Suporte Interno" },
    ]),
  );
});
