# Login e sessões

Cada pessoa entra com a própria conta Microsoft (Entra ID) por OpenID Connect.
A API Go faz todo o fluxo e devolve ao navegador só um cookie de sessão
`HttpOnly`; tokens da Microsoft nunca chegam à SPA (padrão BFF).

## Como funciona

1. A SPA chama `GET /api/v1/me`. Sem sessão vem 401 e aparece a tela de login.
2. "Entrar com a conta Microsoft" abre `GET /api/v1/auth/login?return_to=/...`.
   A API grava um pedido de login (`login_requests`: state, nonce e verificador
   PKCE, válido por 10 minutos), põe o state num cookie curto e redireciona
   para a Microsoft (Authorization Code + PKCE, `prompt=select_account`).
3. A Microsoft volta em `GET /api/v1/auth/callback`. A API confere se o state
   da URL é o do cookie (o login começou neste navegador), consome o pedido
   (vale uma vez), troca o código, valida o ID token (emissor do tenant,
   audiência, validade, assinatura, nonce) e confere o `tid`.
4. A pessoa é achada pelo `oid`. Se não existe: a organização do tenant é
   criada no primeiro acesso; um cadastro feito antes por um admin com o mesmo
   e-mail e sem conta ligada é ligado; senão a pessoa é criada. A primeira
   pessoa de uma organização vira **admin**; as outras, **membro**.
5. A API cria a sessão (`sessions`) e grava o cookie `__Host-timetrack_session`
   (`timetrack_session` em HTTP local): `HttpOnly`, `Secure`, `SameSite=Lax`.
   No banco fica só o SHA-256 do token.
6. Se algo falha, a API volta para `/?login_error=<código>` e a SPA mostra a
   mensagem (`denied`, `inactive`, `email_taken`, `state`, `expired`,
   `tenant`, `token`, `provider`, `internal`). O detalhe vai para o log da API.

A sessão expira depois de `SESSION_IDLE_TIMEOUT` sem uso (12 h) e, em uso, no
máximo em `SESSION_MAX_AGE` (7 dias). Pessoa desativada (`users.active =
false`) perde o acesso na próxima requisição. O worker apaga sessões e pedidos
de login vencidos a cada hora. `POST /api/v1/auth/logout` apaga a sessão.

### Proteção das rotas e CSRF

Tudo em `/api/v1` exige sessão, menos `health`, `version`, `openapi.json` e
`/api/v1/auth/*`. Requisições que alteram dados (POST, PUT, PATCH, DELETE)
precisam do cabeçalho `X-CSRF-Token` com o `csrfToken` de `GET /me`; sem ele a
API responde 403 antes de chegar ao handler. O cliente da SPA
(`apps/web/src/api/client.ts`) já manda o cabeçalho.

### Usando a pessoa logada num handler

```go
p, _ := auth.FromContext(ctx) // o middleware garante que existe nas rotas protegidas
rows, err := s.q.ListTimeEntries(ctx, db.ListTimeEntriesParams{UserID: p.UserID, ...})
```

Regra para os próximos módulos: **toda query de dados de pessoa filtra pelo
`p.UserID` (e `p.OrganizationID`) da sessão**, nunca por um id vindo da
requisição, salvo rotas de gestor ou admin que conferem `p.IsManager()` ou
`p.IsAdmin()`. O teste `TestPeopleOnlySeeTheirOwnData`
(`backend/internal/auth/auth_test.go`) cobre isso para `GET /me`; cada módulo
que expõe dados (M06 em diante) acrescenta o mesmo tipo de teste.

### Papéis

`member`, `manager` e `admin` ficam em `users.role`. Se o registro de app tiver
**App Roles** com os valores `Admin` e `Manager` e a pessoa tiver um deles
atribuído, o papel é atualizado a cada login a partir do claim `roles`. Sem o
claim, vale o que está no banco (a tela de admin vem no M07).

## Desenvolvimento sem Microsoft

