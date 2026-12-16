# Results table and Grafana

Set `RESULTS_DB` and every run adds one row to `restoretest.runs` on the test instance. Grafana's built-in **Microsoft SQL Server** data source can then show the latest status of each backup type, the history and trends, and alert when tests stop passing.

## Setup

1. Run [`sql/results-table.sql`](../sql/results-table.sql) on the test instance, in an existing database (not a `RestoreTest_` one). It creates the table and a read-only `grafana_restoretest` user limited to that schema.
2. Set `RESULTS_DB=<that database>` for the tool.
3. In Grafana, add a Microsoft SQL Server data source for the test instance, that database and the `grafana_restoretest` login.

Grafana needs a network path to the test instance. The login can only read `restoretest`, but that instance temporarily holds production copies, so approve the path accordingly.

## Panels

**Status per backup type** (Table panel; map `Healthy` to green and `Unhealthy` to red):

```sql
SELECT m.mode,
       CASE WHEN r.status = 'PASSED'
             AND r.run_finished_utc >= DATEADD(day, -m.max_age_days, SYSUTCDATETIME())
            THEN 'Healthy' ELSE 'Unhealthy' END AS health,
       r.restore_point_utc AS backup_point_verified,
       r.run_finished_utc  AS tested_at,
       r.restore_seconds, r.checkdb_seconds
FROM (VALUES ('pitr', 8), ('ltr', 35)) m(mode, max_age_days)
OUTER APPLY (SELECT TOP 1 * FROM restoretest.runs x
             WHERE x.mode = m.mode ORDER BY x.run_finished_utc DESC) r;
```

`max_age_days` is your schedule plus a margin: 8 for weekly, 35 for monthly.

**History** (Table panel):

```sql
SELECT TOP 50 run_finished_utc, mode, status, restore_point_utc,
       restore_seconds, checkdb_seconds, failed_stage, error_message
FROM restoretest.runs ORDER BY run_finished_utc DESC;
```

**Duration trend** (Time series):

```sql
SELECT run_finished_utc AS time, mode AS metric, restore_seconds AS value
FROM restoretest.runs WHERE $__timeFilter(run_finished_utc) ORDER BY 1;
```

## Alert: no recent passing test

Fires when a backup type has no passing run within its window. That covers failed tests, and also tests that never ran (machine off, schedule disabled):

```sql
SELECT COUNT(*) AS unhealthy
FROM (VALUES ('pitr', 8), ('ltr', 35)) m(mode, max_age_days)
WHERE NOT EXISTS (SELECT 1 FROM restoretest.runs x
                  WHERE x.mode = m.mode AND x.status = 'PASSED'
                    AND x.run_finished_utc >= DATEADD(day, -m.max_age_days, SYSUTCDATETIME()));
```

Alert condition: `unhealthy > 0`.
