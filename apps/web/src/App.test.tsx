import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type Me } from "@timetrack/api-client";
import { App } from "./App";
import { getCsrfToken } from "./api/client";

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const me: Me = {
  id: "0193a000-0000-7000-8000-000000000001",
  email: "ana@empresa.com",
  name: "Ana",
  role: "admin",
  timezone: "America/Sao_Paulo",
  organization: { id: "0193a000-0000-7000-8000-0000000000aa", name: "Empresa" },
  csrfToken: "csrf-123",
};

function renderApp(apiFetch: (req: Request) => Promise<Response>, fetchImpl?: typeof fetch) {
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: apiFetch });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <App api={api} fetchImpl={fetchImpl} />
    </QueryClientProvider>,
  );
}

afterEach(() => window.history.replaceState(null, "", "/"));

it("mostra o login quando não há sessão", async () => {
  window.history.replaceState(null, "", "/semana");
  renderApp(async () => json({ code: "unauthenticated", message: "faça login" }, 401));

  const link = await screen.findByRole("link", { name: "Entrar com a conta Microsoft" });
  expect(link).toHaveAttribute("href", "/api/v1/auth/login?return_to=%2Fsemana");
});

it("mostra o erro do login e tira o código da URL", async () => {
  window.history.replaceState(null, "", "/?login_error=inactive");
  renderApp(async () => json({ code: "unauthenticated", message: "faça login" }, 401));

  expect(await screen.findByRole("alert")).toHaveTextContent("Sua conta está desativada");
  expect(window.location.search).toBe("");
});

it("mostra a pessoa logada e sai mandando o token anti-CSRF", async () => {
  renderApp(async (req) => (req.url.endsWith("/me") ? json(me) : json({}, 404)), async (input, init) => {
    expect(String(input)).toBe("/api/v1/auth/logout");
    expect(new Headers(init?.headers).get("X-CSRF-Token")).toBe("csrf-123");
    return new Response(null, { status: 204 });
  });

  expect(await screen.findByText("Ana")).toBeInTheDocument();
  expect(screen.getByText(/Admin · Empresa/)).toBeInTheDocument();
  expect(getCsrfToken()).toBe("csrf-123");

  fireEvent.click(screen.getByRole("button", { name: "Sair" }));
  expect(await screen.findByRole("link", { name: "Entrar com a conta Microsoft" })).toBeInTheDocument();
  await waitFor(() => expect(getCsrfToken()).toBeUndefined());
});

it("manda o token anti-CSRF só em requisições que alteram dados", async () => {
  const seen: Array<[string, string | null]> = [];
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      seen.push([req.method, req.headers.get("X-CSRF-Token")]);
      return json({});
    },
  });
  api.use(csrfMiddleware(() => "tok"));
  await api.GET("/me");
  // Nenhuma rota de escrita existe ainda no contrato; o middleware vale para todas.
  await api.request("post" as never, "/me" as never);

  expect(seen).toEqual([
    ["GET", null],
    ["POST", "tok"],
  ]);
});
