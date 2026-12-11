import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import {
  createApiClient,
  csrfMiddleware,
  type Me,
  type TeamTimesheetSummary,
  type TimeEntry,
  type Timesheet,
} from "@timetrack/api-client";
import { TimesheetsPage } from "./TimesheetsPage";
import { addWeeks, formatMinutes, mondayOf, weekLabel } from "./week";

const me: Me = {
  id: "u-bia",
  email: "bia@empresa.com",
  name: "Bia",
  role: "member",
  timezone: "America/Sao_Paulo",
  organization: { id: "org", name: "Empresa" },
  csrfToken: "csrf-123",
};

const WEEK = "2026-11-30";
const today = new Date(2026, 11, 2);

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function entry(id: string, start: string, end: string, minutes: number): TimeEntry {
  return {
    id,
    jiraIssue: { key: "PROJ-1", summary: "Tela de login", projectKey: "PROJ" },
    startedAt: start,
    endedAt: end,
    durationMin: minutes,
    description: "",
    source: "manual",
    status: "draft",
    version: 1,
    createdAt: start,
    updatedAt: start,
  };
}

function sheet(user: { id: string; name: string }, over: Partial<Timesheet> = {}): Timesheet {
  return {
    user,
    weekStart: WEEK,
    timezone: "America/Sao_Paulo",
    status: "draft",
    totalMin: 150,
    entryCount: 2,
    comment: "",
    entries: [
      entry("e1", "2026-12-01T12:00:00Z", "2026-12-01T14:00:00Z", 120),
      entry("e2", "2026-12-01T15:00:00Z", "2026-12-01T15:30:00Z", 30),
    ],
    ...over,
  };
}

/** API em memória: a semana de Bia e a de Ana, da equipe que Bia gere. */
function fakeApi(team: boolean) {
  let mine = sheet({ id: "u-bia", name: "Bia" }, { status: "returned", comment: "Faltou a quinta" });
  let ana = sheet({ id: "u-ana", name: "Ana" }, { status: "submitted" });
  const writes: Array<[string, string, unknown]> = [];
  const summary = (): TeamTimesheetSummary => ({
    user: ana.user,
    status: ana.status,
    totalMin: ana.totalMin,
    comment: ana.comment,
  });

  const handler = async (req: Request): Promise<Response> => {
    const url = new URL(req.url);
    const path = url.pathname.replace("/api/v1", "");
    const body = req.method === "POST" ? await req.text() : "";
    if (req.method !== "GET") writes.push([req.method, path, body ? JSON.parse(body) : undefined]);

    if (path === `/timesheets/${WEEK}`) return json(mine);
    if (path.startsWith("/timesheets/") && req.method === "GET") {
      return json(sheet({ id: "u-bia", name: "Bia" }, { weekStart: path.split("/")[2], entries: [], totalMin: 0, entryCount: 0 }));
    }
    if (path === `/timesheets/${WEEK}/submit`) {
      mine = { ...mine, status: "submitted", comment: "" };
      return json(mine);
    }
    if (path === "/team-timesheets") {
      const week = url.searchParams.get("weekStart");
      return json({ weekStart: week, items: team ? [summary()] : [] });
    }
    if (path === `/team-timesheets/u-ana/${WEEK}`) return json(ana);
    if (path === `/team-timesheets/u-ana/${WEEK}/approve`) {
      ana = { ...ana, status: "approved", decidedBy: { id: "u-bia", name: "Bia" } };
      return json(ana);
    }
    if (path === `/team-timesheets/u-ana/${WEEK}/return`) {
      ana = { ...ana, status: "returned", comment: JSON.parse(body).comment };
      return json(ana);
    }
    return json({ code: "not_found", message: "não encontrado" }, 404);
  };
  return { handler, writes };
}

function renderPage(handler: (req: Request) => Promise<Response>, who: Me = me) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: handler });
  api.use(csrfMiddleware(() => "csrf-123"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <TimesheetsPage api={api} me={who} today={today} />
    </QueryClientProvider>,
  );
}