Sem `ENTRA_CLIENT_ID` e com `APP_ENV=development` (o padrão do `make up` e do
`make dev`), o login é um formulário local: escolha e-mail, nome e papel. Cada
e-mail é uma pessoa diferente, então dá para testar duas pessoas em duas
janelas anônimas. Esse modo (`AUTH_MODE=dev`) é recusado em qualquer outro
`APP_ENV`, e a API não sobe fora de desenvolvimento sem as variáveis do Entra ID.

## Variáveis

| Variável | Padrão | Uso |
| --- | --- | --- |
| `PUBLIC_URL` | `http://localhost:5173` | Endereço que abre no navegador. O callback é `PUBLIC_URL/api/v1/auth/callback`. Precisa ser `https` fora de desenvolvimento |
| `AUTH_MODE` | automático | `entra` ou `dev`. Vazio escolhe `entra` se houver `ENTRA_CLIENT_ID`, senão `dev` em desenvolvimento |
| `ENTRA_TENANT_ID` | vazio | Directory (tenant) ID. Só contas desse tenant entram |
| `ENTRA_CLIENT_ID` | vazio | Application (client) ID do registro de app |
| `ENTRA_CLIENT_SECRET` | vazio | Segredo do registro de app |
| `ENTRA_AUTHORITY` | `https://login.microsoftonline.com` | Troque só para nuvens soberanas |
| `SESSION_IDLE_TIMEOUT` | `12h` | Fim da sessão sem uso |
| `SESSION_MAX_AGE` | `168h` | Duração máxima da sessão |
| `DEFAULT_ORGANIZATION_NAME` | `Minha organização` | Nome da organização criada no primeiro login |

## Registrar o app no Entra ID

Feito uma vez por alguém com permissão no tenant (Application Administrator ou
equivalente). Nenhum segredo vai para o repositório.

1. **Entra admin center > Applications > App registrations > New registration**.
   Nome `Timetrack`; *Supported account types*: **Accounts in this
   organizational directory only** (single tenant).
2. *Redirect URI*: plataforma **Web**, com
   `https://<endereço de homologação>/api/v1/auth/callback`. Para testar
   localmente com a conta Microsoft, acrescente
   `http://localhost:5173/api/v1/auth/callback` (a Microsoft aceita `http`
   só para `localhost`).
3. Anote o **Application (client) ID** e o **Directory (tenant) ID** da página
   *Overview*.
4. **Certificates & secrets > New client secret**. Copie o *Value* (aparece uma
   vez só). Ele vence: anote a data e troque antes.
5. **Token configuration > Add optional claim > ID > email**, para o ID token
   trazer o e-mail (sem ele usamos o `preferred_username`, que costuma ser o UPN).
6. Opcional, papéis: **App roles > Create app role** com *Value* `Admin` e
   outro com `Manager` (*Allowed member types*: Users/Groups). Depois, em
   **Enterprise applications > Timetrack > Users and groups**, atribua as pessoas.
7. Opcional, restringir quem entra: em **Enterprise applications > Timetrack >
   Properties**, ligue *Assignment required* e atribua as pessoas ou grupos.

Os escopos do calendário (`Calendars.Read`, M14) entram quando forem usados,
com consentimento do admin do tenant.

### Testar localmente com a conta Microsoft

Com o redirect `http://localhost:5173/api/v1/auth/callback` cadastrado, ponha
no `.env`:

```bash
ENTRA_TENANT_ID=<tenant id>
ENTRA_CLIENT_ID=<client id>
ENTRA_CLIENT_SECRET=<segredo>
```

e rode `make up` (ou `make dev`). Para voltar ao formulário local, apague as
três ou use `AUTH_MODE=dev`.

### Homologação

O deploy lê os mesmos valores do GitHub (ver [deploy.md](deploy.md)): variáveis
`ENTRA_TENANT_ID` e `ENTRA_CLIENT_ID`, segredo `ENTRA_CLIENT_SECRET` (vai para o
Key Vault como `entra-client-secret`) e, se houver domínio próprio,
`PUBLIC_URL`. Sem domínio próprio, o endereço é o do Container App web, que o
workflow mostra no fim do deploy; cadastre o callback dele no registro de app.
