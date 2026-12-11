// Ambiente do Timetrack no Azure (homologação ou produção) num resource group.
//
// Cria:
//   - Log Analytics e Application Insights (logs, traces e alertas)
//   - Azure Container Registry para as imagens
//   - Key Vault com os segredos que os apps leem (database-url e, com login
//     Microsoft, entra-client-secret)
//   - PostgreSQL 16 Flexible Server
//   - Ambiente do Container Apps com o agente OpenTelemetry gerenciado, que
//     manda os traces dos apps para o Application Insights
//   - Container Apps api (ingress interno), worker (sem ingress) e web
//     (ingress público, nginx que serve o frontend e encaminha /api)
//   - Container Apps Job migrate (disparo manual), que roda `migrate up` com a
//     imagem da API
//   - Identidade gerenciada dos apps, com AcrPull e leitura de segredos no Key Vault
//
// O workflow de deploy roda este arquivo em três etapas (parâmetro stage):
//   platform  sem imagens, garante registry, Key Vault, banco e ambiente
//   migrate   aponta o job de migração para a imagem nova; o workflow dispara o
//             job e espera terminar, sem tocar nos apps
//   apps      troca a imagem de api, worker e web
// A API e o worker recusam subir com migração pendente, por isso a ordem.

targetScope = 'resourceGroup'

@description('Nome curto do ambiente, usado nos nomes dos recursos e em APP_ENV.')
@allowed(['staging', 'production'])
param environmentName string = 'staging'

@description('Região dos recursos.')
param location string = resourceGroup().location

@description('Tag das imagens a publicar (SHA do commit). Vazio cria só a plataforma.')
param imageTag string = ''

@description('Etapa do deploy: platform (só a base), migrate (job de migração com a imagem nova) ou apps (job e apps).')
@allowed(['platform', 'migrate', 'apps'])
param stage string = empty(imageTag) ? 'platform' : 'apps'

@description('Senha do administrador do PostgreSQL. Vem de um segredo do GitHub.')
@secure()
param postgresAdminPassword string

@description('Usuário administrador do PostgreSQL.')
param postgresAdminUser string = 'timetrack'

@description('E-mail que recebe os alertas. Vazio não cria alertas.')
param alertEmail string = ''

@description('Réplicas mínimas da API e do web. 0 desliga quando não há uso (a primeira requisição demora alguns segundos).')
@minValue(0)
param minReplicas int = 0

@description('Fração dos traces amostrados (0 a 1).')
param traceSampleRatio string = '1'

@description('Login Microsoft (opcional): "Directory (tenant) ID" do registro de app no Entra ID. Vazio deixa só e-mail e senha. Ver docs/login.md.')
param entraTenantId string = ''

@description('Login Microsoft (opcional): "Application (client) ID" do registro de app no Entra ID.')
param entraClientId string = ''

@description('Login Microsoft (opcional): segredo do registro de app. Vem de um segredo do GitHub e fica no Key Vault.')
@secure()
param entraClientSecret string = ''

@description('Cadastro com senha: só aceita e-mails destes domínios, separados por vírgula. Vazio aceita qualquer um.')
param signupAllowedDomains string = ''

@description('Jira (M05): Client ID do app OAuth 2.0 no Atlassian Developer Console. Vazio desliga a integração. Ver docs/jira.md.')
param jiraClientId string = ''

@description('Jira: segredo do app OAuth 2.0 da Atlassian. Vem de um segredo do GitHub e fica no Key Vault.')
@secure()
param jiraClientSecret string = ''

@description('Chave (base64, 32 bytes) que cifra os tokens das integrações no banco. Obrigatória com jiraClientId e com as sugestões do Outlook.')
@secure()
param tokenEncryptionKey string = ''

@description('Jira: site fixo (https://empresa.atlassian.net) quando as contas enxergam mais de um. Opcional.')
param jiraSiteUrl string = ''

@description('Sugestões do Outlook (M14): ligam quando o login Microsoft (entra*) e tokenEncryptionKey estão configurados, reaproveitando o mesmo registro de app. false desliga. Ver docs/outlook.md.')
param outlookEnabled bool = true

@description('Endereço público do sistema, se houver domínio próprio. Vazio usa o endereço do Container App web.')
param publicUrl string = ''

var short = environmentName == 'production' ? 'prd' : 'stg'
var suffix = uniqueString(resourceGroup().id)
var tags = {
  app: 'timetrack'
  environment: environmentName
}
var deployApps = stage == 'apps' && !empty(imageTag)
var deployMigrateJob = stage != 'platform' && !empty(imageTag)
var apiAppName = 'ca-timetrack-${short}-api'
var webAppName = 'ca-timetrack-${short}-web'