it("conta a semana de segunda a domingo", () => {
  expect(mondayOf(new Date(2026, 11, 6))).toBe(WEEK);
  expect(mondayOf(new Date(2026, 10, 30))).toBe(WEEK);
  expect(addWeeks(WEEK, 1)).toBe("2026-12-07");
  expect(weekLabel(WEEK)).toBe("30/11 a 06/12");
  expect(formatMinutes(150)).toBe("2h30");
  expect(formatMinutes(60)).toBe("1h");
});

it("mostra o motivo da devolução e reenvia a semana", async () => {
  const fake = fakeApi(false);
  renderPage(fake.handler);

  const mine = await screen.findByRole("region", { name: "Minha semana" });
  expect(await within(mine).findByRole("note")).toHaveTextContent("Faltou a quinta");
  expect(within(mine).getByText("Devolvida")).toBeInTheDocument();
  expect(within(mine).getByText("Total: 2h30")).toBeInTheDocument();
  expect(within(mine).getAllByText("PROJ-1 Tela de login")).toHaveLength(2);

  fireEvent.click(within(mine).getByRole("button", { name: "Enviar para aprovação" }));
  expect(await within(mine).findByText("Aguardando aprovação")).toBeInTheDocument();
  expect(within(mine).getByRole("button", { name: "Cancelar envio" })).toBeInTheDocument();
  expect(fake.writes).toEqual([["POST", `/timesheets/${WEEK}/submit`, undefined]]);

  // Sem equipe para gerir, a seção da equipe não aparece.
  expect(screen.queryByRole("region", { name: "Equipe" })).not.toBeInTheDocument();
});

it("gestor revisa e aprova a semana de quem é da equipe", async () => {
  const fake = fakeApi(true);
  renderPage(fake.handler);

  const team = await screen.findByRole("region", { name: "Equipe" });
  expect(within(team).getByText("1 semana(s) esperando aprovação.")).toBeInTheDocument();
  fireEvent.click(within(team).getByRole("button", { name: "Revisar Ana" }));

  const week = await within(team).findByRole("article", { name: "Semana de Ana" });
  const giveBack = within(week).getByRole("button", { name: "Devolver para correção" });
  expect(giveBack).toBeDisabled();

  fireEvent.click(within(week).getByRole("button", { name: "Aprovar semana" }));
  expect(await within(week).findByText("Aprovada")).toBeInTheDocument();
  expect(fake.writes).toEqual([["POST", `/team-timesheets/u-ana/${WEEK}/approve`, { comment: "" }]]);
  // Gestor não devolve semana aprovada; só admin.
  expect(within(week).queryByRole("button", { name: "Devolver para correção" })).not.toBeInTheDocument();
});

it("gestor devolve com comentário", async () => {
  const fake = fakeApi(true);
  renderPage(fake.handler);

  const team = await screen.findByRole("region", { name: "Equipe" });
  fireEvent.click(await within(team).findByRole("button", { name: "Revisar Ana" }));
  const week = await within(team).findByRole("article", { name: "Semana de Ana" });
  fireEvent.change(within(week).getByLabelText(/Comentário/), { target: { value: "Faltou a reunião de sexta" } });
  fireEvent.click(within(week).getByRole("button", { name: "Devolver para correção" }));

  expect(await within(week).findByText("Devolvida")).toBeInTheDocument();
  expect(fake.writes[0]).toEqual(["POST", `/team-timesheets/u-ana/${WEEK}/return`, { comment: "Faltou a reunião de sexta" }]);
});

it("navega entre semanas", async () => {
  const fake = fakeApi(false);
  renderPage(fake.handler);

  expect(await screen.findByText("Semana de 30/11 a 06/12")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Próxima semana →" }));
  expect(await screen.findByText("Semana de 07/12 a 13/12")).toBeInTheDocument();
  expect(await screen.findByText("Nenhum lançamento nesta semana.")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Esta semana" }));
  expect(await screen.findByText("Semana de 30/11 a 06/12")).toBeInTheDocument();
});
