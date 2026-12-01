import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createApiClient, csrfMiddleware, type Activity, type Me, type Team, type User } from "@timetrack/api-client";
import { App } from "../App";

const me: Me = {
  id: "u-ana",
  email: "ana@empresa.com",
  name: "Ana",
  role: "admin",
  timezone: "America/Sao_Paulo",
  organization: { id: "org", name: "Empresa" },
  csrfToken: "csrf-123",
};

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

/** API em memória com as rotas de administração. */
function fakeApi(who: Me = me) {
  const activities: Activity[] = [];
  const users: User[] = [
    { id: "u-ana", email: "ana@empresa.com", name: "Ana", role: "admin", timezone: "America/Sao_Paulo", active: true },
    { id: "u-bia", email: "bia@empresa.com", name: "Bia", role: "member", timezone: "America/Sao_Paulo", active: true },
  ];
  const teams: Team[] = [];
  const writes: Array<[string, string, string | null]> = [];

  const handler = async (req: Request): Promise<Response> => {
    const url = new URL(req.url);
    const path = url.pathname.replace("/api/v1", "");
    const body = req.method === "GET" || req.method === "DELETE" ? undefined : await req.json();
    if (req.method !== "GET") writes.push([req.method, path, req.headers.get("X-CSRF-Token")]);

    if (path === "/me") return json(who);
    if (path === "/health") return json({ status: "ok", checks: {} });
    if (path === "/version") return json({ version: "dev", commit: "x" });
    if (path === "/timer") return json({ status: "idle", description: "", accumulatedSec: 0, serverTime: new Date().toISOString() });
    if (path === "/activities" && req.method === "GET") return json({ items: activities });
    if (path === "/activities" && req.method === "POST") {
      if (activities.some((a) => a.name === body.name)) {
        return json({ code: "name_taken", message: "já existe uma atividade com esse nome" }, 409);
      }
      const a: Activity = { id: `a-${activities.length}`, name: body.name, billable: !!body.billable, active: true };
      activities.push(a);
      return json(a, 201);
    }
    const act = path.match(/^\/activities\/(.+)$/);
    if (act && req.method === "PATCH") {
      const a = activities.find((x) => x.id === act[1])!;
      Object.assign(a, body);
      return json(a);
    }
    if (path === "/users") return json({ items: users });
    const usr = path.match(/^\/users\/(.+)$/);
    if (usr && req.method === "PATCH") {
      const u = users.find((x) => x.id === usr[1])!;
      Object.assign(u, body);
      return json(u);
    }
    if (path === "/teams" && req.method === "GET") return json({ items: teams });
    if (path === "/teams" && req.method === "POST") {
      const t: Team = { id: `t-${teams.length}`, name: body.name, members: [] };
      teams.push(t);
      return json(t, 201);
    }
    const mem = path.match(/^\/teams\/(.+)\/members\/(.+)$/);
    if (mem && req.method === "PUT") {
      const t = teams.find((x) => x.id === mem[1])!;
      const u = users.find((x) => x.id === mem[2])!;
      t.members = t.members.filter((m) => m.userId !== u.id);
      t.members.push({ userId: u.id, name: u.name, email: u.email, isManager: body.isManager });
      return json(t);
    }
    return json({ code: "not_found", message: "não encontrado" }, 404);
  };
  return { handler, activities, users, teams, writes };
}

function renderAt(path: string, handler: (req: Request) => Promise<Response>) {
  window.history.replaceState(null, "", path);
  const api = createApiClient({ baseUrl: "http://test/api/v1", fetch: handler });
  api.use(csrfMiddleware(() => "csrf-123"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <App api={api} />
    </QueryClientProvider>,
  );
}

afterEach(() => window.history.replaceState(null, "", "/"));

it("admin chega na administração pelo menu", async () => {
  const fake = fakeApi();
  renderAt("/", fake.handler);

  fireEvent.click(await screen.findByRole("link", { name: "Administração" }));
  expect(window.location.pathname).toBe("/admin");
  expect(await screen.findByRole("heading", { name: "Atividades internas" })).toBeInTheDocument();
});

it("membro não vê o menu nem a administração", async () => {
  const fake = fakeApi({ ...me, role: "member" });
  renderAt("/admin", fake.handler);

  expect(await screen.findByRole("alert")).toHaveTextContent("Só um admin");
  expect(screen.queryByRole("link", { name: "Administração" })).not.toBeInTheDocument();
});

it("cadastra, desativa e mostra erro de atividade repetida", async () => {
  const fake = fakeApi();
  renderAt("/admin", fake.handler);

  fireEvent.change(await screen.findByLabelText("Nome"), { target: { value: "Treinamento" } });
  fireEvent.click(screen.getByLabelText("Cobrável"));
  fireEvent.click(screen.getByRole("button", { name: "Adicionar atividade" }));

  const row = (await screen.findByRole("cell", { name: "Treinamento" })).closest("tr")!;
  expect(fake.activities[0]).toMatchObject({ name: "Treinamento", billable: true });
  expect(fake.writes[0]).toEqual(["POST", "/activities", "csrf-123"]);

  fireEvent.click(within(row).getByRole("button", { name: "Desativar" }));
  expect(await within(row).findByText("Desativada")).toBeInTheDocument();

  fireEvent.change(screen.getByLabelText("Nome"), { target: { value: "Treinamento" } });
  fireEvent.click(screen.getByRole("button", { name: "Adicionar atividade" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("já existe uma atividade com esse nome");
});

it("cria uma equipe e põe uma gestora", async () => {
  const fake = fakeApi();
  renderAt("/admin", fake.handler);

  fireEvent.click(await screen.findByRole("tab", { name: "Equipes" }));
  fireEvent.change(await screen.findByLabelText("Nome da equipe"), { target: { value: "Produto" } });
  fireEvent.click(screen.getByRole("button", { name: "Criar equipe" }));

  const team = await screen.findByRole("article", { name: "Equipe Produto" });
  await waitFor(() =>
    expect(within(team).getByRole("option", { name: "Bia (bia@empresa.com)" })).toBeInTheDocument(),
  );
  fireEvent.change(within(team).getByLabelText("Pessoa para a equipe Produto"), { target: { value: "u-bia" } });
  fireEvent.click(within(team).getByLabelText("Gestor"));
  fireEvent.click(within(team).getByRole("button", { name: "Adicionar" }));

  expect(await within(team).findByText("Bia")).toBeInTheDocument();
  expect(fake.teams[0]?.members).toEqual([{ userId: "u-bia", name: "Bia", email: "bia@empresa.com", isManager: true }]);
});

it("muda o papel de uma pessoa e não deixa o admin mudar o próprio", async () => {
  const fake = fakeApi();
  renderAt("/admin", fake.handler);

  fireEvent.click(await screen.findByRole("tab", { name: "Pessoas" }));
  expect(await screen.findByLabelText("Papel de Ana")).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Cadastrar pessoa" })).not.toBeInTheDocument();

  fireEvent.change(screen.getByLabelText("Papel de Bia"), { target: { value: "manager" } });
  await waitFor(() => expect(fake.users[1]?.role).toBe("manager"));
  expect(fake.writes).toContainEqual(["PATCH", "/users/u-bia", "csrf-123"]);
});
