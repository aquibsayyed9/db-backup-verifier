// Deploys db-backup-verifier as scheduled Azure Container Apps jobs: weekly
// point-in-time and monthly long-term retention restore tests. It creates the
// managed identity they run as and gives it the Azure permissions it needs.
//
// The one step left by hand is the SQL login on the test instance: run the
// statement in the sqlLoginStatement output as the instance's Entra admin.
//
//   az deployment group create -g <jobs-rg> -f deploy/azure/main.bicep \
//     -p subnetId=<id> srcResourceGroup=<rg> srcInstance=<mi> srcDatabase=<db> \
//        dstResourceGroup=<rg> dstInstance=<mi>

@description('Subnet for the Container Apps environment: /27 or larger, delegated to Microsoft.App/environments, able to reach the test instance on port 1433.')
param subnetId string

@description('Production instance whose backups are tested. The tool never connects to it, it only reads its backups through Azure.')
param srcSubscriptionId string = subscription().subscriptionId
param srcResourceGroup string
param srcInstance string
param srcDatabase string

@description('Test instance the backups are restored onto. Same region as the source, never production.')
param dstSubscriptionId string = subscription().subscriptionId
param dstResourceGroup string
param dstInstance string

@description('Also test long-term retention backups. Azure lists them per subscription, so this grants backup read access on the whole source subscription instead of the source instance only.')
param enableLtr bool = true

@description('Cron schedules, in UTC.')
param pitrSchedule string = '23 1 * * 6'
param ltrSchedule string = '47 1 2 * *'

@description('More settings as environment variables, e.g. {"CHECK_NONEMPTY_TABLES": "dbo.Customers", "RESULTS_DB": "Ops"}. See the README.')
param settings object = {}

@description('Slack incoming webhook for PASSED/FAILED messages. Optional.')
@secure()
param slackWebhookUrl string = ''

param image string = 'ghcr.io/aquibsayyed9/db-backup-verifier:0.1.0'
param namePrefix string = 'backup-verify'
param location string = resourceGroup().location

// Built-in "SQL Managed Instance Contributor": create and delete databases on the test instance.
var miContributorRoleId = '4939a1f6-9ae0-4e48-a1e0-f2cbe897382d'

resource identity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: '${namePrefix}-identity'
  location: location
}

// ---- Azure permissions -------------------------------------------------------

module sourceRole 'source-role.bicep' = {
  name: '${namePrefix}-source-role'
  scope: subscription(srcSubscriptionId)
  params: {
    principalId: identity.properties.principalId
    assignAtSubscription: enableLtr
  }
}

// Point-in-time only: read backups of the source instance, nothing wider.
module sourceAccess 'role-on-instance.bicep' = if (!enableLtr) {
  name: '${namePrefix}-source-access'
  scope: resourceGroup(srcSubscriptionId, srcResourceGroup)
  params: {
    instanceName: srcInstance
    roleDefinitionId: sourceRole.outputs.roleDefinitionId
    principalId: identity.properties.principalId
  }
}

module targetAccess 'role-on-instance.bicep' = {
  name: '${namePrefix}-target-access'
  scope: resourceGroup(dstSubscriptionId, dstResourceGroup)
  params: {
    instanceName: dstInstance
    roleDefinitionId: subscriptionResourceId(dstSubscriptionId, 'Microsoft.Authorization/roleDefinitions', miContributorRoleId)
    principalId: identity.properties.principalId
  }
}

// ---- Jobs --------------------------------------------------------------------

resource logs 'Microsoft.OperationalInsights/workspaces@2023-09-01' = {
  name: '${namePrefix}-logs'
  location: location
  properties: {
    sku: { name: 'PerGB2018' }
    retentionInDays: 30
  }
}

resource env 'Microsoft.App/managedEnvironments@2024-03-01' = {
  name: '${namePrefix}-env'
  location: location
  properties: {
    vnetConfiguration: {
      infrastructureSubnetId: subnetId
      internal: true
    }
    workloadProfiles: [
      { name: 'Consumption', workloadProfileType: 'Consumption' }
    ]
    appLogsConfiguration: {
      destination: 'log-analytics'
      logAnalyticsConfiguration: {
        customerId: logs.properties.customerId
        sharedKey: logs.listKeys().primarySharedKey
      }
    }
  }
}

var jobs = concat(
  [{ mode: 'pitr', schedule: pitrSchedule }],
  enableLtr ? [{ mode: 'ltr', schedule: ltrSchedule }] : []
)

var requiredSettings = {
  AZURE_CLIENT_ID: identity.properties.clientId
  SRC_SUBSCRIPTION_ID: srcSubscriptionId
  SRC_RG: srcResourceGroup
  SRC_MI: srcInstance
  SRC_DB: srcDatabase
  DST_SUBSCRIPTION_ID: dstSubscriptionId
  DST_RG: dstResourceGroup
  DST_MI: dstInstance
  RUN_ID: 'aca'
}

resource job 'Microsoft.App/jobs@2024-03-01' = [for j in jobs: {
  name: '${namePrefix}-${j.mode}'
  location: location
  identity: {
    type: 'UserAssigned'
    userAssignedIdentities: { '${identity.id}': {} }
  }
  properties: {
    environmentId: env.id
    workloadProfileName: 'Consumption'
    configuration: {
      triggerType: 'Schedule'
      scheduleTriggerConfig: {
        cronExpression: j.schedule
        parallelism: 1
        replicaCompletionCount: 1
      }
      replicaTimeout: 28800 // 8 hours: restore and CHECKDB timeouts plus cleanup
      replicaRetryLimit: 0 // a failed test is a result, not something to retry
      secrets: empty(slackWebhookUrl) ? [] : [{ name: 'slack-webhook', value: slackWebhookUrl }]
    }
    template: {
      containers: [
        {
          name: 'db-backup-verifier'
          image: image
          resources: { cpu: json('0.5'), memory: '1Gi' }
          env: concat(
            map(items(union(settings, requiredSettings, { MODE: j.mode })), s => { name: s.key, value: string(s.value) }),
            empty(slackWebhookUrl) ? [] : [{ name: 'SLACK_WEBHOOK_URL', secretRef: 'slack-webhook' }]
          )
        }
      ]
    }
  }
  dependsOn: [sourceRole, sourceAccess, targetAccess]
}]

output identityName string = identity.name
output sqlLoginStatement string = 'In master on ${dstInstance}: CREATE LOGIN [${identity.name}] FROM EXTERNAL PROVIDER; ALTER SERVER ROLE sysadmin ADD MEMBER [${identity.name}];'
output firstRunCommand string = 'az containerapp job start -g ${resourceGroup().name} -n ${namePrefix}-pitr'
