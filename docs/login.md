# Login e sessões

Cada pessoa tem a própria conta e entra de um destes jeitos, que podem estar
ligados ao mesmo tempo:

- **E-mail e senha.** A própria pessoa cria a conta na tela ("Criar conta").
  Funciona sem configurar nada.
- **Conta Microsoft** (Entra ID, OpenID Connect). Aparece na tela quando as
  três variáveis `ENTRA_*` estão preenchidas.

Nos dois casos a API devolve ao navegador só um cookie de sessão `HttpOnly`;
senhas e tokens da Microsoft nunca chegam à SPA (padrão BFF).

## E-mail e senha

### Cadastro

`POST /api/v1/auth/signup` com `{"name", "email", "password"}` cria a conta e
já entra com ela (201 e o cookie de sessão).

- A conta entra na organização padrão (a única do sistema; criada no primeiro
  cadastro). A primeira pessoa a se cadastrar vira **admin**; as outras,
  **membro**.
- O e-mail é guardado em minúsculas e não pode repetir (409 `email_taken`).
  O cadastro **não** assume uma pessoa que já existe com aquele e-mail (por
  exemplo, cadastrada por um admin): sem confirmação de e-mail, isso deixaria
  qualquer um tomar a conta de outra pessoa.
- Senha: pelo menos 8 caracteres e diferente do e-mail (400 `weak_password`).
  Fica só o hash **argon2id** (19 MiB, 2 passadas, formato PHC com sal próprio).
- `SIGNUP_ALLOWED_DOMAINS` limita o cadastro a e-mails da empresa (403
  `domain_not_allowed`). `SIGNUP_ENABLED=false` desliga o cadastro (a rota
  some e a tela esconde o link).

### Login

`POST /api/v1/auth/password-login` com `{"email", "password"}`: 204 e o cookie.

- E-mail sem conta, conta sem senha (entrou só pela Microsoft) e senha errada
  dão a mesma resposta, 401 `invalid_credentials`, e levam o mesmo tempo, para
  não revelar quem tem conta.
- Depois de **5 senhas erradas seguidas**, o login por senha daquela conta fica
  travado por **15 minutos** (429 `too_many_attempts`). O login certo zera a contagem.
- Pessoa desativada recebe 403 `inactive`, mas só quando acerta a senha.
- Entrar com outra conta no mesmo navegador encerra a sessão anterior.

As duas rotas só aceitam `Content-Type: application/json` e recusam
`Sec-Fetch-Site: cross-site`. Isso impede que outro site faça o navegador da
pessoa entrar na conta de um atacante (o navegador não manda JSON entre sites
sem CORS).

Ainda não há confirmação de e-mail nem "esqueci a senha": os dois precisam de
envio de e-mail, que o sistema ainda não tem.

## Conta Microsoft

1. A tela leva a `GET /api/v1/auth/login?return_to=/...`. A API grava um pedido
   de login (`login_requests`: state, nonce e verificador PKCE, válido por 10
   minutos), põe o state num cookie curto e redireciona para a Microsoft
   (Authorization Code + PKCE, `prompt=select_account`).
2. A Microsoft volta em `GET /api/v1/auth/callback`. A API confere se o state
   da URL é o do cookie, consome o pedido (vale uma vez), troca o código,
   valida o ID token (emissor do tenant, audiência, validade, assinatura,
   nonce) e confere o `tid`.
3. A pessoa é achada pelo `oid`. Se não existe, entra na organização padrão (o
   tenant é ligado a ela no primeiro login Microsoft); um cadastro existente
   com o mesmo e-mail e sem conta Microsoft é ligado (a Microsoft já provou o
   e-mail dentro do tenant); senão a pessoa é criada. Quem tem senha pode
   continuar usando os dois jeitos.
4. Se algo falha, a API volta para `/?login_error=<código>` e a tela mostra a
   mensagem (`denied`, `inactive`, `email_taken`, `state`, `expired`,
   `tenant`, `token`, `provider`, `internal`). O detalhe vai para o log da API.

### Papéis pela Microsoft

Se o registro de app tiver **App Roles** com os valores `Admin` e `Manager` e a
pessoa tiver um deles atribuído, o papel é atualizado a cada login Microsoft a
partir do claim `roles`. Sem o claim, vale o que está no banco.

## Sessões, proteção das rotas e CSRF

