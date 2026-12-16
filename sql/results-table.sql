-- One-time setup for the results table (one row per run), e.g. for Grafana.
-- Run on the TEST instance, in the existing database chosen for results
-- (the same name goes in RESULTS_DB). Never in a RestoreTest_ database.

-- 1. Schema and table (safe to re-run)
IF SCHEMA_ID(N'restoretest') IS NULL
    EXEC (N'CREATE SCHEMA restoretest');
GO
IF OBJECT_ID(N'restoretest.runs', N'U') IS NULL
CREATE TABLE restoretest.runs (
    run_id            bigint IDENTITY(1,1) NOT NULL CONSTRAINT pk_restoretest_runs PRIMARY KEY,
    run_started_utc   datetime2(0)   NOT NULL,
    run_finished_utc  datetime2(0)   NOT NULL,
    mode              varchar(10)    NOT NULL,   -- pitr | ltr
    status            varchar(10)    NOT NULL,   -- PASSED | FAILED
    failed_stage      varchar(50)    NULL,
    error_message     nvarchar(max)  NULL,
    source_instance   nvarchar(128)  NOT NULL,
    source_database   nvarchar(128)  NOT NULL,
    target_instance   nvarchar(128)  NOT NULL,
    restore_point_utc datetime2(0)   NULL,       -- backup point verified (PITR point or LTR backup time)
    ltr_backup_id     nvarchar(1000) NULL,
    restore_seconds   int            NOT NULL,
    checkdb_seconds   int            NOT NULL,
    host              nvarchar(128)  NULL,
    run_by            nvarchar(256)  NULL,
    report_json       nvarchar(max)  NULL,       -- the full report, as written to report.json
    INDEX ix_restoretest_runs_mode_finished (mode, run_finished_utc DESC)
);
GO

-- 2. Read-only access for Grafana: this schema only.
--    First, in the master database:
--      CREATE LOGIN grafana_restoretest WITH PASSWORD = '<strong password>';
--    Then here, in the results database:
IF DATABASE_PRINCIPAL_ID(N'grafana_restoretest') IS NULL
    CREATE USER grafana_restoretest FOR LOGIN grafana_restoretest;
GRANT SELECT ON SCHEMA::restoretest TO grafana_restoretest;
GO

-- 3. Writer: the tool's identity. The managed identity is sysadmin on the
--    test instance, so it needs nothing more. For manual runs with a SQL login
--    that is not sysadmin:
--      GRANT INSERT ON SCHEMA::restoretest TO [<sql login user>];
