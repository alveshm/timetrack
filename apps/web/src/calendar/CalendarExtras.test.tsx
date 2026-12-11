import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createApiClient, type Me, type TimeEntry, type Timesheet } from "@timetrack/api-client";
import { ToastProvider } from "../ui/ToastProvider";
import { CalendarPage } from "./CalendarPage";
import { copyCandidates } from "./copyWeek";

/**
 * Funcionalidades em volta do calendário: copiar a semana anterior, duplicar,
 * desfazer a exclusão, o painel com a meta e o envio da semana, e o atalho N.
 */

const NOW = "2026-12-01T15:00:00Z"; // terça, 12:00 em São Paulo
const TZ = "America/Sao_Paulo";

const me: Me = {
  id: "0193a000-0000-7000-8000-000000000001",
  email: "ana@empresa.com",
  name: "Ana",
  role: "member",
  timezone: TZ,
  organization: { id: "0193a000-0000-7000-8000-0000000000aa", name: "Empresa" },
  csrfToken: "csrf-123",
};

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

let seq = 0;
function entry(startedAt: string, endedAt: string | null, extra: Partial<TimeEntry> = {}): TimeEntry {
  seq++;
  return {
    id: `0193a000-0000-7000-8000-${String(seq).padStart(12, "0")}`,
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

type Call = { method: string; path: string; body: unknown };

function sheet(status: Timesheet["status"]): Timesheet {
  return {
    user: { id: me.id, name: me.name },
    weekStart: "2026-11-30",
    timezone: TZ,
    status,
    totalMin: 90,
    entryCount: 1,
    comment: "",
    entries: [],
  };
}

/** API falsa: lançamentos por intervalo, lote, exclusão e a semana na aprovação. */
function fakeApi(initial: TimeEntry[]) {
  let items = [...initial];
  let sheetStatus: Timesheet["status"] = "draft";
  const calls: Call[] = [];
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      const url = new URL(req.url);
      const path = url.pathname.replace("/api/v1", "");
      const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.text();
      calls.push({ method: req.method, path, body: text ? JSON.parse(text) : undefined });
      if (path === "/time-entries" && req.method === "GET") {
        const from = Date.parse(url.searchParams.get("from")!);
        const to = Date.parse(url.searchParams.get("to")!);
        return json({
          items: items.filter((e) => Date.parse(e.startedAt) < to && Date.parse(e.endedAt ?? NOW) > from),
        });
      }
      if (path === "/time-entries/bulk") {
        const body = JSON.parse(text) as { items: { startedAt: string; endedAt: string; jiraIssueKey: string }[] };
        const created = body.items.map((b) => entry(b.startedAt, b.endedAt));
        items = [...items, ...created];
        return json({ items: created }, 201);
      }
      if (path === "/time-entries" && req.method === "POST") {
        const b = JSON.parse(text) as { startedAt: string; endedAt: string };
        const created = entry(b.startedAt, b.endedAt);
        items = [...items, created];
        return json(created, 201);
      }
      const m = /^\/time-entries\/(.+)$/.exec(path);
      if (m && req.method === "DELETE") {
        items = items.filter((x) => x.id !== m[1]);
        return new Response(null, { status: 204 });
      }
      if (path === "/timesheets/2026-11-30") return json(sheet(sheetStatus));
      if (path === "/timesheets/2026-11-30/submit") {
        sheetStatus = "submitted";
        return json(sheet("submitted"));
      }
      if (path === "/timesheets/2026-11-30/withdraw") {
        sheetStatus = "draft";
        return json(sheet("draft"));
      }
      if (path === "/activities") return json({ items: [] });
      if (path === "/jira/issues/picker") return json({ recent: [], assigned: [], results: [] });
      return json({ code: "not_found", message: "não achei" }, 404);
    },
  });
  return { api, calls };
}

function renderPage(entries: TimeEntry[]) {
  const { api, calls } = fakeApi(entries);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <CalendarPage api={api} me={me} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return { calls };
}

beforeEach(() => {
  seq = 0;
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(NOW));
  window.history.replaceState(null, "", "/");
  window.localStorage.clear();
});

afterEach(() => {
  vi.useRealTimers();
});