// ---------- Logs e monitoração ----------

resource logs 'Microsoft.OperationalInsights/workspaces@2023-09-01' = {
  name: 'log-timetrack-${short}'
  location: location
  tags: tags
  properties: {
    sku: { name: 'PerGB2018' }
    retentionInDays: 30
  }
}

resource appInsights 'Microsoft.Insights/components@2020-02-02' = {
  name: 'appi-timetrack-${short}'
  location: location
  tags: tags
  kind: 'web'
  properties: {
    Application_Type: 'web'
    WorkspaceResourceId: logs.id
  }
}

// ---------- Identidade dos apps ----------

resource appIdentity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: 'id-timetrack-${short}'
  location: location
  tags: tags
}

// ---------- Registry ----------

resource registry 'Microsoft.ContainerRegistry/registries@2023-07-01' = {
  name: 'crtimetrack${short}${suffix}'
  location: location
  tags: tags
  sku: { name: 'Basic' }
  properties: {
    adminUserEnabled: false
  }
}

var acrPullRole = subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '7f951dda-4ed3-4680-a7ca-43fe172d538d')

resource acrPull 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(registry.id, appIdentity.id, acrPullRole)
  scope: registry
  properties: {
    roleDefinitionId: acrPullRole
    principalId: appIdentity.properties.principalId
    principalType: 'ServicePrincipal'
  }
}

// ---------- Banco ----------

resource postgres 'Microsoft.DBforPostgreSQL/flexibleServers@2024-08-01' = {
  name: 'psql-timetrack-${short}-${suffix}'
  location: location
  tags: tags
  sku: {
    name: 'Standard_B1ms'
    tier: 'Burstable'
  }
  properties: {
    version: '16'
    administratorLogin: postgresAdminUser
    administratorLoginPassword: postgresAdminPassword
    storage: { storageSizeGB: 32 }
    backup: {
      backupRetentionDays: 7
      geoRedundantBackup: 'Disabled'
    }
    highAvailability: { mode: 'Disabled' }
    network: { publicNetworkAccess: 'Enabled' }
  }
}

resource database 'Microsoft.DBforPostgreSQL/flexibleServers/databases@2024-08-01' = {
  parent: postgres
  name: 'timetrack'
  properties: {
    charset: 'UTF8'
    collation: 'en_US.utf8'
  }
}

// Libera só o tráfego que sai de serviços do Azure (o Container Apps). Para
// isolar de vez, troque por VNet integrada; fica para a produção.
resource allowAzure 'Microsoft.DBforPostgreSQL/flexibleServers/firewallRules@2024-08-01' = {
  parent: postgres
  name: 'AllowAzureServices'
  properties: {
    startIpAddress: '0.0.0.0'
    endIpAddress: '0.0.0.0'
  }
}

// ---------- Segredos ----------

resource vault 'Microsoft.KeyVault/vaults@2023-07-01' = {
  name: 'kv-tt-${short}-${suffix}'
  location: location
  tags: tags
  properties: {
    tenantId: subscription().tenantId
    sku: {
      family: 'A'
      name: 'standard'
    }
    enableRbacAuthorization: true
    enableSoftDelete: true
    softDeleteRetentionInDays: 7
  }
}

var secretsUserRole = subscriptionResourceId('Microsoft.Authorization/roleDefinitions', '4633458b-17de-408a-b874-0445c86b69e6')

resource vaultSecretsUser 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(vault.id, appIdentity.id, secretsUserRole)
  scope: vault
  properties: {
    roleDefinitionId: secretsUserRole
    principalId: appIdentity.properties.principalId
    principalType: 'ServicePrincipal'
  }
}

resource databaseUrlSecret 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = {
  parent: vault
  name: 'database-url'
  properties: {
    value: 'postgres://${postgresAdminUser}:${uriComponent(postgresAdminPassword)}@${postgres.properties.fullyQualifiedDomainName}:5432/${database.name}?sslmode=require'
  }
}

var microsoftLogin = !empty(entraClientId)

resource entraClientSecretSecret 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = if (microsoftLogin) {
  parent: vault
  name: 'entra-client-secret'
  properties: {
    value: entraClientSecret
  }
}

// Segredos do Jira só existem com a integração ligada.
var jiraEnabled = !empty(jiraClientId)

resource jiraClientSecretSecret 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = if (jiraEnabled) {
  parent: vault
  name: 'jira-client-secret'
  properties: {
    value: jiraClientSecret
  }
}

