# db-backup-verifier

**Prove your Azure SQL Managed Instance backups can actually be restored.**

Azure takes your Managed Instance backups automatically, but a backup you have never restored is a hope, not a plan. `db-backup-verifier` is a single binary that, on a schedule:

1. **Restores** a backup of your production database onto a separate test instance: a point-in-time restore, or a random long-term retention (LTR) backup.
2. **Checks** the restored copy: `DBCC CHECKDB` for corruption, then data checks you configure (tables not empty, row counts, newest record close to the restore point).
3. **Records** the result: a JSON report and log, plus optionally a Slack message, a row in a SQL table (for Grafana) and a copy in Azure Blob Storage.
4. **Deletes** the restored copy.

It never connects to your production database. Production is only touched through Azure's management API, to read backups.

```
 production MI                         test MI
┌──────────────┐  restore (Azure API)  ┌──────────────────────────┐
│  AppDb       │ ───────────────────▶ │  RestoreTest_pitr_…      │
└──────────────┘                       │   ├─ DBCC CHECKDB        │
                                       │   ├─ data checks         │
                                       │   └─ deleted afterwards  │
                                       └──────────────────────────┘
                                                   │
                       report.json · run.log · Slack · results table · blob
```

## Quick start

You need:
- a **test Managed Instance** in the same region as production (it can be in another subscription of the same tenant),
- a machine that can reach the test instance on port 1433,
- the Azure CLI, signed in with `az login`.

```bash
# 1. Download a binary from https://github.com/aquibsayyed9/db-backup-verifier/releases
#    (or: go install github.com/aquibsayyed9/db-backup-verifier@latest)

# 2. Create a settings file and fill in the six required values
db-backup-verifier init > restore.env

# 3. Check settings, sign-in, permissions and network access. Changes nothing.
db-backup-verifier preflight -config restore.env

# 4. Run a real test (about 10–40 minutes, depending on database size)
db-backup-verifier -config restore.env
```

The minimum settings file:

```ini
SRC_SUBSCRIPTION_ID=00000000-0000-0000-0000-000000000000
SRC_RG=my-prod-rg
SRC_MI=my-prod-mi
SRC_DB=MyDatabase
DST_RG=my-test-rg
DST_MI=my-test-mi
```

A run ends with:

```
[checkdb] clean: 0 allocation and 0 consistency errors, took 16m2s
[checks] all passed, took 28s
[cleanup] deleted RestoreTest_pitr_20261208_1050_manual in 18s
=== Result: PASSED; backup point 2026-12-08T08:50:00Z; restore 9m21s, checkdb 16m2s, total 27m40s ===
```

The exit code is `0` when the test passed, `1` when it failed, and `2` for bad usage or settings, so any scheduler can act on it.

## Commands

| Command | What it does |
|---|---|
| `db-backup-verifier [run] [-config FILE] [-mode pitr\|ltr]` | Full test: restore, check, record, clean up |
| `db-backup-verifier preflight [-config FILE]` | Checks settings, sign-in, permissions, instances, region and the SQL connection. Changes nothing |
| `db-backup-verifier init` | Prints a commented sample settings file |
| `db-backup-verifier checks` | Prints the built-in data checks SQL |
| `db-backup-verifier version` | Prints the version |

## Settings

Settings are environment variables. `-config FILE` loads `KEY=VALUE` lines first; variables already set in the environment win, so one file can be shared and a single value overridden per run.

| Setting | Default | Description |
|---|---|---|
| `SRC_SUBSCRIPTION_ID`, `SRC_RG`, `SRC_MI`, `SRC_DB` | **required** | The production instance and database whose backups are tested |
| `DST_RG`, `DST_MI` | **required** | The test instance the backup is restored onto. Never production: the tool refuses if it is the source |
| `DST_SUBSCRIPTION_ID` | source subscription | Target subscription, for cross-subscription restores |
| `DST_FQDN` | read from Azure | Target host name, if it must be overridden |
| `MODE` | `pitr` | `pitr`: point-in-time restore. `ltr`: a random long-term retention backup, so weekly, monthly and yearly backups all get tested over time |
| `RESTORE_OFFSET_MINUTES` | `120` | PITR restore point: this many minutes before now |
| `RESTORE_TIMEOUT_MINUTES` | `360` | Give up on the restore after this long |
| `CHECKDB_TIMEOUT_MINUTES` | `180` | Give up on `DBCC CHECKDB` after this long |
| `KEEP_ON_FAILURE` | `false` | Keep the restored copy when a check fails, for investigation. It is tagged `restore-test-keep` and later runs leave it alone: delete it by hand |
| `REPORT_DIR` | `restore-report` | Where `report.json` and `run.log` are written |
| `SQL_USER`, `SQL_PASSWORD` | unset | SQL authentication instead of Microsoft Entra. Meant for manual runs |
| `SLACK_WEBHOOK_URL` | unset | Slack incoming webhook for PASSED/FAILED messages |
| `NOTIFY_ON_SUCCESS` | `true` | Also post passing runs. A steady stream of ✅ makes a missing run noticeable |
| `RESULTS_DB`, `RESULTS_TABLE` | unset, `restoretest.runs` | Record every run in a table on the test instance. See [docs/grafana.md](docs/grafana.md) |
| `EVIDENCE_STORAGE_ACCOUNT`, `EVIDENCE_CONTAINER` | unset | Upload `report.json` and `run.log` to Azure Blob Storage |
| `CHECKS_SQL` | built in | Path to your own checks script |
| `CHECK_*` | unset | Data check settings, below |

