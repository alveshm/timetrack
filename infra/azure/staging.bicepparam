// Parâmetros da homologação. O workflow de deploy passa IMAGE_TAG e
// POSTGRES_ADMIN_PASSWORD pelo ambiente, e DEPLOY_STAGE (platform, migrate
// ou apps); ALERT_EMAIL é opcional.
using 'main.bicep'

param environmentName = 'staging'
param imageTag = readEnvironmentVariable('IMAGE_TAG', '')
param stage = readEnvironmentVariable('DEPLOY_STAGE', 'platform')
param postgresAdminPassword = readEnvironmentVariable('POSTGRES_ADMIN_PASSWORD')
param alertEmail = readEnvironmentVariable('ALERT_EMAIL', '')
param minReplicas = 0
param traceSampleRatio = '1'