// Sugestões do Outlook: mesmo registro de app do login Microsoft (com o
// callback /api/v1/integrations/outlook/callback e a permissão Calendars.Read).
var outlookOn = outlookEnabled && microsoftLogin && !empty(tokenEncryptionKey)
var tokensEnabled = jiraEnabled || outlookOn

resource tokenEncryptionKeySecret 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = if (tokensEnabled) {
  parent: vault
  name: 'token-encryption-key'
  properties: {
    value: tokenEncryptionKey
  }
}

// ---------- Ambiente do Container Apps ----------

resource containerEnv 'Microsoft.App/managedEnvironments@2024-10-02-preview' = {
  name: 'cae-timetrack-${short}'
  location: location
  tags: tags
  properties: {
    // stdout e stderr dos contêineres (os logs JSON dos apps) vão para o Log Analytics.
    appLogsConfiguration: {
      destination: 'log-analytics'
      logAnalyticsConfiguration: {
        customerId: logs.properties.customerId
        sharedKey: logs.listKeys().primarySharedKey
      }
    }
    // Agente OpenTelemetry gerenciado: preenche OTEL_EXPORTER_OTLP_* nos apps
    // e entrega os traces ao Application Insights.
    appInsightsConfiguration: {
      connectionString: appInsights.properties.ConnectionString
    }
    openTelemetryConfiguration: {
      tracesConfiguration: {
        destinations: ['appInsights']
      }
    }
    workloadProfiles: [
      {
        name: 'Consumption'
        workloadProfileType: 'Consumption'
      }
    ]
  }
}

// ---------- Apps ----------

var registries = [
  {
    server: registry.properties.loginServer
    identity: appIdentity.id
  }
]

var secrets = concat([
  {
    name: 'database-url'
    keyVaultUrl: databaseUrlSecret.properties.secretUri
    identity: appIdentity.id
  }
], microsoftLogin ? [
  {
    name: 'entra-client-secret'
    keyVaultUrl: entraClientSecretSecret!.properties.secretUri
    identity: appIdentity.id
  }
] : [], jiraEnabled ? [
  {
    name: 'jira-client-secret'
    keyVaultUrl: jiraClientSecretSecret!.properties.secretUri
    identity: appIdentity.id
  }
] : [], tokensEnabled ? [
  {
    name: 'token-encryption-key'
    keyVaultUrl: tokenEncryptionKeySecret!.properties.secretUri
    identity: appIdentity.id
  }
] : [])

// O web é público em https://<nome>.<domínio do ambiente>; o callback do login
// fica em <publicUrl>/api/v1/auth/callback e precisa estar no registro de app.
var effectivePublicUrl = empty(publicUrl) ? 'https://${webAppName}.${containerEnv.properties.defaultDomain}' : publicUrl

var backendEnv = [
  { name: 'APP_ENV', value: environmentName }
  { name: 'LOG_LEVEL', value: 'info' }
  { name: 'DATABASE_URL', secretRef: 'database-url' }
  { name: 'OTEL_TRACES_SAMPLER_ARG', value: traceSampleRatio }
  // O agente gerenciado só aceita traces e logs para o Application Insights.
  // Métricas de CPU, memória, requisições e reinícios vêm da própria plataforma.
  { name: 'OTEL_METRICS_EXPORTER', value: 'none' }
]

// Jira, só com a integração ligada: a API conecta as contas e o worker envia
// os worklogs (M13) com os tokens de cada pessoa, então os dois precisam das
// mesmas variáveis. O callback é <publicUrl>/api/v1/integrations/jira/callback.
var jiraEnv = jiraEnabled ? [
  { name: 'JIRA_CLIENT_ID', value: jiraClientId }
  { name: 'JIRA_CLIENT_SECRET', secretRef: 'jira-client-secret' }
  { name: 'JIRA_SITE_URL', value: jiraSiteUrl }
] : []

// Chave que cifra os tokens do Jira e do Outlook (API e worker).
var tokenEnv = tokensEnabled ? [
  { name: 'TOKEN_ENCRYPTION_KEY', secretRef: 'token-encryption-key' }
] : []

