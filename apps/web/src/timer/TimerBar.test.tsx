import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createApiClient, type TimeEntry, type TimerState } from "@timetrack/api-client";
import { TimerBar } from "./TimerBar";
import { type OpenTimerEvents, elapsedSec, formatElapsed } from "./timerState";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const idle: TimerState = { status: "idle", description: "", accumulatedSec: 0, serverTime: new Date().toISOString() };

function running(startedAgoSec: number, accumulatedSec = 0): TimerState {
  const now = Date.now();
  const startedAt = new Date(now - startedAgoSec * 1000).toISOString();
  return {
    status: "running",
    jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
    description: "",
    accumulatedSec,
    serverTime: new Date(now).toISOString(),
    sessionStartedAt: startedAt,
    entry: {
      id: "0193a000-0000-7000-8000-000000000010",
      jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
      startedAt,
      endedAt: null,
      durationMin: null,
      description: "",
      source: "timer",
      status: "draft",
      version: 1,
      createdAt: startedAt,
      updatedAt: startedAt,
    },
  };
}

function paused(accumulatedSec: number, extra: Partial<TimerState> = {}): TimerState {
  return {
    status: "paused",
    jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
    description: "",
    accumulatedSec,
    serverTime: new Date().toISOString(),
    ...extra,
  };
}

/** Fluxo de eventos falso: o teste empurra estados como se viessem de outra aba. */
function fakeEvents() {
  let push: (s: TimerState) => void = () => {};
  const open: OpenTimerEvents = (onState) => {
    push = onState;
    return () => {
      push = () => {};
    };
  };
  return { open, push: (s: TimerState) => act(() => push(s)) };
}

function renderBar(apiFetch: (req: Request) => Promise<Response>, events = fakeEvents(), notify = vi.fn()) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: apiFetch });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <TimerBar api={api} openEvents={events.open} notify={notify} />
    </QueryClientProvider>,
  );
  return { events, notify };
}

afterEach(() => {
  document.title = "";
});

it("formata o tempo corrido", () => {
  expect(formatElapsed(0)).toBe("0:00:00");
  expect(formatElapsed(3725)).toBe("1:02:05");
  const s = running(90, 600);
  expect(Math.round(elapsedSec(s, Date.now(), 0))).toBe(690);
  // Relógio do navegador 1 min atrasado em relação ao servidor.
  expect(Math.round(elapsedSec(s, Date.now() - 60_000, 60_000))).toBe(690);
  expect(elapsedSec(paused(300), Date.now(), 0)).toBe(300);
});

const proj1Issue = {
  id: "10001",
  key: "PROJ-1",
  summary: "Corrigir o login",
  projectKey: "PROJ",
  projectName: "Projeto",
  issueType: "Tarefa",
  statusCategory: "indeterminate",
  url: "https://empresa.atlassian.net/browse/PROJ-1",
};

/** Lançamentos recentes para os atalhos "Recentes" da barra. */
function recentEntry(id: string, startedAt: string, target: Partial<TimeEntry>) {
  return {
    id: `0193a000-0000-7000-8000-0000000002${id}`,
    startedAt,
    endedAt: new Date(Date.parse(startedAt) + 3_600_000).toISOString(),
    durationMin: 60,
    description: "",
    source: "manual",
    status: "draft",
    version: 1,
    createdAt: startedAt,
    updatedAt: startedAt,
    ...target,
  } satisfies TimeEntry;
}

it("dá play numa issue escolhida no seletor e pausa", async () => {
  const calls: { method: string; path: string; body: string }[] = [];
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    calls.push({ method: req.method, path, body: await req.text() });
    if (path === "/timer") return json(idle);
    if (path === "/jira/issues/picker") return json({ recent: [proj1Issue], assigned: [], results: [] });
    if (path === "/timer/start") return json(running(0));
    if (path === "/timer/pause") return json(paused(1800));
    return json({}, 404);
  });

  const picker = await screen.findByRole("combobox", { name: "Iniciar o timer numa issue" });
  fireEvent.focus(picker);
  fireEvent.click(await screen.findByRole("option", { name: /PROJ-1/ }));

  expect(await screen.findByRole("button", { name: "Pausar" })).toBeInTheDocument();
  expect(screen.getByText("PROJ-1")).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:00:0");
  expect(document.title).toMatch(/^▶ 0:00:0\d PROJ-1/);
  expect(calls).toContainEqual({ method: "POST", path: "/timer/start", body: JSON.stringify({ jiraIssueKey: "PROJ-1" }) });

  fireEvent.click(screen.getByRole("button", { name: "Pausar" }));
  expect(await screen.findByRole("button", { name: "Continuar" })).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:30:00");
  expect(document.title).toMatch(/^⏸ 0:30:00 PROJ-1/);
});