A sessão fica em `sessions` (só o SHA-256 do token) e o cookie é
`__Host-timetrack_session` (`timetrack_session` em HTTP local): `HttpOnly`,
`Secure`, `SameSite=Lax`. Expira depois de `SESSION_IDLE_TIMEOUT` sem uso
(12 h) e, em uso, no máximo em `SESSION_MAX_AGE` (7 dias). Pessoa desativada
(`users.active = false`) perde o acesso na próxima requisição. O worker apaga
sessões e pedidos de login vencidos a cada hora. `POST /api/v1/auth/logout`
apaga a sessão.

Tudo em `/api/v1` exige sessão, menos `health`, `version`, `openapi.json` e
`/api/v1/auth/*`. Requisições que alteram dados (POST, PUT, PATCH, DELETE)
precisam do cabeçalho `X-CSRF-Token` com o `csrfToken` de `GET /me`; sem ele a
API responde 403 antes de chegar ao handler. O cliente da SPA
(`apps/web/src/api/client.ts`) já manda o cabeçalho.

`GET /api/v1/auth/methods` diz à tela o que está ligado:
`{"microsoft", "password", "signup", "signupDomains"}`.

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

## Variáveis

| Variável | Padrão | Uso |
| --- | --- | --- |
| `PUBLIC_URL` | `http://localhost:5173` | Endereço que abre no navegador. Precisa ser `https` fora de desenvolvimento, exceto em `localhost` |
| `PASSWORD_LOGIN` | `true` | Login com e-mail e senha |
| `SIGNUP_ENABLED` | `true` | Cadastro pela tela (só vale com `PASSWORD_LOGIN`) |
| `SIGNUP_ALLOWED_DOMAINS` | vazio | Domínios aceitos no cadastro, separados por vírgula (`empresa.com.br`). Vazio aceita qualquer um |
| `ENTRA_TENANT_ID` | vazio | Login Microsoft: Directory (tenant) ID. As três `ENTRA_*` vêm juntas ou nenhuma |
| `ENTRA_CLIENT_ID` | vazio | Login Microsoft: Application (client) ID |
| `ENTRA_CLIENT_SECRET` | vazio | Login Microsoft: segredo do registro de app |
| `ENTRA_AUTHORITY` | `https://login.microsoftonline.com` | Troque só para nuvens soberanas |
| `SESSION_IDLE_TIMEOUT` | `12h` | Fim da sessão sem uso |
| `SESSION_MAX_AGE` | `168h` | Duração máxima da sessão |
| `DEFAULT_ORGANIZATION_NAME` | `Minha organização` | Nome da organização criada no primeiro acesso |

A API não sobe com o login Microsoft pela metade (só algumas `ENTRA_*`) nem com
os dois jeitos desligados.

## Registrar o app no Entra ID (opcional)

Só para ligar a conta Microsoft. Feito uma vez por alguém com permissão no
tenant (Application Administrator ou equivalente). Nenhum segredo vai para o
repositório.

1. **Entra admin center > Applications > App registrations > New registration**.
   Nome `Timetrack`; *Supported account types*: **Accounts in this
   organizational directory only** (single tenant).
2. *Redirect URI*: plataforma **Web**, com
   `https://<endereço de homologação>/api/v1/auth/callback`. Para testar
   localmente, acrescente `http://localhost:5173/api/v1/auth/callback` (a
   Microsoft aceita `http` só para `localhost`).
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

Para testar localmente, ponha as três `ENTRA_*` no `.env` e rode `make up` (ou
`make dev`).

### Homologação

O deploy lê do GitHub (ver [deploy.md](deploy.md)): opcionalmente as variáveis
`ENTRA_TENANT_ID` e `ENTRA_CLIENT_ID` com o segredo `ENTRA_CLIENT_SECRET` (vai
para o Key Vault como `entra-client-secret`), `SIGNUP_ALLOWED_DOMAINS` e, se
houver domínio próprio, `PUBLIC_URL`. Sem domínio próprio, o endereço é o do
Container App web, que o workflow mostra no fim do deploy; com a Microsoft
ligada, cadastre o callback dele no registro de app.

Como homologação fica na internet, defina `SIGNUP_ALLOWED_DOMAINS` com o
domínio da empresa, ou crie a sua conta logo depois do primeiro deploy: a
primeira conta vira admin.
