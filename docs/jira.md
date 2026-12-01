# Integração com o Jira Cloud

Cada pessoa conecta a própria conta Atlassian (OAuth 2.0 "3LO", autorização
de três pontas). Tudo o que o sistema faz no Jira sai em nome dela, com as
permissões que ela já tem lá: quem não enxerga um projeto no Jira também não
o enxerga aqui.

Este módulo (M05) entrega a conexão, a guarda dos tokens e o cliente Go. O
seletor de issues (M08), a criação de issue (M12) e o envio de worklogs (M13)
usam o cliente daqui.

## Como funciona

1. Na tela inicial, o cartão **Jira** mostra o estado (`GET
   /api/v1/integrations/jira`). "Conectar o Jira" abre `GET
   /api/v1/integrations/jira/connect?return_to=/...`.
2. A API grava um pedido (`oauth_requests`: state ligado à pessoa da sessão,
   válido por 10 minutos) e redireciona para `auth.atlassian.com/authorize`
   com `audience=api.atlassian.com`, `prompt=consent` e os escopos
   `read:jira-work write:jira-work read:jira-user offline_access`.
3. A Atlassian volta em `GET /api/v1/integrations/jira/callback`. A API
   confere que o state existe, não venceu e é **da mesma pessoa** da sessão
   (vale uma vez), troca o código pelos tokens, lista os sites acessíveis
   (`/oauth/token/accessible-resources`) e lê a conta (`/me`).
4. Escolha do site Jira, nesta ordem:
   - o site que a organização já usa (`organizations.jira_cloud_id`, gravado
     na primeira conexão da organização);
   - o de `JIRA_SITE_URL`, se definido;
   - o único site com Jira que a conta enxerga.
5. Numa transação: liga a organização ao site, grava o `accountId` em
   `users.jira_account_id`, guarda os tokens **cifrados** em
   `integration_connections` e registra `connect` no `audit_log`.
6. Volta para `return_to?jira=connected`, ou `?jira_error=<código>` se algo
   falhou: `denied`, `state`, `provider`, `not_configured`, `no_site`,
   `multiple_sites`, `wrong_site`, `site_taken`, `account_taken`, `internal`.
   A tela traduz o código; o detalhe vai para o log da API.

