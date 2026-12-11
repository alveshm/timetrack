# Deploy e monitoração

Este documento cobre o módulo M03: imagens de produção, homologação no Azure,
segredos e monitoração.

> **Suposição a confirmar:** o plano sugere Azure (por afinidade com Microsoft
> 365, Entra ID e Teams), mas a hospedagem ainda não foi decidida. Tudo o que é
> específico do Azure está em `infra/azure/` e em `.github/workflows/deploy.yml`.
> As imagens e a telemetria (OpenTelemetry) não dependem de provedor.

## Visão geral

```
navegador ──HTTPS──▶ web (nginx: SPA + /api) ──▶ api ──▶ PostgreSQL 16
                                                 worker ─┘
api e worker ──OTLP──▶ agente OpenTelemetry do Container Apps ──▶ Application Insights
stdout (logs JSON) ──────────────────────────────────────────────▶ Log Analytics
```

| Peça | Onde | Observação |
| --- | --- | --- |
| Imagens | `backend/Dockerfile` (alvos `api` e `worker`), `apps/web/Dockerfile` (alvo `prod`) | Go estático em distroless nonroot; web em nginx sem root |
| Homologação | Azure Container Apps | api com ingress interno, web público, worker sem ingress |
| Registry | Azure Container Registry | Os apps puxam com identidade gerenciada (sem senha) |
| Segredos | Azure Key Vault | Os apps leem `database-url` (e `entra-client-secret`, com login Microsoft) por referência ao Key Vault |
| Banco | PostgreSQL 16 Flexible Server (B1ms) | Backup de 7 dias |
| Traces | Application Insights | Via agente OpenTelemetry gerenciado do Container Apps |
| Logs | Log Analytics | JSON com `trace_id` e `span_id` para ir do log ao trace |
| Alertas | Azure Monitor | API com 5xx e contêiner reiniciando, por e-mail (opcional) |

## Testar as imagens de produção na máquina

```bash
make up-prod      # compila api, worker e web e sobe com um Postgres
make smoke-prod   # confere a página, o proxy de /api e a versão
make down-prod    # derruba e apaga os dados
```

O web fica em http://localhost:8088. O CI roda esses mesmos passos no job
"Imagens de produção".

## Telemetria

API e worker usam OpenTelemetry e seguem as variáveis padrão:

| Variável | Uso |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Para onde mandar traces e métricas (OTLP/HTTP). Vazio não exporta nada |
| `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER` | `none` desliga um dos sinais |
| `OTEL_TRACES_SAMPLER_ARG` | Fração dos traces novos amostrados, de 0 a 1 (padrão 1) |
| `OTEL_SDK_DISABLED` | `true` desliga tudo |

O que é medido hoje:

- um span por requisição HTTP com o nome da rota (`GET /api/v1/health`), sem o `/healthz`;
- a métrica `http.server.request.duration` por rota, método e status;
- memória, GC e goroutines do processo;
- `trace_id` e `span_id` em todo log feito com o contexto da requisição.

Spans do banco (pgx) e dos jobs da fila ainda não existem; o banco e a fila
chegaram no M02 e a instrumentação deles fica para quando houver queries reais.

### Ver localmente

```bash
make up-obs
```

