// The least-privilege role for reading the source instance's backups (same
// actions as source-reader-role.json). When long-term retention is tested it
// is also assigned here, at subscription level, where Azure lists LTR backups.
targetScope = 'subscription'

param principalId string
param assignAtSubscription bool

resource role 'Microsoft.Authorization/roleDefinitions@2022-04-01' = {
  name: guid(subscription().id, 'db-backup-verifier-source-reader')
  properties: {
    roleName: 'MI Backup Verifier - Source Reader'
    description: 'Read SQL Managed Instance backups for restore testing. No data or configuration access.'
    assignableScopes: [subscription().id]
    permissions: [
      {
        actions: [
          'Microsoft.Sql/managedInstances/read'
          'Microsoft.Sql/managedInstances/databases/read'
          'Microsoft.Sql/managedInstances/databases/readBackups/action'
          'Microsoft.Sql/locations/longTermRetentionManagedInstances/longTermRetentionDatabases/longTermRetentionManagedInstanceBackups/read'
        ]
        notActions: []
      }
    ]
  }
}

resource assignment 'Microsoft.Authorization/roleAssignments@2022-04-01' = if (assignAtSubscription) {
  name: guid(subscription().id, principalId, role.id)
  properties: {
    roleDefinitionId: role.id
    principalId: principalId
    principalType: 'ServicePrincipal'
  }
}

output roleDefinitionId string = role.id
