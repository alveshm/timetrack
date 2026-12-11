import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  createApiClient,
  type CalendarSuggestion,
  type JiraIssue,
  type JiraIssuePicker,
  type Me,
  type TimeEntry,
  type TimerState,
} from "@timetrack/api-client";
import { TIMER_QUERY_KEY } from "../timer/timerState";
import { CalendarPage } from "./CalendarPage";
import { HOUR_PX, PX_PER_MIN } from "./layout";

const NOW = "2026-12-01T15:00:00Z"; // terça, 12:00 em São Paulo
const COL_WIDTH = 100;
const GUTTER = 52;
const WEEK = ["2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06"];

const me: Me = {
  id: "0193a000-0000-7000-8000-000000000001",
  email: "ana@empresa.com",
  name: "Ana",
  role: "member",
  timezone: "America/Sao_Paulo",
  organization: { id: "0193a000-0000-7000-8000-0000000000aa", name: "Empresa" },
  csrfToken: "csrf-123",
};

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function entry(id: string, startedAt: string, endedAt: string | null, extra: Partial<TimeEntry> = {}): TimeEntry {
  return {
    id: `0193a000-0000-7000-8000-0000000001${id}`,
    jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
    startedAt,
    endedAt,
    durationMin: null,
    description: "",
    source: "manual",
    status: "draft",
    version: 1,
    createdAt: startedAt,
    updatedAt: startedAt,
    ...extra,
  };
}

const proj2: JiraIssue = {
  id: "10002",
  key: "PROJ-2",
  summary: "Tela de relatórios",
  projectKey: "PROJ",
  projectName: "Projeto",
  issueType: "Tarefa",
  statusCategory: "indeterminate",
  status: "Em andamento",
  url: "https://empresa.atlassian.net/browse/PROJ-2",
};

type Call = { method: string; path: string; search: URLSearchParams; headers: Headers; body: unknown };

/** API falsa: guarda as chamadas e responde lançamentos, atividades e o seletor. */
function fakeApi(initial: TimeEntry[], overrides: (call: Call) => Response | undefined = () => undefined) {
  let items = [...initial];
  const calls: Call[] = [];
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      const url = new URL(req.url);
      const path = url.pathname.replace("/api/v1", "");
      const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.text();
      const call: Call = {
        method: req.method,
        path,
        search: url.searchParams,
        headers: req.headers,
        body: text ? JSON.parse(text) : undefined,
      };
      calls.push(call);
      const override = overrides(call);
      if (override) return override;
      if (path === "/time-entries" && req.method === "GET") return json({ items });
      if (path === "/activities") return json({ items: [] });
      if (path === "/jira/issues/picker") {
        const body: JiraIssuePicker = { recent: [proj2], assigned: [], results: [] };
        return json(body);
      }
      if (path === "/time-entries" && req.method === "POST") {
        const b = call.body as { startedAt: string; endedAt: string; jiraIssueKey: string; description: string };
        const created = entry("99", b.startedAt, b.endedAt, {
          jiraIssue: { key: b.jiraIssueKey, summary: proj2.summary, projectKey: "PROJ" },
          description: b.description,
        });
        items = [...items, created];
        return json(created, 201);
      }
      const m = /^\/time-entries\/(.+)$/.exec(path);
      if (m && req.method === "PATCH") {
        const e = items.find((x) => x.id === m[1])!;
        const updated = { ...e, ...(call.body as Partial<TimeEntry>), version: e.version + 1 };
        items = items.map((x) => (x.id === e.id ? updated : x));
        return json(updated);
      }
      if (m && req.method === "DELETE") {
        items = items.filter((x) => x.id !== m[1]);
        return new Response(null, { status: 204 });
      }
      if (path === "/timer/start") {
        const state: TimerState = { status: "running", description: "", accumulatedSec: 0, serverTime: NOW };
        return json(state);
      }
      return json({ code: "not_found", message: "não achei" }, 404);
    },
  });
  return { api, calls };
}

