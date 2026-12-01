import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type Me } from "@timetrack/api-client";
import { App } from "./App";
import { getCsrfToken } from "./api/client";
import type { AuthMethods } from "./auth/session";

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

const passwordOnly: AuthMethods = { microsoft: false, password: true, signup: true, signupDomains: [] };
const unauthenticated = () => json({ code: "unauthenticated", message: "faça login" }, 401);

/**
 * Monta o App com uma API falsa. `session` diz se /me responde com a pessoa;
 * `auth` atende as rotas de login (fora do contrato) e pode logar a pessoa.
 */
function renderApp(opts: {
  loggedIn?: boolean;
  methods?: AuthMethods;
  auth?: (url: string, init: RequestInit | undefined, signIn: () => void) => Response | Promise<Response>;
}) {
  let loggedIn = opts.loggedIn ?? false;
  const api = createApiClient({
    baseUrl: "http://test/api/v1",
    fetch: async (req: Request) => {
      if (req.url.endsWith("/me")) return loggedIn ? json(me) : unauthenticated();
      return json({}, 404);
    },
  });
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (url === "/api/v1/auth/methods") return json(opts.methods ?? passwordOnly);
    if (opts.auth) return opts.auth(url, init, () => (loggedIn = true));
    return json({}, 404);
  }) as typeof fetch;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <App api={api} fetchImpl={fetchImpl} />
    </QueryClientProvider>,
  );
}

function type(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

afterEach(() => window.history.replaceState(null, "", "/"));

it("entra com e-mail e senha", async () => {
  const sent: unknown[] = [];
  renderApp({
    auth: (url, init, signIn) => {
      expect(url).toBe("/api/v1/auth/password-login");
      expect(new Headers(init?.headers).get("Content-Type")).toBe("application/json");
      sent.push(JSON.parse(String(init?.body)));
      signIn();
      return new Response(null, { status: 204 });
    },
  });

  await screen.findByRole("heading", { name: "Entrar" });
  expect(screen.queryByRole("link", { name: "Entrar com a conta Microsoft" })).not.toBeInTheDocument();
  type("E-mail", "ana@empresa.com");
  type("Senha", "senha-boa-123");
  fireEvent.click(screen.getByRole("button", { name: "Entrar" }));

  expect(await screen.findByText("Ana")).toBeInTheDocument();
  expect(sent).toEqual([{ email: "ana@empresa.com", password: "senha-boa-123" }]);
});

it("mostra o erro da senha errada", async () => {
  renderApp({ auth: () => json({ code: "invalid_credentials", message: "e-mail ou senha incorretos" }, 401) });

  await screen.findByRole("heading", { name: "Entrar" });
  type("E-mail", "ana@empresa.com");
  type("Senha", "errada-errada");
  fireEvent.click(screen.getByRole("button", { name: "Entrar" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("E-mail ou senha incorretos.");
});

it("cria a conta e já entra", async () => {
  const sent: unknown[] = [];
  renderApp({
    methods: { ...passwordOnly, signupDomains: ["empresa.com"] },
    auth: (url, init, signIn) => {
      expect(url).toBe("/api/v1/auth/signup");
      sent.push(JSON.parse(String(init?.body)));
      signIn();
      return new Response(null, { status: 201 });
    },
  });

  fireEvent.click(await screen.findByRole("button", { name: "Criar conta" }));
  expect(screen.getByRole("heading", { name: "Criar conta" })).toBeInTheDocument();
  expect(screen.getByText("Use o seu e-mail @empresa.com")).toBeInTheDocument();
  type("Nome", "Ana");
  type("E-mail", "ana@empresa.com");
  type("Senha", "senha-boa-123");
  fireEvent.click(screen.getByRole("button", { name: "Criar conta" }));

  expect(await screen.findByText("Ana")).toBeInTheDocument();
  expect(sent).toEqual([{ name: "Ana", email: "ana@empresa.com", password: "senha-boa-123" }]);
});

it("esconde o cadastro quando está desligado e mostra a Microsoft quando ligada", async () => {
  window.history.replaceState(null, "", "/semana");
  renderApp({ methods: { microsoft: true, password: true, signup: false, signupDomains: [] } });

  const link = await screen.findByRole("link", { name: "Entrar com a conta Microsoft" });
  expect(link).toHaveAttribute("href", "/api/v1/auth/login?return_to=%2Fsemana");
  expect(screen.queryByRole("button", { name: "Criar conta" })).not.toBeInTheDocument();
});

it("mostra o erro do login Microsoft e tira o código da URL", async () => {
  window.history.replaceState(null, "", "/?login_error=inactive");
  renderApp({});

  expect(await screen.findByRole("alert")).toHaveTextContent("Sua conta está desativada");
  expect(window.location.search).toBe("");
});

it("mostra a pessoa logada e sai mandando o token anti-CSRF", async () => {
  renderApp({
    loggedIn: true,
    auth: (url, init) => {
      expect(url).toBe("/api/v1/auth/logout");
      expect(new Headers(init?.headers).get("X-CSRF-Token")).toBe("csrf-123");
      return new Response(null, { status: 204 });
    },
  });

  expect(await screen.findByText("Ana")).toBeInTheDocument();
  expect(screen.getByText(/Admin · Empresa/)).toBeInTheDocument();
  expect(getCsrfToken()).toBe("csrf-123");

  fireEvent.click(screen.getByRole("button", { name: "Sair" }));
  expect(await screen.findByRole("heading", { name: "Entrar" })).toBeInTheDocument();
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