### Data checks

The built-in script (`db-backup-verifier checks`) works on any database. You configure it rather than edit it:

| Setting | Description |
|---|---|
| `CHECK_ROWCOUNT_TABLES` | Comma list of tables to record row counts for. Unset: the `CHECK_ROWCOUNT_TOP` largest tables (default 15) |
| `CHECK_NONEMPTY_TABLES` | Tables that must contain at least one row |
| `CHECK_FRESHNESS_TABLE`, `CHECK_FRESHNESS_COLUMN` | A table and date/time column written to continuously. Its newest value must be within `MAX_DATA_LAG_MINUTES` (default 60) of the restore point. PITR runs only |
| `CHECK_TZ_OFFSET_MINUTES` | `0` if that column holds UTC, `240` for UTC+4, and so on |

Every table you name must exist in the restored copy, otherwise the run fails. Row counts come from metadata, and the checks only return counts and timestamps: no row data is read into reports or logs.

With no `CHECK_*` settings you still get `DBCC CHECKDB` plus row counts for the largest tables.

## Authentication

Azure sign-in uses the standard Azure SDK credential chain (`DefaultAzureCredential`), so the same binary works everywhere:

| Where it runs | Identity used |
|---|---|
| Your machine | `az login` |
| Azure VM, Container Apps, Automation Hybrid Worker | Managed identity. Set `AZURE_CLIENT_ID` for a user-assigned one |
| AKS | Workload identity |
| GitHub Actions | `azure/login` with OIDC |

SQL sign-in uses the **same identity** through Microsoft Entra, so there are no passwords to store. `SQL_USER`/`SQL_PASSWORD` exist for quick manual tests.

Required permissions are listed in [docs/permissions.md](docs/permissions.md). In short: read backups on the source, SQL Managed Instance Contributor on the test instance, and a login on the test instance.

## Scheduling

Any scheduler that can run a binary and look at its exit code works. See [docs/scheduling.md](docs/scheduling.md) for ready-made setups:

- **Azure Container Apps Job** (recommended): serverless, runs inside your VNet, no VM to maintain. One `az deployment` command sets up the jobs, identity and permissions.
- **Linux VM:** systemd timer.
- **Windows VM:** Task Scheduler.
- **GitHub Actions:** self-hosted runner inside the VNet.

The common practice is a point-in-time test weekly and a long-term retention test monthly.

## Requirements and limits

- Source and target must be in the **same Azure region** and the **same Entra tenant**. Cross-subscription point-in-time restore is supported by Azure; the tool sends the cross-subscription restore properties automatically.
- **Long-term retention restores across subscriptions** are not clearly documented by Microsoft. Run `-mode ltr` once by hand before scheduling it.
- If the source uses **TDE with a customer-managed key**, the test instance needs access to that key.
- `DBCC CHECKDB` reads the whole database. Size the test instance so this finishes in your window; a small General Purpose instance is usually enough.
- The restored copy is a **full copy of production data** for the duration of the run. Treat the test instance with production-level access controls. See [docs/security.md](docs/security.md).

## Safety

- The tool only deletes databases whose names start with `RestoreTest_`, and only on the test instance.
- It refuses to run when the target is the source instance.
- It never opens a SQL connection to production.
- Leftover test databases from interrupted runs are removed at the start of the next run, once they are older than the longest a run can take (`RESTORE_TIMEOUT_MINUTES` + `CHECKDB_TIMEOUT_MINUTES` + 1 hour). Younger ones may belong to a run still in progress and are left alone.

## Building from source

```bash
go build -o db-backup-verifier .                                        # Go 1.25+
GOOS=windows GOARCH=amd64 go build -o db-backup-verifier.exe .          # cross-compile
go test ./...
```

## License

[MIT](LICENSE)
