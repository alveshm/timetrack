import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createApiClient, type HoursReport as Report } from "@timetrack/api-client";
import { HoursReport } from "./HoursReport";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function renderWith(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <HoursReport api={api} today={new Date(2026, 11, 2)} />
    </QueryClientProvider>,
  );
}

const byProject: Report = {
  from: "2026-11-30T03:00:00Z",
  to: "2026-12-07T03:00:00Z",
  groupBy: ["project"],
  scope: "self",
  totalMinutes: 330,
  entryCount: 4,
  rows: [
    { project: { key: "PROJ", name: "Projeto" }, epic: null, minutes: 300, entryCount: 3 },
    { activity: { id: "0193a000-0000-7000-8000-0000000000a1", name: "Treinamento" }, epic: null, minutes: 30, entryCount: 1 },
  ],
};

const byEpic: Report = {
  ...byProject,
  groupBy: ["project", "epic"],
  scope: "teams",
  rows: [
    { project: { key: "PROJ", name: "Projeto" }, epic: { key: "PROJ-10", summary: "Login" }, minutes: 200, entryCount: 2 },
    { project: { key: "PROJ", name: "Projeto" }, epic: null, minutes: 100, entryCount: 1 },
    { activity: { id: "0193a000-0000-7000-8000-0000000000a1", name: "Treinamento" }, epic: null, minutes: 30, entryCount: 1 },
  ],
};

it("mostra os totais da semana por projeto e o link do CSV", async () => {
  const seen: URL[] = [];
  renderWith(async (req) => {
    const url = new URL(req.url);
    seen.push(url);
    return json(url.searchParams.getAll("groupBy").length === 2 ? byEpic : byProject);
  });

  const table = await screen.findByRole("table");
  const rows = within(table).getAllByRole("row");
  expect(rows.map((r) => r.textContent)).toEqual([
    "ProjetoHoras",
    "Projeto (PROJ)5h00",
    "Treinamento (atividade interna)0h30",
    "Total (4 lançamentos)5h30",
  ]);
  expect(screen.getByText("Só as suas horas.")).toBeInTheDocument();

  const first = seen[0]!;
  expect(first.pathname).toBe("/api/v1/reports/hours");
  expect(first.searchParams.getAll("groupBy")).toEqual(["project"]);
  // Segunda 30/11 até a segunda seguinte, meia-noite local.
  expect(new Date(first.searchParams.get("from")!)).toEqual(new Date(2026, 10, 30));
  expect(new Date(first.searchParams.get("to")!)).toEqual(new Date(2026, 11, 7));

  const csv = screen.getByRole("link", { name: "Baixar CSV" });
  const href = new URL(csv.getAttribute("href")!, "http://test");
  expect(href.pathname).toBe("/api/v1/reports/hours.csv");
  expect(href.searchParams.get("from")).toBe(first.searchParams.get("from"));

  fireEvent.change(screen.getByLabelText("Agrupar por"), { target: { value: "1" } });
  await waitFor(() => expect(screen.getByText("PROJ-10 Login")).toBeInTheDocument());
  expect(screen.getByText("Sem épico")).toBeInTheDocument();
  expect(screen.getByText(/equipes em que você é gestor/)).toBeInTheDocument();
  expect(seen.at(-1)!.searchParams.getAll("groupBy")).toEqual(["project", "epic"]);
});

it("troca o período pelos atalhos e avisa datas fora de ordem", async () => {
  const seen: URL[] = [];
  renderWith(async (req) => {
    seen.push(new URL(req.url));
    return json({ ...byProject, rows: [], totalMinutes: 0, entryCount: 0 });
  });
  expect(await screen.findByText("Nenhuma hora lançada no período.")).toBeInTheDocument();

  fireEvent.change(screen.getByLabelText("Período"), { target: { value: "lastMonth" } });
  await waitFor(() => expect(new Date(seen.at(-1)!.searchParams.get("from")!)).toEqual(new Date(2026, 10, 1)));
  expect(new Date(seen.at(-1)!.searchParams.get("to")!)).toEqual(new Date(2026, 11, 1));

  fireEvent.change(screen.getByLabelText("Até"), { target: { value: "2026-10-01" } });
  expect(await screen.findByRole("alert")).toHaveTextContent("A data final precisa ser igual ou depois da inicial.");
  expect(screen.getByLabelText("Período")).toHaveValue("custom");
});

it("mostra o erro da API", async () => {
  renderWith(async () => json({ code: "invalid_request", message: "o intervalo vai até 366 dias" }, 400));
  expect(await screen.findByRole("alert")).toHaveTextContent("o intervalo vai até 366 dias");
});