// Variáveis só da API (worker e migrate não usam). Login: e-mail e senha
// sempre; a conta Microsoft só com o registro de app configurado.
var apiEnv = concat([
  { name: 'PUBLIC_URL', value: effectivePublicUrl }
  { name: 'SIGNUP_ALLOWED_DOMAINS', value: signupAllowedDomains }
], microsoftLogin ? [
  { name: 'ENTRA_TENANT_ID', value: entraTenantId }
  { name: 'ENTRA_CLIENT_ID', value: entraClientId }
  { name: 'ENTRA_CLIENT_SECRET', secretRef: 'entra-client-secret' }
] : [], jiraEnv, tokenEnv, microsoftLogin && !outlookOn ? [
  // Sem isso a API ligaria o Outlook com as ENTRA_* e pediria TOKEN_ENCRYPTION_KEY.
  { name: 'OUTLOOK_ENABLED', value: 'false' }
] : [])

// Variáveis só do worker: envia os worklogs do Jira (M13) e lê as agendas do
// Outlook (M14) com a conta de cada pessoa; o Outlook assina o webhook do
// Graph em <publicUrl>/api/v1/webhooks/msgraph.
var workerEnv = concat(jiraEnv, tokenEnv, outlookOn ? [
  { name: 'PUBLIC_URL', value: effectivePublicUrl }
  { name: 'ENTRA_TENANT_ID', value: entraTenantId }
  { name: 'ENTRA_CLIENT_ID', value: entraClientId }
  { name: 'ENTRA_CLIENT_SECRET', secretRef: 'entra-client-secret' }
] : [])

var identity = {
  type: 'UserAssigned'
  userAssignedIdentities: {
    '${appIdentity.id}': {}
  }
}

// Roda `migrate up` com a imagem da API. Disparado pelo workflow de deploy entre
// as etapas migrate e apps (az containerapp job start).
resource migrateJob 'Microsoft.App/jobs@2024-03-01' = if (deployMigrateJob) {
  name: 'caj-timetrack-${short}-migrate'
  location: location
  tags: tags
  identity: identity
  dependsOn: [acrPull, vaultSecretsUser, allowAzure]
  properties: {
    environmentId: containerEnv.id
    workloadProfileName: 'Consumption'
    configuration: {
      triggerType: 'Manual'
      manualTriggerConfig: {
        parallelism: 1
        replicaCompletionCount: 1
      }
      // Sem nova tentativa automática: uma migração que falhou precisa de gente olhando.
      replicaRetryLimit: 0
      replicaTimeout: 600
      registries: registries
      secrets: secrets
    }
    template: {
      containers: [
        {
          name: 'migrate'
          image: '${registry.properties.loginServer}/timetrack-api:${imageTag}'
          command: ['migrate']
          args: ['up']
          resources: {
            cpu: json('0.25')
            memory: '0.5Gi'
          }
          env: backendEnv
        }
      ]
    }
  }
}

resource api 'Microsoft.App/containerApps@2024-03-01' = if (deployApps) {
  name: apiAppName
  location: location
  tags: tags
  identity: identity
  dependsOn: [acrPull, vaultSecretsUser, allowAzure]
  properties: {
    environmentId: containerEnv.id
    workloadProfileName: 'Consumption'
    configuration: {
      activeRevisionsMode: 'Single'
      // Só o web fala com a API; o navegador chega nela pelo /api do nginx.
      ingress: {
        external: false
        targetPort: 8080
        transport: 'http'
      }
      registries: registries
      secrets: secrets
    }
    template: {
      containers: [
        {
          name: 'api'
          image: '${registry.properties.loginServer}/timetrack-api:${imageTag}'
          resources: {
            cpu: json('0.25')
            memory: '0.5Gi'
          }
          env: concat(backendEnv, apiEnv)
          probes: [
            {
              type: 'Liveness'
              httpGet: {
                path: '/healthz'
                port: 8080
              }
              periodSeconds: 10
            }
            {
              type: 'Readiness'
              httpGet: {
                path: '/api/v1/health'
                port: 8080
              }
              periodSeconds: 10
              failureThreshold: 3
            }
          ]
        }
      ]
      scale: {
        minReplicas: minReplicas
        maxReplicas: 3
      }
    }
  }
}

resource worker 'Microsoft.App/containerApps@2024-03-01' = if (deployApps) {
  name: 'ca-timetrack-${short}-worker'
  location: location
  tags: tags
  identity: identity
  dependsOn: [acrPull, vaultSecretsUser, allowAzure]
  properties: {
    environmentId: containerEnv.id
    workloadProfileName: 'Consumption'
    configuration: {
      activeRevisionsMode: 'Single'
      registries: registries
      secrets: secrets
    }
    template: {
      containers: [
        {
          name: 'worker'
          image: '${registry.properties.loginServer}/timetrack-worker:${imageTag}'
          resources: {
            cpu: json('0.25')
            memory: '0.5Gi'
          }
          env: concat(backendEnv, workerEnv)
          probes: [
            {
              type: 'Liveness'
              httpGet: {
                path: '/healthz'
                port: 8081
              }
              periodSeconds: 30
              failureThreshold: 4
            }
          ]
        }
      ]
      // Sem ingress não há como escalar a zero; uma réplica fica sempre ligada.
      scale: {
        minReplicas: 1
        maxReplicas: 1
      }
    }
  }
}