/** Dá posição às colunas: o jsdom não faz layout. */
function layoutColumns() {
  WEEK.forEach((day, i) => {
    const col = screen.queryByTestId(`column-${day}`);
    if (!col) return;
    col.getBoundingClientRect = () =>
      ({
        top: 0,
        bottom: 24 * HOUR_PX,
        left: GUTTER + i * COL_WIDTH,
        right: GUTTER + (i + 1) * COL_WIDTH,
        width: COL_WIDTH,
        height: 24 * HOUR_PX,
        x: GUTTER + i * COL_WIDTH,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect;
  });
}

/** Coordenadas na grade: dia da semana (0 = segunda) e minutos do dia. */
function at(dayIndex: number, minutes: number) {
  return { clientX: GUTTER + dayIndex * COL_WIDTH + 10, clientY: minutes * PX_PER_MIN, button: 0, pointerId: 1 };
}

function renderPage(entries: TimeEntry[], overrides?: (call: Call) => Response | undefined) {
  const { api, calls } = fakeApi(entries, overrides);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <CalendarPage api={api} me={me} />
    </QueryClientProvider>,
  );
  return { calls, client };
}

const entryCalls = (calls: Call[], method: string) =>
  calls.filter((c) => c.method === method && c.path.startsWith("/time-entries"));

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(NOW));
  window.history.replaceState(null, "", "/");
});

afterEach(() => {
  vi.useRealTimers();
});

it("mostra a semana no fuso do perfil com os totais por dia e da semana", async () => {
  const { calls } = renderPage([
    entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z"),
    entry("02", "2026-12-01T14:00:00Z", null, { source: "timer" }),
    entry("03", "2026-11-30T17:00:00Z", "2026-11-30T18:00:00Z", {
      jiraIssue: undefined,
      activity: { id: "0193a000-0000-7000-8000-0000000000b1", name: "Reunião interna" },
    }),
  ]);

  expect(await screen.findByRole("button", { name: /PROJ-1 Corrigir o login, 09:00–10:30, 1h30/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /11:00–agora, 1h, timer rodando/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /Reunião interna Atividade interna, 14:00–15:00/ })).toBeVisible();
  expect(screen.getByRole("heading", { name: "30/11 a 06/12" })).toBeVisible();
  expect(within(screen.getByTestId("head-2026-12-01")).getByLabelText("Total do dia: 2h30")).toBeVisible();
  expect(within(screen.getByTestId("head-2026-11-30")).getByLabelText("Total do dia: 1h")).toBeVisible();
  expect(screen.getByTestId("toolbar-total")).toHaveTextContent("3h30"); // semana
  expect(screen.getByTestId("week-total")).toHaveTextContent("3h30"); // painel da meta

  const get = entryCalls(calls, "GET")[0]!;
  expect(get.search.get("from")).toBe("2026-11-30T03:00:00.000Z");
  expect(get.search.get("to")).toBe("2026-12-07T03:00:00.000Z");
});