Sobe o ambiente de desenvolvimento e o [Grafana LGTM](https://github.com/grafana/docker-otel-lgtm)
em http://localhost:3000. Traces em Explore > Tempo, métricas em Explore >
Prometheus (por exemplo `http_server_request_duration_seconds_count`).

### Ver em homologação

- **Application Insights** `appi-timetrack-stg`: Mapa do aplicativo, Falhas,
  Desempenho e Pesquisa de transações.
- **Log Analytics** `log-timetrack-stg`: logs dos apps em `ContainerAppConsoleLogs_CL`
  e eventos da plataforma em `ContainerAppSystemLogs_CL`. Para achar os logs de
  um trace:

  ```kusto
  ContainerAppConsoleLogs_CL
  | where Log_s has "<trace_id>"
  ```

O agente gerenciado do Container Apps só aceita traces e logs para o
Application Insights, então as métricas OpenTelemetry ficam desligadas lá
(`OTEL_METRICS_EXPORTER=none`). Requisições, CPU, memória e reinícios vêm das
métricas da própria plataforma.

## Ligar a homologação no Azure

O workflow **Deploy homologação** roda a cada merge na `main`, mas fica
desligado (só mostra um aviso) até estes passos serem feitos uma vez. Eles
criam recursos pagos e exigem permissão na assinatura, por isso não são
automáticos.

### 1. Resource group e identidade do GitHub

Com a [CLI do Azure](https://learn.microsoft.com/cli/azure/install-azure-cli)
logada (`az login`) numa conta com permissão de Owner na assinatura:

```bash
SUB=<id da assinatura>
RG=rg-timetrack-stg
LOCATION=brazilsouth

az account set --subscription "$SUB"
for p in Microsoft.App Microsoft.ContainerRegistry Microsoft.DBforPostgreSQL \
         Microsoft.KeyVault Microsoft.OperationalInsights Microsoft.Insights; do
  az provider register --namespace "$p"
done
az group create --name "$RG" --location "$LOCATION"

# Aplicativo do Entra ID que o GitHub Actions usa, sem senha (OIDC).
APP_ID=$(az ad app create --display-name timetrack-github-deploy --query appId -o tsv)
az ad sp create --id "$APP_ID"
az ad app federated-credential create --id "$APP_ID" --parameters '{
  "name": "github-staging",
  "issuer": "https://token.actions.githubusercontent.com",
  "subject": "repo:alveshm/timetrack:environment:staging",
  "audiences": ["api://AzureADTokenExchange"]
}'

# Contributor cria os recursos; RBAC Administrator dá à identidade dos apps
# acesso ao registry e ao Key Vault. Os dois só valem dentro do resource group.
SCOPE=/subscriptions/$SUB/resourceGroups/$RG
az role assignment create --assignee "$APP_ID" --role Contributor --scope "$SCOPE"
az role assignment create --assignee "$APP_ID" --role "Role Based Access Control Administrator" --scope "$SCOPE"

echo "AZURE_CLIENT_ID=$APP_ID"
echo "AZURE_TENANT_ID=$(az account show --query tenantId -o tsv)"
echo "AZURE_SUBSCRIPTION_ID=$SUB"
```

### 2. Configuração no GitHub

Em **Settings > Environments**, crie o ambiente `staging` (dá para exigir
aprovação ou restringir à `main` ali). Depois:

| Onde | Nome | Valor |
| --- | --- | --- |
| Settings > Secrets and variables > Actions > Variables (do repositório) | `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID` | Saída do passo 1 |
| Idem | `AZURE_RESOURCE_GROUP` | `rg-timetrack-stg` |
| Idem (opcional) | `ALERT_EMAIL` | E-mail que recebe os alertas |
| Environments > staging > Secrets | `POSTGRES_ADMIN_PASSWORD` | Senha forte gerada para o banco, por exemplo `openssl rand -base64 24` |
| Variables (recomendado) | `SIGNUP_ALLOWED_DOMAINS` | Domínio da empresa (`empresa.com.br`): só e-mails dele criam conta. Vazio aceita qualquer um |
| Variables (opcional) | `ENTRA_TENANT_ID`, `ENTRA_CLIENT_ID` | Liga o login com a conta Microsoft ([login.md](login.md#registrar-o-app-no-entra-id)) |
| Environments > staging > Secrets (opcional) | `ENTRA_CLIENT_SECRET` | Segredo do registro de app; vai para o Key Vault como `entra-client-secret` |
| Variables (opcional) | `JIRA_CLIENT_ID`, `JIRA_SITE_URL` | App OAuth da Atlassian ([jira.md](jira.md#homologação)). Vazio deixa o Jira desligado |
| Environments > staging > Secrets (com o Jira ou o Outlook) | `JIRA_CLIENT_SECRET`, `TOKEN_ENCRYPTION_KEY` | Vão para o Key Vault como `jira-client-secret` e `token-encryption-key`. Com o login Microsoft e `TOKEN_ENCRYPTION_KEY`, as sugestões do Outlook ligam sozinhas ([outlook.md](outlook.md#registro-de-app)) |
| Variables (opcional) | `PUBLIC_URL` | Endereço público, se houver domínio próprio. Vazio usa o do Container App web |

O login com e-mail e senha funciona sem nada disso. A primeira conta criada em
homologação vira admin, então crie a sua logo depois do primeiro deploy (ou
limite o cadastro com `SIGNUP_ALLOWED_DOMAINS`). Com a conta Microsoft
ligada, cadastre `<endereço>/api/v1/auth/callback` como redirect URI no
registro de app.

As variáveis ficam no repositório (não no ambiente) porque o workflow decide
por elas se o deploy está ligado.

### 3. Primeiro deploy

Rode **Actions > Deploy homologação > Run workflow** ou faça um merge na
`main`. O primeiro leva uns 10 minutos, quase tudo criando o Postgres. O
resumo do job mostra o endereço da homologação.

### Custos

Na ordem de US$ 30 a 50 por mês em homologação, a maior parte do Postgres B1ms
e do worker sempre ligado. A API e o web escalam a zero sem uso
(`minReplicas = 0` em `infra/azure/staging.bicepparam`). Confira na
[calculadora do Azure](https://azure.microsoft.com/pricing/calculator/) para a
região escolhida.

## Migrações no deploy

A API e o worker recusam subir com migração pendente, então o job `deploy`
roda as migrações antes de trocar os apps:

1. Aplica o Bicep com `DEPLOY_STAGE=migrate`: o Container Apps Job
   `caj-timetrack-stg-migrate` passa a usar a imagem nova da API, que traz o
   binário `migrate`. Os apps não mudam.
2. Dispara o job (`migrate up`) e espera terminar. Se falhar, o deploy para e
   os apps continuam na versão anterior. Os logs do job ficam no Log Analytics.
3. Aplica o Bicep com `DEPLOY_STAGE=apps` e troca api, worker e web.

Para rodar na mão: `az containerapp job start -g <resource group> -n caj-timetrack-stg-migrate`.
O `make up-prod` faz o mesmo na máquina com o serviço `migrate`.

Como a versão anterior da API continua no ar enquanto o job roda, uma migração
precisa ser compatível com o código da versão anterior (adicionar coluna ou
tabela, sim; renomear ou apagar, só em dois deploys).

## Pendências conhecidas

- **Rede do banco:** o Postgres aceita conexões de serviços do Azure com TLS e
  senha. Para produção, a ideia é VNet integrada com acesso privado.
- **Segredos novos** (Jira, chave de cifra dos tokens) entram como
  segredos no Key Vault e referências em `infra/azure/main.bicep`, nos módulos
  que os usam.
- **Produção:** o mesmo Bicep com `environmentName = 'production'` e um
  `production.bicepparam`, quando houver data para isso.
