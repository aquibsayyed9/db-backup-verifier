# Permissions

The identity running the tool (your `az login`, or a managed identity) needs three things. None of them give access to production data.

The Container Apps deployment ([scheduling.md](scheduling.md)) sets up 1 and 2 for you, and prints the statement for 3. When a sign-in is refused, `preflight` also prints the statement for whichever identity it runs as.

## 1. Source (production) instance: read backups

Built-in option: **SQL Managed Instance Contributor** on the source instance. That is broader than needed (it can change the instance), so a custom role is better:

```json
{
  "Name": "MI Backup Verifier - Source Reader",
  "Description": "Read SQL Managed Instance backups for restore testing. No data or configuration access.",
  "Actions": [
    "Microsoft.Sql/managedInstances/read",
    "Microsoft.Sql/managedInstances/databases/read",
    "Microsoft.Sql/managedInstances/databases/readBackups/action",
    "Microsoft.Sql/locations/longTermRetentionManagedInstances/longTermRetentionDatabases/longTermRetentionManagedInstanceBackups/read"
  ],
  "AssignableScopes": ["/subscriptions/<source-subscription-id>"]
}
```

```bash
az role definition create --role-definition @deploy/azure/source-reader-role.json

# point-in-time restores: on the source instance
az role assignment create --assignee <principal-id> --role "MI Backup Verifier - Source Reader" \
  --scope /subscriptions/<sub>/resourceGroups/<rg>/providers/Microsoft.Sql/managedInstances/<source-mi>

# long-term retention: Azure lists LTR backups under the subscription, so also assign there
az role assignment create --assignee <principal-id> --role "MI Backup Verifier - Source Reader" \
  --scope /subscriptions/<sub>
```

The subscription-level assignment lets the identity see (not change) other instances and their backup lists. If that is too broad, put the LTR action in a second role and assign only that at subscription level. Skip it entirely if you never run `-mode ltr`.

## 2. Target (test) instance: create and delete databases

**SQL Managed Instance Contributor** on the test instance only. For cross-subscription restores this includes `Microsoft.Sql/managedInstances/crossSubscriptionPITR/action`, which Azure requires on the target.

## 3. Target instance: a SQL login

The tool signs in to the test instance to run `DBCC CHECKDB` and the data checks. Run this as the instance's Microsoft Entra admin:

```sql
-- in master
CREATE LOGIN [<identity or user name>] FROM EXTERNAL PROVIDER;
ALTER SERVER ROLE sysadmin ADD MEMBER [<identity or user name>];
```

`sysadmin` is needed because every restored database brings production's database users, not this identity, and `CHECKDB` needs owner-level rights. Grant it on the **test instance only**.

## Optional

| Feature | Permission |
|---|---|
| `EVIDENCE_*` upload | **Storage Blob Data Contributor** on the container |
| `RESULTS_DB` table | Covered by `sysadmin` above; otherwise `INSERT` on the results schema |

## Checking it

```bash
db-backup-verifier preflight -config restore.env
```

Preflight reads both instances, lists LTR backups when `MODE=ltr`, and opens a SQL connection. An `AuthorizationFailed` error names the exact missing action.