it("cria um bloco arrastando no calendário e escolhendo a issue no seletor", async () => {
  const { calls } = renderPage([]);
  await waitFor(() => expect(entryCalls(calls, "GET")).toHaveLength(1));
  layoutColumns();

  const col = screen.getByTestId("column-2026-12-02");
  fireEvent.pointerDown(col, at(2, 9 * 60 + 3));
  fireEvent.pointerMove(col, at(2, 10 * 60 + 28));
  expect(screen.getByText("09:00–10:30")).toBeVisible(); // bloco fantasma
  fireEvent.pointerUp(col, at(2, 10 * 60 + 28));

  const dialog = await screen.findByRole("dialog", { name: "Novo lançamento" });
  expect(within(dialog).getByLabelText("Dia")).toHaveValue("2026-12-02");
  expect(within(dialog).getByLabelText("Início")).toHaveValue("09:00");
  expect(within(dialog).getByLabelText("Fim")).toHaveValue("10:30");

  // O seletor abre focado, com as issues recentes.
  const picker = within(dialog).getByRole("combobox", { name: "Issue do Jira" });
  expect(picker).toHaveFocus();
  fireEvent.click(await within(dialog).findByRole("option", { name: /PROJ-2/ }));
  fireEvent.change(within(dialog).getByLabelText("Descrição"), { target: { value: "Revisão" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Salvar" }));

  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  const [post] = entryCalls(calls, "POST");
  expect(post!.body).toEqual({
    startedAt: "2026-12-02T12:00:00.000Z",
    endedAt: "2026-12-02T13:30:00.000Z",
    description: "Revisão",
    jiraIssueKey: "PROJ-2",
  });
  expect(post!.headers.get("Idempotency-Key")).toBeTruthy();
  expect(await screen.findByRole("button", { name: /PROJ-2 Tela de relatórios, 09:00–10:30/ })).toBeVisible();
});

it("clique no vazio sugere um bloco de 1 hora e pede a issue antes de salvar", async () => {
  const { calls } = renderPage([]);
  await waitFor(() => expect(entryCalls(calls, "GET")).toHaveLength(1));
  layoutColumns();
  const col = screen.getByTestId("column-2026-11-30");
  fireEvent.pointerDown(col, at(0, 14 * 60 + 20));
  fireEvent.pointerUp(col, at(0, 14 * 60 + 20));

  const dialog = await screen.findByRole("dialog", { name: "Novo lançamento" });
  expect(within(dialog).getByLabelText("Início")).toHaveValue("14:15");
  expect(within(dialog).getByLabelText("Fim")).toHaveValue("15:15");
  fireEvent.click(within(dialog).getByRole("button", { name: "Salvar" }));
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("Escolha a issue do Jira.");
  expect(entryCalls(calls, "POST")).toHaveLength(0);

  fireEvent.click(within(dialog).getByRole("button", { name: "Cancelar" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it("move um bloco para outro dia e horário com If-Match", async () => {
  const { calls } = renderPage([entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z")]);
  const block = await screen.findByRole("button", { name: /09:00–10:30/ });
  layoutColumns();

  fireEvent.pointerDown(block, at(1, 9 * 60 + 10));
  fireEvent.pointerMove(block, at(3, 10 * 60 + 12));
  // O bloco já mudou de coluna: o ponteiro é solto sobre a coluna de destino.
  fireEvent.pointerUp(screen.getByTestId("column-2026-12-03"), at(3, 10 * 60 + 12));

  await waitFor(() => expect(entryCalls(calls, "PATCH")).toHaveLength(1));
  const [patch] = entryCalls(calls, "PATCH");
  expect(patch!.headers.get("If-Match")).toBe('"1"');
  expect(patch!.body).toEqual({ startedAt: "2026-12-03T13:00:00.000Z", endedAt: "2026-12-03T14:30:00.000Z" });
  const moved = await screen.findByRole("button", { name: /10:00–11:30/ });
  expect(screen.getByTestId("column-2026-12-03")).toContainElement(moved);
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it("desfaz o arrasto e avisa quando a API recusa por sobreposição", async () => {
  const { calls } = renderPage([entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z")], (call) =>
    call.method === "PATCH" ? json({ code: "overlap", message: "sobrepõe" }, 409) : undefined,
  );
  const block = await screen.findByRole("button", { name: /09:00–10:30/ });
  layoutColumns();

  fireEvent.pointerDown(block, at(1, 9 * 60));
  fireEvent.pointerMove(block, at(1, 11 * 60));
  fireEvent.pointerUp(block, at(1, 11 * 60));

  expect(await screen.findByRole("alert")).toHaveTextContent("Já existe um lançamento nesse horário.");
  expect(entryCalls(calls, "PATCH")).toHaveLength(1);
  expect(await screen.findByRole("button", { name: /09:00–10:30/ })).toBeVisible();
});

it("redimensiona pela borda de baixo", async () => {
  const { calls } = renderPage([entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z")]);
  const block = await screen.findByRole("button", { name: /09:00–10:30/ });
  layoutColumns();
  const handle = block.querySelector(".entry-resize")!;

  fireEvent.pointerDown(handle, at(1, 10 * 60 + 30));
  fireEvent.pointerMove(handle, at(1, 11 * 60 + 50));
  fireEvent.pointerUp(handle, at(1, 11 * 60 + 50));

  await waitFor(() => expect(entryCalls(calls, "PATCH")).toHaveLength(1));
  expect(entryCalls(calls, "PATCH")[0]!.body).toEqual({
    startedAt: "2026-12-01T12:00:00.000Z",
    endedAt: "2026-12-01T14:45:00.000Z",
  });
});

it("abre o bloco no clique para editar a descrição e excluir", async () => {
  const { calls } = renderPage([
    entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z", { version: 4, description: "a" }),
  ]);
  const block = await screen.findByRole("button", { name: /09:00–10:30/ });
  layoutColumns();
  fireEvent.pointerDown(block, at(1, 9 * 60 + 30));
  fireEvent.pointerUp(block, at(1, 9 * 60 + 30));

  let dialog = await screen.findByRole("dialog", { name: "Editar lançamento" });
  expect(within(dialog).getByText("PROJ-1")).toBeVisible();
  fireEvent.change(within(dialog).getByLabelText("Descrição"), { target: { value: "Revisão do login" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Salvar" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  const [patch] = entryCalls(calls, "PATCH");
  expect(patch!.body).toEqual({ description: "Revisão do login" });
  expect(patch!.headers.get("If-Match")).toBe('"4"');

  // Depois de salvar o bloco volta com a versão nova.
  await waitFor(() => expect(entryCalls(calls, "GET").length).toBeGreaterThan(1));
  fireEvent.keyDown(await screen.findByRole("button", { name: /09:00–10:30/ }), { key: "Enter" });
  dialog = await screen.findByRole("dialog", { name: "Editar lançamento" });
  fireEvent.click(within(dialog).getByRole("button", { name: "Excluir" }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Confirmar exclusão" }));
  await waitFor(() => expect(entryCalls(calls, "DELETE")).toHaveLength(1));
  expect(entryCalls(calls, "DELETE")[0]!.headers.get("If-Match")).toBe('"5"');
  await waitFor(() => expect(screen.queryByRole("button", { name: /09:00–10:30/ })).not.toBeInTheDocument());
});

it("bloco aprovado abre só para leitura e não arrasta", async () => {
  const { calls } = renderPage([entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z", { status: "approved" })]);
  const block = await screen.findByRole("button", { name: /09:00–10:30, 1h30, travado/ });
  layoutColumns();
  fireEvent.pointerDown(block, at(1, 9 * 60));
  fireEvent.pointerMove(block, at(1, 12 * 60));
  fireEvent.pointerUp(block, at(1, 12 * 60));
  expect(entryCalls(calls, "PATCH")).toHaveLength(0);

  fireEvent.click(block);
  const dialog = await screen.findByRole("dialog", { name: "Lançamento" });
  expect(within(dialog).getByText(/já foi aprovado/)).toBeVisible();
  expect(within(dialog).queryByRole("button", { name: "Salvar" })).not.toBeInTheDocument();
});

it("inicia o timer na issue de um bloco", async () => {
  const { calls, client } = renderPage([entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z")]);
  fireEvent.keyDown(await screen.findByRole("button", { name: /09:00–10:30/ }), { key: "Enter" });
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "▶ Timer nesta issue" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(calls.find((c) => c.path === "/timer/start")!.body).toEqual({ jiraIssueKey: "PROJ-1" });
  expect(client.getQueryData<TimerState>(TIMER_QUERY_KEY)?.status).toBe("running");
});

it("recarrega os blocos quando o timer muda", async () => {
  const { calls, client } = renderPage([]);
  await waitFor(() => expect(entryCalls(calls, "GET")).toHaveLength(1));
  act(() => {
    client.setQueryData<TimerState>(TIMER_QUERY_KEY, {
      status: "paused",
      description: "",
      accumulatedSec: 60,
      serverTime: NOW,
    });
  });
  await waitFor(() => expect(entryCalls(calls, "GET")).toHaveLength(2));
});

it("troca de semana, vai para um dia e volta para hoje", async () => {
  const { calls } = renderPage([]);
  await screen.findByRole("heading", { name: "30/11 a 06/12" });

  fireEvent.click(screen.getByRole("button", { name: "Próxima semana" }));
  expect(await screen.findByRole("heading", { name: "07/12 a 13/12" })).toBeVisible();
  await waitFor(() => expect(entryCalls(calls, "GET").at(-1)!.search.get("from")).toBe("2026-12-07T03:00:00.000Z"));
  expect(window.location.search).toBe("?dia=2026-12-08");

  fireEvent.keyDown(window, { key: "ArrowLeft" });
  expect(await screen.findByRole("heading", { name: "30/11 a 06/12" })).toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: /qui\..*03\/12/ }));
  expect(await screen.findByRole("heading", { name: "quinta-feira, 3 de dezembro" })).toBeVisible();
  expect(screen.queryByTestId("column-2026-12-02")).not.toBeInTheDocument();
  expect(window.location.search).toBe("?dia=2026-12-03&visao=dia");

  fireEvent.click(screen.getByRole("button", { name: "Hoje" }));
  expect(await screen.findByRole("heading", { name: "terça-feira, 1 de dezembro" })).toBeVisible();
});

it("lista a semana em tabela e adiciona num dia", async () => {
  renderPage([
    entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z", { description: "Revisão" }),
    entry("02", "2026-12-02T12:00:00Z", "2026-12-02T12:45:00Z"),
  ]);
  fireEvent.click(await screen.findByRole("button", { name: "Lista" }));

  const tuesday = screen.getByRole("rowgroup", { name: "ter. 01/12" });
  expect(within(tuesday).getByText("Revisão")).toBeVisible();
  expect(within(tuesday).getAllByText("1h30")).toHaveLength(2); // total do dia e linha
  expect(within(screen.getByRole("rowgroup", { name: "qua. 02/12" })).getAllByText("0h45")).toHaveLength(2);
  expect(within(screen.getByRole("rowgroup", { name: "seg. 30/11" })).getByText("Nada lançado.")).toBeVisible();

  fireEvent.click(
    within(screen.getByRole("rowgroup", { name: "sex. 04/12" })).getByRole("button", { name: "+ Adicionar" }),
  );
  const dialog = await screen.findByRole("dialog", { name: "Novo lançamento" });
  expect(within(dialog).getByLabelText("Dia")).toHaveValue("2026-12-04");
  expect(within(dialog).getByLabelText("Início")).toHaveValue("09:00");
  expect(within(dialog).getByLabelText("Fim")).toHaveValue("10:00");
});

it("cria pelo botão digitando horários que passam da meia-noite", async () => {
  const { calls } = renderPage([]);
  await waitFor(() => expect(entryCalls(calls, "GET")).toHaveLength(1));
  fireEvent.click(screen.getByRole("button", { name: "Lançamento" }));
  const dialog = await screen.findByRole("dialog", { name: "Novo lançamento" });
  expect(within(dialog).getByLabelText("Dia")).toHaveValue("2026-12-01");
  expect(within(dialog).getByLabelText("Início")).toHaveValue("12:00");

  fireEvent.change(within(dialog).getByLabelText("Início"), { target: { value: "22:00" } });
  fireEvent.change(within(dialog).getByLabelText("Fim"), { target: { value: "01:30" } });
  expect(within(dialog).getByText(/3h30 · termina no dia seguinte às 01:30/)).toBeVisible();
  fireEvent.click(await within(dialog).findByRole("option", { name: /PROJ-2/ }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Salvar" }));

  await waitFor(() => expect(entryCalls(calls, "POST")).toHaveLength(1));
  expect(entryCalls(calls, "POST")[0]!.body).toMatchObject({
    startedAt: "2026-12-02T01:00:00.000Z",
    endedAt: "2026-12-02T04:30:00.000Z",
  });
});

// ---------- Sugestões do Outlook (M14) ----------

function suggestion(id: string, subject: string, startsAt: string, endsAt: string): CalendarSuggestion {
  return {
    id: `0193a000-0000-7000-8000-0000000002${id}`,
    source: "outlook",
    subject,
    startsAt,
    endsAt,
    location: "Teams",
    organizer: "Carla",
    webLink: `https://outlook.office365.com/owa/?itemid=${id}`,
    status: "open",
  };
}

function withSuggestions(list: CalendarSuggestion[]) {
  let items = [...list];
  return (call: Call): Response | undefined => {
    if (call.path === "/calendar-suggestions" && call.method === "GET") return json({ items });
    const m = /^\/calendar-suggestions\/(.+)\/(accept|dismiss)$/.exec(call.path);
    if (m && call.method === "POST") {
      const s = items.find((x) => x.id === m[1])!;
      items = items.filter((x) => x.id !== m[1]);
      const body = call.body as { timeEntryId?: string } | undefined;
      return json({
        ...s,
        status: m[2] === "accept" ? "accepted" : "dismissed",
        ...(body?.timeEntryId ? { timeEntryId: body.timeEntryId } : {}),
      });
    }
    return undefined;
  };
}

it("mostra as reuniões do Outlook como blocos tracejados, menos as já lançadas", async () => {
  const { calls } = renderPage(
    [entry("01", "2026-12-01T12:00:00Z", "2026-12-01T13:00:00Z")],
    withSuggestions([
      suggestion("01", "Daily", "2026-12-02T12:00:00Z", "2026-12-02T12:15:00Z"),
      // Coberta pelo bloco das 09:00: a pessoa já lançou.
      suggestion("02", "Já lançada", "2026-12-01T12:00:00Z", "2026-12-01T12:45:00Z"),
      suggestion("03", "", "2026-12-03T17:00:00Z", "2026-12-03T18:00:00Z"),
    ]),
  );

  const daily = await screen.findByRole("button", { name: "Sugestão do Outlook: Daily, 09:00–09:15" });
  expect(daily).toHaveClass("suggestion-block");
  expect(within(screen.getByTestId("column-2026-12-02")).getByText("Daily")).toBeVisible();
  expect(screen.getByRole("button", { name: /Sugestão do Outlook: Reunião sem assunto, 14:00–15:00/ })).toBeVisible();
  expect(screen.queryByRole("button", { name: /Já lançada/ })).not.toBeInTheDocument();
  // Sugestão não conta nos totais.
  expect(within(screen.getByTestId("head-2026-12-02")).getByLabelText("Total do dia: 0h")).toBeVisible();
  expect(screen.getByText(/blocos tracejados são reuniões do Outlook/)).toBeVisible();

  const get = calls.find((c) => c.path === "/calendar-suggestions")!;
  expect(get.search.get("from")).toBe("2026-11-30T03:00:00.000Z");
  expect(get.search.get("to")).toBe("2026-12-07T03:00:00.000Z");
});

it("lança uma reunião sugerida com o horário e o assunto dela", async () => {
  const { calls } = renderPage(
    [],
    withSuggestions([suggestion("01", "Daily", "2026-12-02T12:00:00Z", "2026-12-02T12:15:00Z")]),
  );
  layoutColumns();
  const block = await screen.findByRole("button", { name: /Sugestão do Outlook: Daily/ });
  // Clicar na sugestão não começa um bloco novo na coluna.
  fireEvent.pointerDown(block, at(2, 9 * 60 + 5));
  fireEvent.pointerUp(block, at(2, 9 * 60 + 5));
  fireEvent.click(block);

  const dialog = await screen.findByRole("dialog", { name: "Lançar reunião do Outlook" });
  expect(dialog).toHaveTextContent("Daily · 09:00–09:15 · Teams · organizada por Carla");
  expect(within(dialog).getByRole("link", { name: "abrir no Outlook" })).toHaveAttribute(
    "href",
    "https://outlook.office365.com/owa/?itemid=01",
  );
  expect(within(dialog).getByLabelText("Dia")).toHaveValue("2026-12-02");
  expect(within(dialog).getByLabelText("Início")).toHaveValue("09:00");
  expect(within(dialog).getByLabelText("Fim")).toHaveValue("09:15");
  expect(within(dialog).getByLabelText("Descrição")).toHaveValue("Daily");

  fireEvent.click(await within(dialog).findByRole("option", { name: /PROJ-2/ }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Salvar" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

  expect(entryCalls(calls, "POST")[0]!.body).toEqual({
    startedAt: "2026-12-02T12:00:00.000Z",
    endedAt: "2026-12-02T12:15:00.000Z",
    description: "Daily",
    jiraIssueKey: "PROJ-2",
  });
  await waitFor(() => expect(calls.some((c) => c.path.endsWith("/accept"))).toBe(true));
  const accept = calls.find((c) => c.path.endsWith("/accept"))!;
  expect(accept.path).toBe("/calendar-suggestions/0193a000-0000-7000-8000-000000000201/accept");
  expect(accept.body).toEqual({ timeEntryId: "0193a000-0000-7000-8000-000000000199" });
  await waitFor(() => expect(screen.queryByRole("button", { name: /Sugestão do Outlook/ })).not.toBeInTheDocument());
  expect(await screen.findByRole("button", { name: /PROJ-2 Tela de relatórios, 09:00–09:15/ })).toBeVisible();
});

it("ignora uma reunião sugerida", async () => {
  const { calls } = renderPage(
    [],
    withSuggestions([suggestion("01", "Almoço com o time", "2026-12-02T15:00:00Z", "2026-12-02T16:00:00Z")]),
  );
  fireEvent.click(await screen.findByRole("button", { name: /Sugestão do Outlook: Almoço/ }));
  const dialog = await screen.findByRole("dialog", { name: "Lançar reunião do Outlook" });
  fireEvent.click(within(dialog).getByRole("button", { name: "Ignorar reunião" }));

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await waitFor(() => expect(screen.queryByRole("button", { name: /Sugestão do Outlook/ })).not.toBeInTheDocument());
  expect(calls.find((c) => c.path.endsWith("/dismiss"))?.method).toBe("POST");
  expect(entryCalls(calls, "POST")).toHaveLength(0);
});