"Testar conexão" (`POST /api/v1/integrations/jira/verify`) renova o token se
preciso e lê `/rest/api/3/myself`. "Desconectar" (`DELETE
/api/v1/integrations/jira`) apaga os tokens e registra `disconnect`. A Atlassian
não tem revogação pela API: o app continua listado em
[Perfil > Apps conectados](https://id.atlassian.com/manage-profile/apps) até a
pessoa removê-lo lá. O `users.jira_account_id` fica, para os worklogs já
enviados continuarem ligados à pessoa.

## Tokens

- **Cifrados** com AES-256-GCM (`internal/secretbox`) pela chave
  `TOKEN_ENCRYPTION_KEY`, que fica fora do banco (Key Vault em homologação).
  Cada valor cifrado é amarrado à pessoa: copiado para a linha de outra, não
  abre.
- **Renovados** quando faltam menos de 2 minutos para vencer (o access token da
  Atlassian vale 1 hora). A Atlassian **gira o refresh token** (o antigo deixa
  de valer), então a renovação trava a linha (`SELECT ... FOR UPDATE`) e as
  requisições que chegam juntas reaproveitam o token novo em vez de renovar de
  novo.
- Se a Atlassian recusa a renovação (`invalid_grant`: a pessoa removeu o app ou
  ficou 90 dias sem uso), a conexão vira `needs_reauth` e a tela pede para
  conectar de novo.
- **Rotação da chave:** gere uma nova, ponha a atual em
  `TOKEN_ENCRYPTION_KEY_OLD` e a nova em `TOKEN_ENCRYPTION_KEY`. Os tokens
  antigos continuam abrindo e são regravados com a nova chave no próximo
  refresh (em até 1 hora de uso). Perder a chave só obriga todo mundo a
  conectar de novo.

## Cliente Go

```go
c, err := jiraSvc.Client(ctx, principal.UserID) // ErrNotConnected, ErrNeedsReauth, ErrNotConfigured
var out T
err = c.Do(ctx, http.MethodGet, "/rest/api/3/issue/PROJ-1", nil, nil, &out)
```

- Chama `https://api.atlassian.com/ex/jira/{cloudId}` com o token da pessoa.
- **Limite de taxa** por pessoa (`JIRA_RATE_LIMIT` chamadas/s, rajada
  `JIRA_RATE_BURST`), para não estourar o limite da Atlassian.
- **429 e 503**: espera o `Retry-After` (até 30 s) ou 1 s, 2 s, 4 s, e tenta até
  4 vezes.
- **401**: renova o token uma vez e repete; se o Jira recusar de novo, marca
  `needs_reauth`.
- Erros do Jira voltam como `*jira.APIError` (status e mensagens);
  `jira.IsNotFound(err)` identifica 404.

Os módulos seguintes acrescentam métodos ao `Client` (busca de issues, criar
issue, worklogs) em vez de montar requisições à mão.

## Criar o app na Atlassian

Precisa de uma conta Atlassian com acesso ao site Jira da empresa. Nenhum
recurso pago.

1. Abra o [Developer Console](https://developer.atlassian.com/console/myapps/)
   e crie um app **OAuth 2.0 integration**.
2. **Permissions > Jira API > Add**, e em **Configure** marque os escopos
   clássicos `read:jira-work`, `write:jira-work` e `read:jira-user`.
3. **Authorization > OAuth 2.0 (3LO) > Configure**: callback URL
   `<PUBLIC_URL>/api/v1/integrations/jira/callback`. Em desenvolvimento:
   `http://localhost:5173/api/v1/integrations/jira/callback`.
4. **Settings**: copie o Client ID e o Secret.
5. **Distribution**: enquanto o app estiver em desenvolvimento só o dono
   consegue autorizar. Para outras pessoas da empresa conectarem, mude para
   **Sharing** e preencha os dados pedidos.

### Local

No `.env` (o `make up` e o `make dev` leem):

```
JIRA_CLIENT_ID=<client id>
JIRA_CLIENT_SECRET=<secret>
TOKEN_ENCRYPTION_KEY=<saída de: openssl rand -base64 32>
```

### Homologação

| Onde | Nome | Valor |
| --- | --- | --- |
| Variables (do repositório) | `JIRA_CLIENT_ID` | Client ID do app. Vazio deixa o Jira desligado |
| Variables (opcional) | `JIRA_SITE_URL` | Site fixo, se as contas enxergam mais de um |
| Environments > staging > Secrets | `JIRA_CLIENT_SECRET` | Secret do app; vai para o Key Vault como `jira-client-secret` |
| Environments > staging > Secrets | `TOKEN_ENCRYPTION_KEY` | `openssl rand -base64 32`; vai para o Key Vault como `token-encryption-key` |

Depois do deploy, cadastre `<endereço>/api/v1/integrations/jira/callback` no
app da Atlassian.

## Variáveis

| Variável | Padrão | Para quê |
| --- | --- | --- |
| `JIRA_CLIENT_ID` | vazio | Client ID do app OAuth 2.0. Vazio desliga a integração |
| `JIRA_CLIENT_SECRET` | vazio | Secret do app (obrigatório com `JIRA_CLIENT_ID`) |
| `TOKEN_ENCRYPTION_KEY` | vazio | Chave AES de 32 bytes em base64 (obrigatória com `JIRA_CLIENT_ID`) |
| `TOKEN_ENCRYPTION_KEY_OLD` | vazio | Chave anterior, só para decifrar durante a rotação |
| `JIRA_SITE_URL` | vazio | Site Jira fixo, por exemplo `https://empresa.atlassian.net` |
| `JIRA_RATE_LIMIT` | `5` | Chamadas por segundo ao Jira, por pessoa |
| `JIRA_RATE_BURST` | `10` | Chamadas que podem sair de uma vez |
| `JIRA_AUTH_URL` | `https://auth.atlassian.com` | Servidor de autorização (testes) |
| `JIRA_API_URL` | `https://api.atlassian.com` | Gateway da API (testes) |

## Testes

`internal/jira` sobe uma Atlassian falsa (`fakeatlassian_test.go`) com token
endpoint de refresh rotativo, sites, `/me` e `/myself`, e cobre: conectar e
desconectar, isolamento entre pessoas (state de outra pessoa, status e DELETE),
renovação única com requisições simultâneas, 401 com renovação, acesso
revogado (`needs_reauth`), 429 com nova tentativa, limite de taxa, escolha do
site e integração desligada. Nenhum teste fala com a Atlassian de verdade.