resource web 'Microsoft.App/containerApps@2024-03-01' = if (deployApps) {
  name: webAppName
  location: location
  tags: tags
  identity: identity
  dependsOn: [acrPull]
  properties: {
    environmentId: containerEnv.id
    workloadProfileName: 'Consumption'
    configuration: {
      activeRevisionsMode: 'Single'
      ingress: {
        external: true
        targetPort: 8080
        transport: 'auto'
        allowInsecure: false
      }
      registries: registries
    }
    template: {
      containers: [
        {
          name: 'web'
          image: '${registry.properties.loginServer}/timetrack-web:${imageTag}'
          resources: {
            cpu: json('0.25')
            memory: '0.5Gi'
          }
          env: [
            // Dentro do ambiente, os apps se acham pelo nome.
            { name: 'API_UPSTREAM', value: 'http://${apiAppName}' }
          ]
          probes: [
            {
              type: 'Liveness'
              httpGet: {
                path: '/nginx-health'
                port: 8080
              }
              periodSeconds: 10
            }
          ]
        }
      ]
      scale: {
        minReplicas: minReplicas
        maxReplicas: 3
      }
    }
  }
}

// ---------- Alertas ----------

resource actionGroup 'Microsoft.Insights/actionGroups@2023-01-01' = if (!empty(alertEmail)) {
  name: 'ag-timetrack-${short}'
  location: 'global'
  tags: tags
  properties: {
    groupShortName: 'tt-${short}'
    enabled: true
    emailReceivers: [
      {
        name: 'email'
        emailAddress: alertEmail
        useCommonAlertSchema: true
      }
    ]
  }
}

resource apiErrorsAlert 'Microsoft.Insights/scheduledQueryRules@2023-03-15-preview' = if (!empty(alertEmail)) {
  name: 'alert-timetrack-${short}-api-5xx'
  location: location
  tags: tags
  properties: {
    displayName: 'Timetrack ${environmentName}: API com erros 5xx'
    description: 'Mais de 5 respostas 5xx da API em 15 minutos.'
    severity: 2
    enabled: true
    scopes: [logs.id]
    evaluationFrequency: 'PT5M'
    windowSize: 'PT15M'
    criteria: {
      allOf: [
        {
          query: 'AppRequests | where AppRoleName == "timetrack-api" and toint(ResultCode) >= 500'
          timeAggregation: 'Count'
          operator: 'GreaterThan'
          threshold: 5
          failingPeriods: {
            numberOfEvaluationPeriods: 1
            minFailingPeriodsToAlert: 1
          }
        }
      ]
    }
    actions: {
      actionGroups: [actionGroup.id]
    }
  }
}

resource restartsAlert 'Microsoft.Insights/scheduledQueryRules@2023-03-15-preview' = if (!empty(alertEmail)) {
  name: 'alert-timetrack-${short}-restarts'
  location: location
  tags: tags
  properties: {
    displayName: 'Timetrack ${environmentName}: contêiner reiniciando'
    description: 'Algum app do Timetrack reiniciou mais de 3 vezes em 30 minutos (sonda de liveness ou queda).'
    severity: 2
    enabled: true
    scopes: [logs.id]
    evaluationFrequency: 'PT10M'
    windowSize: 'PT30M'
    criteria: {
      allOf: [
        {
          query: 'ContainerAppSystemLogs_CL | where ContainerAppName_s startswith "ca-timetrack-${short}" and Reason_s in ("ContainerTerminated", "ProbeFailed", "BackOff")'
          timeAggregation: 'Count'
          operator: 'GreaterThan'
          threshold: 3
          failingPeriods: {
            numberOfEvaluationPeriods: 1
            minFailingPeriodsToAlert: 1
          }
        }
      ]
    }
    actions: {
      actionGroups: [actionGroup.id]
    }
  }
}

// ---------- Saídas ----------

output registryName string = registry.name
output registryLoginServer string = registry.properties.loginServer
output keyVaultName string = vault.name
output webUrl string = deployApps ? 'https://${web!.properties.configuration.ingress.fqdn}' : ''
output appInsightsName string = appInsights.name
output migrateJobName string = deployMigrateJob ? migrateJob.name : ''