it("retoma uma issue recente com um clique", async () => {
  const bodies: string[] = [];
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    if (path === "/timer") return json(idle);
    if (path === "/time-entries") {
      const now = Date.now();
      return json({
        items: [
          recentEntry("01", new Date(now - 3 * 86_400_000).toISOString(), {
            jiraIssue: { key: "OPS-7", summary: "Migrar o banco", projectKey: "OPS" },
          }),
          recentEntry("02", new Date(now - 86_400_000).toISOString(), {
            jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
          }),
          recentEntry("03", new Date(now - 2 * 86_400_000).toISOString(), {
            jiraIssue: { key: "PROJ-1", summary: "Corrigir o login", projectKey: "PROJ" },
          }),
        ],
      });
    }
    if (path === "/activities") {
      return json({ items: [{ id: "0193a000-0000-7000-8000-0000000000c1", name: "Reunião interna", billable: false, active: true }] });
    }
    if (path === "/timer/start") {
      bodies.push(await req.text());
      return json(running(0));
    }
    return json({}, 404);
  });

  const recents = await screen.findByRole("group", { name: "Retomar uma issue recente" });
  const chips = within(recents).getAllByRole("button");
  // A mais recente primeiro, sem repetir.
  expect(chips.map((c) => c.textContent)).toEqual(["PROJ-1Corrigir o login", "OPS-7Migrar o banco"]);
  fireEvent.click(chips[1]!);
  await waitFor(() => expect(bodies).toEqual([JSON.stringify({ jiraIssueKey: "OPS-7" })]));
});

it("dá play numa atividade interna", async () => {
  const bodies: string[] = [];
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    if (path === "/timer") return json(idle);
    if (path === "/activities") {
      return json({ items: [{ id: "0193a000-0000-7000-8000-0000000000c1", name: "Reunião interna", billable: false, active: true }] });
    }
    if (path === "/timer/start") {
      bodies.push(await req.text());
      return json(running(0));
    }
    return json({}, 404);
  });

  const select = await screen.findByRole("combobox", { name: "Iniciar o timer numa atividade interna" });
  await screen.findByRole("option", { name: "Reunião interna" });
  fireEvent.change(select, { target: { value: "0193a000-0000-7000-8000-0000000000c1" } });
  await waitFor(() => expect(bodies).toEqual([JSON.stringify({ activityId: "0193a000-0000-7000-8000-0000000000c1" })]));
});

it("continua o timer pausado mandando {} e avisa do trecho descartado", async () => {
  let body = "";
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    if (path === "/timer") return json(running(30));
    if (path === "/timer/pause") return json({ ...paused(0), discardedShortSegment: true });
    if (path === "/timer/start") {
      body = await req.text();
      return json(running(0));
    }
    return json({}, 404);
  });

  fireEvent.click(await screen.findByRole("button", { name: "Pausar" }));
  expect(await screen.findByText("O trecho tinha menos de 1 minuto e foi descartado.")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Continuar" }));
  await waitFor(() => expect(body).toBe("{}"));
});

it("pausa e continua pelo atalho P", async () => {
  const paths: string[] = [];
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    if (req.method === "POST") paths.push(path);
    if (path === "/timer") return json(running(30));
    if (path === "/timer/pause") return json(paused(30));
    if (path === "/timer/start") return json(running(0));
    return json({}, 404);
  });

  await screen.findByRole("button", { name: "Pausar" });
  fireEvent.keyDown(window, { key: "p" });
  await screen.findByRole("button", { name: "Continuar" });
  fireEvent.keyDown(window, { key: "P" });
  await screen.findByRole("button", { name: "Pausar" });
  expect(paths).toEqual(["/timer/pause", "/timer/start"]);
});

it("segue o que acontece em outras abas", async () => {
  const { events } = renderBar(async () => json(idle));
  expect(await screen.findByRole("combobox", { name: "Iniciar o timer numa issue" })).toBeInTheDocument();

  events.push(running(65, 120));
  expect(await screen.findByText("Corrigir o login")).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:03:0");

  events.push(idle);
  expect(await screen.findByRole("combobox", { name: "Iniciar o timer numa issue" })).toBeInTheDocument();
  expect(document.title).toBe("");
});

it("avisa do timer esquecido uma vez e do timer pausado à meia-noite", async () => {
  const { events, notify } = renderBar(async () => json(running(5 * 3600)));
  expect(await screen.findByRole("button", { name: "Pausar" })).toBeInTheDocument();
  expect(notify).not.toHaveBeenCalled();

  const forgotten = { ...running(5 * 3600), forgottenAt: new Date().toISOString() };
  events.push(forgotten);
  expect(await screen.findByText(/Ainda está trabalhando nisso\?/)).toBeInTheDocument();
  expect(notify).toHaveBeenCalledTimes(1);
  events.push({ ...forgotten, serverTime: new Date().toISOString() });
  expect(notify).toHaveBeenCalledTimes(1);

  events.push(paused(7 * 3600, { autoPausedAt: new Date().toISOString() }));
  expect(await screen.findByText(/pausado à meia-noite/)).toBeInTheDocument();
});

it("mostra o erro da API ao dar play", async () => {
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    if (path === "/timer") return json(idle);
    if (path === "/jira/issues/picker") return json({ recent: [proj1Issue], assigned: [], results: [] });
    return json({ code: "overlap", message: "você já tem um lançamento agora ou mais tarde" }, 409);
  });
  fireEvent.focus(await screen.findByRole("combobox", { name: "Iniciar o timer numa issue" }));
  fireEvent.click(await screen.findByRole("option", { name: /PROJ-1/ }));
  expect(await screen.findByRole("alert")).toHaveTextContent("você já tem um lançamento agora ou mais tarde");
});
