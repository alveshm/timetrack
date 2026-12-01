import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type JiraConnection } from "@timetrack/api-client";
import { JiraIntegration } from "./JiraIntegration";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderWith(fetchImpl: (req: Request) => Promise<Response>) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: fetchImpl });
  api.use(csrfMiddleware(() => "csrf-123"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <JiraIntegration api={api} />
    </QueryClientProvider>,
  );
}

const connectUrl = "/api/v1/integrations/jira/connect";
const connected: JiraConnection = {
  status: "connected",
  connectUrl,
  site: { id: "cloud-1", url: "https://empresa.atlassian.net", name: "empresa" },
  account: { accountId: "acc-1", displayName: "Ana Silva" },
  connectedAt: "2026-12-01T12:00:00Z",
};

afterEach(() => window.history.replaceState(null, "", "/"));

it("oferece conectar quando a pessoa não conectou", async () => {
  window.history.replaceState(null, "", "/integracoes");
  renderWith(async () => json({ status: "not_connected", connectUrl }));

  const link = await screen.findByRole("link", { name: "Conectar o Jira" });
  expect(link).toHaveAttribute("href", `${connectUrl}?return_to=%2Fintegracoes`);
});

it("avisa quando a integração não está configurada", async () => {
  renderWith(async () => json({ status: "not_configured", connectUrl }));

  expect(await screen.findByText(/ainda não foi configurada/)).toBeInTheDocument();
  expect(screen.queryByRole("link", { name: "Conectar o Jira" })).not.toBeInTheDocument();
});

it("mostra a conta conectada, testa e desconecta com o token anti-CSRF", async () => {
  let current: JiraConnection = connected;
  const calls: string[] = [];
  renderWith(async (req) => {
    calls.push(`${req.method} ${new URL(req.url).pathname}`);
    if (req.method !== "GET") expect(req.headers.get("X-CSRF-Token")).toBe("csrf-123");
    if (req.method === "DELETE") {
      current = { status: "not_connected", connectUrl };
      return new Response(null, { status: 204 });
    }
    return json(current);
  });

  expect(await screen.findByText(/Ana Silva/)).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "empresa" })).toHaveAttribute("href", "https://empresa.atlassian.net");

  fireEvent.click(screen.getByRole("button", { name: "Testar conexão" }));
  expect(await screen.findByText("O Jira respondeu.")).toBeInTheDocument();

  fireEvent.click(screen.getByRole("button", { name: "Desconectar" }));
  expect(await screen.findByRole("link", { name: "Conectar o Jira" })).toBeInTheDocument();
  expect(calls).toContain("POST /api/v1/integrations/jira/verify");
  expect(calls).toContain("DELETE /api/v1/integrations/jira");
});

it("pede para conectar de novo quando a Atlassian recusou o acesso", async () => {
  renderWith(async () =>
    json({ ...connected, status: "needs_reauth", lastError: "a Atlassian recusou a renovação (invalid_grant)" }),
  );

  expect(await screen.findByText("É preciso conectar de novo")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Conectar de novo" })).toHaveAttribute("href", `${connectUrl}?return_to=%2F`);
  expect(screen.getByText(/invalid_grant/)).toBeInTheDocument();
});

it("mostra o erro da volta da Atlassian e tira o código da URL", async () => {
  window.history.replaceState(null, "", "/?jira_error=denied");
  renderWith(async () => json({ status: "not_connected", connectUrl }));

  expect(await screen.findByRole("alert")).toHaveTextContent("Você recusou o acesso");
  await waitFor(() => expect(window.location.search).toBe(""));
});

it("confirma a conexão na volta da Atlassian", async () => {
  window.history.replaceState(null, "", "/?jira=connected");
  renderWith(async () => json(connected));

  expect(await screen.findByText("Jira conectado.")).toBeInTheDocument();
  expect(window.location.search).toBe("");
});
