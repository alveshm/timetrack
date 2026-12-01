import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type OutlookConnection } from "@timetrack/api-client";
import { OutlookIntegration } from "./OutlookIntegration";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function renderWith(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  api.use(csrfMiddleware(() => "csrf-123"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <OutlookIntegration api={api} />
    </QueryClientProvider>,
  );
}

const connectUrl = "/api/v1/integrations/outlook/connect";
const connected: OutlookConnection = {
  status: "connected",
  connectUrl,
  account: { displayName: "Ana Silva", email: "ana@empresa.com" },
  connectedAt: "2026-12-01T12:00:00Z",
  lastSyncedAt: "2026-12-01T12:05:00Z",
  notifications: true,
};

afterEach(() => window.history.replaceState(null, "", "/"));

it("oferece conectar a conta Microsoft", async () => {
  window.history.replaceState(null, "", "/integracoes");
  renderWith(async () => json({ status: "not_connected", connectUrl, notifications: false }));

  const link = await screen.findByRole("link", { name: "Conectar o Outlook" });
  expect(link).toHaveAttribute("href", `${connectUrl}?return_to=%2Fintegracoes`);
  expect(screen.getByText(/sugestões tracejadas no calendário/)).toBeInTheDocument();
});

it("avisa quando não está configurada", async () => {
  renderWith(async () => json({ status: "not_configured", connectUrl, notifications: false }));
  expect(await screen.findByText(/ainda não foi configurada/)).toBeInTheDocument();
  expect(screen.queryByRole("link", { name: "Conectar o Outlook" })).not.toBeInTheDocument();
});

it("mostra a conta, pede leitura e desconecta com o token anti-CSRF", async () => {
  let current: OutlookConnection = connected;
  const calls: string[] = [];
  renderWith(async (req) => {
    calls.push(`${req.method} ${new URL(req.url).pathname}`);
    if (req.method !== "GET") expect(req.headers.get("X-CSRF-Token")).toBe("csrf-123");
    if (req.method === "DELETE") {
      current = { status: "not_connected", connectUrl, notifications: false };
      return new Response(null, { status: 204 });
    }
    if (req.method === "POST") return json(current, 202);
    return json(current);
  });

  expect(await screen.findByText("Ana Silva (ana@empresa.com)")).toBeInTheDocument();
  expect(screen.getByText(/Reuniões novas aparecem em cerca de um minuto/)).toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Sincronizar agora" }));
  expect(await screen.findByText(/Leitura pedida/)).toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Desconectar" }));
  expect(await screen.findByRole("link", { name: "Conectar o Outlook" })).toBeInTheDocument();
  expect(calls).toContain("POST /api/v1/integrations/outlook/sync");
  expect(calls).toContain("DELETE /api/v1/integrations/outlook");
});

it("pede para conectar de novo quando a Microsoft recusou o acesso", async () => {
  renderWith(async () =>
    json({ ...connected, status: "needs_reauth", lastError: "a Microsoft recusou a renovação (invalid_grant)" }),
  );
  expect(await screen.findByText("É preciso conectar de novo")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Conectar de novo" })).toHaveAttribute("href", `${connectUrl}?return_to=%2F`);
  expect(screen.getByText(/invalid_grant/)).toBeInTheDocument();
});

it("mostra o resultado da volta da Microsoft e limpa a URL", async () => {
  window.history.replaceState(null, "", "/?outlook_error=denied");
  renderWith(async () => json({ status: "not_connected", connectUrl, notifications: false }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Você recusou o acesso na Microsoft");
  await waitFor(() => expect(window.location.search).toBe(""));
});