it("copia a semana anterior pulando o horário ocupado e desfaz", async () => {
  const { calls } = renderPage([
    // Semana anterior: segunda 09:00–10:00 e terça 09:30–10:00 (São Paulo).
    entry("2026-11-23T12:00:00Z", "2026-11-23T13:00:00Z", { description: "Daily e código" }),
    entry("2026-11-24T12:30:00Z", "2026-11-24T13:00:00Z", {
      jiraIssue: { key: "OPS-7", summary: "Migrar o banco", projectKey: "OPS" },
    }),
    // Esta semana: terça 09:00–10:30 ocupa o horário do segundo.
    entry("2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z"),
  ]);

  fireEvent.click(await screen.findByRole("button", { name: "Copiar semana anterior" }));
  const dialog = await screen.findByRole("dialog", { name: "Copiar a semana anterior" });
  const list = await within(dialog).findByRole("list", { name: "Blocos da semana anterior" });
  const [monday, tuesday] = within(list).getAllByRole("checkbox");
  expect(monday).toBeChecked();
  expect(tuesday).toBeDisabled();
  expect(within(list).getByText(/já tem lançamento nesse horário/)).toBeVisible();

  fireEvent.click(within(dialog).getByRole("button", { name: "Copiar 1 bloco" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  const bulk = calls.find((c) => c.path === "/time-entries/bulk")!;
  expect(bulk.body).toEqual({
    items: [
      {
        startedAt: "2026-11-30T12:00:00.000Z",
        endedAt: "2026-11-30T13:00:00.000Z",
        description: "Daily e código",
        jiraIssueKey: "PROJ-1",
      },
    ],
  });

  const toast = await screen.findByText("1 bloco copiado da semana anterior.");
  fireEvent.click(within(toast.closest(".toast") as HTMLElement).getByRole("button", { name: "Desfazer" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(1));
});

it("exclui um bloco e desfaz criando de novo", async () => {
  const { calls } = renderPage([
    entry("2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z", { description: "Revisão" }),
  ]);
  fireEvent.keyDown(await screen.findByRole("button", { name: /09:00–10:30/ }), { key: "Enter" });
  const dialog = await screen.findByRole("dialog", { name: "Editar lançamento" });
  fireEvent.click(within(dialog).getByRole("button", { name: "Excluir" }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Confirmar exclusão" }));

  fireEvent.click(await screen.findByRole("button", { name: "Desfazer" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "POST")).toHaveLength(1));
  expect(calls.find((c) => c.method === "POST")!.body).toEqual({
    startedAt: "2026-12-01T12:00:00Z",
    endedAt: "2026-12-01T13:30:00Z",
    description: "Revisão",
    jiraIssueKey: "PROJ-1",
  });
  expect(await screen.findByRole("button", { name: /09:00–10:30/ })).toBeVisible();
});

it("duplica um bloco logo depois dele, com a mesma issue e descrição", async () => {
  renderPage([entry("2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z", { description: "Revisão" })]);
  fireEvent.keyDown(await screen.findByRole("button", { name: /09:00–10:30/ }), { key: "Enter" });
  fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Duplicar" }));

  const dialog = await screen.findByRole("dialog", { name: "Duplicar lançamento" });
  expect(within(dialog).getByLabelText("Início")).toHaveValue("10:30");
  expect(within(dialog).getByLabelText("Fim")).toHaveValue("12:00");
  expect(within(dialog).getByLabelText("Descrição")).toHaveValue("Revisão");
  expect(within(dialog).getByText("PROJ-1")).toBeVisible();
});

it("mostra a meta da semana, ajusta a meta e envia a semana para aprovação", async () => {
  const { calls } = renderPage([entry("2026-12-01T12:00:00Z", "2026-12-01T13:30:00Z")]);
  const summary = await screen.findByRole("complementary", { name: "Resumo da semana" });
  expect(await within(summary).findByText("Faltam 38h30.")).toBeVisible();
  expect(within(summary).getByText("de 40h")).toBeVisible();
  expect(within(summary).getByRole("progressbar", { name: "Progresso da meta da semana" })).toHaveAttribute(
    "aria-valuenow",
    "4",
  );
  // Horas por projeto.
  expect(within(summary).getByText("PROJ")).toBeVisible();

  fireEvent.click(within(summary).getByRole("button", { name: "Ajustar" }));
  fireEvent.change(within(summary).getByLabelText("Horas por dia útil"), { target: { value: "6" } });
  fireEvent.click(within(summary).getByLabelText("Sex"));
  fireEvent.click(within(summary).getByRole("button", { name: "Salvar meta" }));
  expect(await within(summary).findByText("de 24h")).toBeVisible();
  expect(JSON.parse(window.localStorage.getItem(`timetrack:goals:${me.id}`)!)).toEqual({
    dailyMin: 360,
    workDays: [1, 2, 3, 4],
  });

  fireEvent.click(await within(summary).findByRole("button", { name: "Enviar semana para aprovação" }));
  expect(await within(summary).findByText("Aguardando aprovação")).toBeVisible();
  expect(calls.some((c) => c.method === "POST" && c.path === "/timesheets/2026-11-30/submit")).toBe(true);

  // O aviso oferece desfazer o envio.
  fireEvent.click(await screen.findByRole("button", { name: "Desfazer" }));
  expect(await within(summary).findByText("Rascunho")).toBeVisible();
});

it("abre um lançamento novo pelo atalho N e troca a visão por S, D e L", async () => {
  renderPage([]);
  await screen.findByRole("heading", { name: "30/11 a 06/12" });
  fireEvent.keyDown(window, { key: "d" });
  expect(await screen.findByRole("heading", { name: "terça-feira, 1 de dezembro" })).toBeVisible();
  fireEvent.keyDown(window, { key: "l" });
  expect(await screen.findByRole("rowgroup", { name: "ter. 01/12" })).toBeVisible();
  fireEvent.keyDown(window, { key: "s" });
  expect(await screen.findByRole("heading", { name: "30/11 a 06/12" })).toBeVisible();

  fireEvent.keyDown(window, { key: "n" });
  expect(await screen.findByRole("dialog", { name: "Novo lançamento" })).toBeVisible();
});

it("calcula a cópia no mesmo horário de parede e marca o que fica depois do timer", () => {
  const prev = [
    entry("2026-11-24T12:00:00Z", "2026-11-24T13:00:00Z"),
    entry("2026-11-25T17:00:00Z", "2026-11-25T18:00:00Z"),
    entry("2026-11-26T12:00:00Z", null), // rodando: não copia
  ];
  const running = entry("2026-12-02T15:00:00Z", null);
  const out = copyCandidates(prev, [running], TZ, Date.parse(NOW));
  expect(out).toHaveLength(2);
  expect(out[0]!.body.startedAt).toBe("2026-12-01T12:00:00.000Z");
  expect(out[0]!.skip).toBeUndefined();
  expect(out[1]!.body.startedAt).toBe("2026-12-02T17:00:00.000Z");
  expect(out[1]!.skip).toBe("depois do início do timer rodando");
});
