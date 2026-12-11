import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, type TimerState } from "@timetrack/api-client";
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

it("dá play numa issue e pausa", async () => {
  const calls: { method: string; path: string; body: string }[] = [];
  renderBar(async (req) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    calls.push({ method: req.method, path, body: await req.text() });
    if (path === "/timer") return json(idle);
    if (path === "/timer/start") return json(running(0));
    if (path === "/timer/pause") return json(paused(1800));
    return json({}, 404);
  });

  expect(await screen.findByText("Nenhum timer rodando")).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Chave da issue"), { target: { value: "proj-1" } });
  fireEvent.click(screen.getByRole("button", { name: "▶ Iniciar" }));

  expect(await screen.findByRole("button", { name: "⏸ Pausar" })).toBeInTheDocument();
  expect(screen.getByText("PROJ-1")).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:00:0");
  expect(document.title).toMatch(/^▶ 0:00:0\d PROJ-1/);
  expect(calls).toContainEqual({ method: "POST", path: "/timer/start", body: JSON.stringify({ jiraIssueKey: "proj-1" }) });

  fireEvent.click(screen.getByRole("button", { name: "⏸ Pausar" }));
  expect(await screen.findByRole("button", { name: "▶ Continuar" })).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:30:00");
  expect(document.title).toMatch(/^⏸ 0:30:00 PROJ-1/);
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

  fireEvent.click(await screen.findByRole("button", { name: "⏸ Pausar" }));
  expect(await screen.findByText("O trecho tinha menos de 1 minuto e foi descartado.")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "▶ Continuar" }));
  await waitFor(() => expect(body).toBe("{}"));
});

it("segue o que acontece em outras abas", async () => {
  const { events } = renderBar(async () => json(idle));
  expect(await screen.findByText("Nenhum timer rodando")).toBeInTheDocument();

  events.push(running(65, 120));
  expect(await screen.findByText("Corrigir o login")).toBeInTheDocument();
  expect(screen.getByRole("timer")).toHaveTextContent("0:03:0");

  events.push(idle);
  expect(await screen.findByText("Nenhum timer rodando")).toBeInTheDocument();
  expect(document.title).toBe("");
});

it("avisa do timer esquecido uma vez e do timer pausado à meia-noite", async () => {
  const { events, notify } = renderBar(async () => json(running(5 * 3600)));
  expect(await screen.findByRole("button", { name: "⏸ Pausar" })).toBeInTheDocument();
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
    return json({ code: "overlap", message: "você já tem um lançamento agora ou mais tarde" }, 409);
  });
  fireEvent.change(await screen.findByLabelText("Chave da issue"), { target: { value: "PROJ-1" } });
  fireEvent.click(screen.getByRole("button", { name: "▶ Iniciar" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("você já tem um lançamento agora ou mais tarde");
});
