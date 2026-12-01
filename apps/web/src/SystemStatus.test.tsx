import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { createApiClient, type Health } from "@timetrack/api-client";
import { SystemStatus } from "./SystemStatus";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderWith(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <SystemStatus api={api} />
    </QueryClientProvider>,
  );
}

const version = { version: "0.1.0", commit: "abc123" };

it("mostra o estado saudável e a versão", async () => {
  const health: Health = { status: "ok", checks: { database: { status: "ok", latencyMs: 2 } } };
  renderWith(async (req) => json(req.url.endsWith("/health") ? health : version));

  expect(await screen.findByText("Tudo funcionando")).toBeInTheDocument();
  expect(screen.getByText(/API 0\.1\.0 · abc123/)).toBeInTheDocument();
});

it("mostra serviço degradado quando a API responde 503", async () => {
  const health: Health = {
    status: "degraded",
    checks: { database: { status: "degraded", error: "connection refused" } },
  };
  renderWith(async (req) => (req.url.endsWith("/health") ? json(health, 503) : json(version)));

  expect(await screen.findByText("Serviço degradado")).toBeInTheDocument();
  expect(screen.getByText(/connection refused/)).toBeInTheDocument();
});

it("mostra erro quando a API está fora", async () => {
  renderWith(async () => new Response("bad gateway", { status: 502 }));

  expect(await screen.findByRole("alert")).toHaveTextContent("API indisponível");
});
