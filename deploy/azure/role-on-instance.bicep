// Grants a role on one SQL managed instance.
param instanceName string
param roleDefinitionId string
param principalId string

resource instance 'Microsoft.Sql/managedInstances@2021-11-01' existing = {
  name: instanceName
}

resource assignment 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  scope: instance
  name: guid(instance.id, principalId, roleDefinitionId)
  properties: {
    roleDefinitionId: roleDefinitionId
    principalId: principalId
    principalType: 'ServicePrincipal'
  }
}
