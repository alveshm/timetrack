import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type JiraWorklogSummary } from "@timetrack/api-client";
import type { ReactNode } from "react";
import { WorklogSummaryCard, WorklogSyncBadge } from "./WorklogSync";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function setup(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  api.use(csrfMiddleware(() => "csrf-123"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrap = (ui: ReactNode) => render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
  return { api, wrap };
}

const entryId = "0193a000-0000-7000-8000-000000000001";

it("mostra o estado do envio de cada bloco", () => {
  const { api, wrap } = setup(async () => json({}));
  const { rerender } = wrap(<WorklogSyncBadge api={api} entryId={entryId} sync={{ status: "synced" }} />);
  expect(screen.getByText("No Jira")).toBeInTheDocument();

  const client = new QueryClient();
  rerender(
    <QueryClientProvider client={client}>
      <WorklogSyncBadge api={api} entryId={entryId} sync={{ status: "pending" }} />
    </QueryClientProvider>,
  );
  expect(screen.getByText("Enviando ao Jira…")).toBeInTheDocument();

  rerender(
    <QueryClientProvider client={client}>
      <WorklogSyncBadge api={api} entryId={entryId} />
    </QueryClientProvider>,
  );
  expect(screen.queryByText(/Jira/)).not.toBeInTheDocument();
});

it("reenvia um bloco parado com o token anti-CSRF", async () => {
  const calls: string[] = [];
  const { api, wrap } = setup(async (req) => {
    calls.push(`${req.method} ${new URL(req.url).pathname}`);
    expect(req.headers.get("X-CSRF-Token")).toBe("csrf-123");
    return json({ status: "pending" }, 202);
  });
  const retried = vi.fn();
  wrap(
    <WorklogSyncBadge
      api={api}
      entryId={entryId}
      sync={{ status: "failed", errorCode: "not_connected", error: "conecte o Jira" }}
      onRetried={retried}
    />,
  );
  expect(screen.getByRole("status")).toHaveTextContent("conecte o Jira; o envio volta sozinho depois");

  fireEvent.click(screen.getByRole("button", { name: "Reenviar" }));
  expect(await screen.findByText("Enviando ao Jira…")).toBeInTheDocument();
  expect(calls).toEqual([`POST /api/v1/time-entries/${entryId}/jira-sync`]);
  expect(retried).toHaveBeenCalledWith({ status: "pending" });
});

it("resume os envios e lista os parados para reenviar", async () => {
  let summary: JiraWorklogSummary = {
    pending: 0,
    synced: 12,
    failed: 1,
    failedItems: [
      {
        entryId,
        jiraIssue: { key: "PROJ-7", summary: "Contrato", projectKey: "PROJ" },
        startedAt: "2026-12-01T12:00:00Z",
        endedAt: "2026-12-01T13:00:00Z",
        durationMin: 60,
        deleted: false,
        errorCode: "issue_not_found",
        error: "a issue não existe mais",
      },
    ],
  };
  const { api, wrap } = setup(async (req) => {
    if (req.method === "POST") {
      summary = { pending: 1, synced: 12, failed: 0, failedItems: [] };
      return json({ status: "pending" }, 202);
    }
    return json(summary);
  });
  wrap(<WorklogSummaryCard api={api} />);

  expect(await screen.findByText("12 no Jira")).toBeInTheDocument();
  expect(screen.getByText(/1 parados/)).toBeInTheDocument();
  expect(screen.getByText("PROJ-7")).toBeInTheDocument();
  expect(screen.getByText(/perdeu o acesso/)).toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Reenviar" }));
  await waitFor(() => expect(screen.getByText(/1 enviando/)).toBeInTheDocument());
  expect(screen.queryByText("PROJ-7")).not.toBeInTheDocument();
});

it("não aparece para quem ainda não lançou em issues", async () => {
  const seen = vi.fn();
  const { api, wrap } = setup(async () => {
    seen();
    return json({ pending: 0, synced: 0, failed: 0, failedItems: [] });
  });
  const { container } = wrap(<WorklogSummaryCard api={api} />);
  await waitFor(() => expect(seen).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});
