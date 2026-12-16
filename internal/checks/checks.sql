-- Generic data checks, run against the RESTORED copy only (never prod).
-- Works for any database: what to check comes from CHECK_* settings, not
-- from table names written in this file. Any THROW fails the run.
-- Output stays aggregate (counts, timestamps): no customer rows are returned.
--
-- Settings (environment variables for the tool; unset = skipped or default):
--   CHECK_ROWCOUNT_TABLES    comma list of tables to record row counts for,
--                            e.g. "Orders,dbo.Users". Unset = the largest tables.
--   CHECK_ROWCOUNT_TOP       how many largest tables when the list is unset (default 15)
--   CHECK_NONEMPTY_TABLES    comma list of tables that must have at least one row
--   CHECK_FRESHNESS_TABLE    table whose newest timestamp is compared with the restore point
--   CHECK_FRESHNESS_COLUMN   its date/time column
--   CHECK_TZ_OFFSET_MINUTES  0 if that column holds UTC, 240 for UTC+4 (default 0)
-- Filled in by the tool itself:
--   $(RestorePoint) restore point in UTC, $(MaxLagMinutes) allowed gap, $(CheckLag) 1 = PITR run
--
-- Every listed table must exist in the restored copy, otherwise the run fails.
-- Manual run in SSMS: turn on SQLCMD Mode and add a :setvar line for each
-- variable above (an empty value, e.g.  :setvar CHECK_NONEMPTY_TABLES ""  skips it).
-- Runs as one batch: do not add GO separators.
SET NOCOUNT ON;

DECLARE @restore_point   datetime2(0)  = CONVERT(datetime2(0), REPLACE(N'$(RestorePoint)', N'Z', N''), 126);
DECLARE @check_lag       int           = ISNULL(TRY_CONVERT(int, N'$(CheckLag)'), 0);
DECLARE @max_lag         int           = ISNULL(TRY_CONVERT(int, N'$(MaxLagMinutes)'), 60);
DECLARE @rowcount_tables nvarchar(max) = LTRIM(RTRIM(N'$(CHECK_ROWCOUNT_TABLES)'));
DECLARE @rowcount_top    int           = ISNULL(TRY_CONVERT(int, NULLIF(N'$(CHECK_ROWCOUNT_TOP)', N'')), 15);
DECLARE @nonempty_tables nvarchar(max) = LTRIM(RTRIM(N'$(CHECK_NONEMPTY_TABLES)'));
DECLARE @fresh_table     nvarchar(512) = LTRIM(RTRIM(N'$(CHECK_FRESHNESS_TABLE)'));
DECLARE @fresh_column    nvarchar(256) = LTRIM(RTRIM(N'$(CHECK_FRESHNESS_COLUMN)'));
DECLARE @tz_offset       int           = ISNULL(TRY_CONVERT(int, NULLIF(N'$(CHECK_TZ_OFFSET_MINUTES)', N'')), 0);

DECLARE @sql nvarchar(max), @msg nvarchar(2048), @t nvarchar(512), @has int, @checked int = 0;

-- 0. Every table named in the settings must exist in the restored copy
DECLARE @missing nvarchar(max) = (
    SELECT STRING_AGG(name, N', ')
    FROM (SELECT DISTINCT LTRIM(RTRIM(value)) AS name
          FROM STRING_SPLIT(@rowcount_tables + N',' + @nonempty_tables + N',' + @fresh_table, N',')) n
    WHERE name <> N'' AND OBJECT_ID(name, N'U') IS NULL);
IF @missing IS NOT NULL
BEGIN
    SET @msg = N'Tables not found in restored copy: ' + @missing;
    THROW 50005, @msg, 1;
END;

-- 1. Row counts (from metadata, recorded as evidence)
WITH t AS (
    SELECT s.name AS schema_name, o.name AS table_name, SUM(p.rows) AS row_count
    FROM sys.tables o
    JOIN sys.schemas s    ON s.schema_id = o.schema_id
    JOIN sys.partitions p ON p.object_id = o.object_id AND p.index_id IN (0, 1)
    WHERE o.is_ms_shipped = 0
    GROUP BY s.name, o.name
)
SELECT TOP (CASE WHEN @rowcount_tables = N'' THEN @rowcount_top ELSE 100000 END)
       'row_counts' AS check_name, t.schema_name + N'.' + t.table_name AS table_name, t.row_count
FROM t
WHERE @rowcount_tables = N''
   OR EXISTS (SELECT 1 FROM STRING_SPLIT(@rowcount_tables, N',') v
              WHERE LTRIM(RTRIM(v.value)) IN (t.table_name, t.schema_name + N'.' + t.table_name))
ORDER BY t.row_count DESC;

-- 2. Tables that must not be empty
DECLARE nonempty CURSOR LOCAL FAST_FORWARD FOR
    SELECT LTRIM(RTRIM(value)) FROM STRING_SPLIT(@nonempty_tables, N',') WHERE LTRIM(RTRIM(value)) <> N'';
OPEN nonempty;
FETCH NEXT FROM nonempty INTO @t;
WHILE @@FETCH_STATUS = 0
BEGIN
    SET @sql = N'SELECT @has = CASE WHEN EXISTS (SELECT 1 FROM '
             + QUOTENAME(ISNULL(PARSENAME(@t, 2), N'dbo')) + N'.' + QUOTENAME(PARSENAME(@t, 1))
             + N') THEN 1 ELSE 0 END;';
    EXEC sys.sp_executesql @sql, N'@has int OUTPUT', @has = @has OUTPUT;
    IF @has = 0
    BEGIN
        SET @msg = N'Table is empty in restored copy: ' + @t;
        THROW 50001, @msg, 1;
    END;
    SET @checked += 1;
    FETCH NEXT FROM nonempty INTO @t;
END;
CLOSE nonempty;
DEALLOCATE nonempty;

IF @nonempty_tables = N''
    SELECT 'non_empty' AS check_name, N'skipped: CHECK_NONEMPTY_TABLES not set' AS result;
ELSE
    SELECT 'non_empty' AS check_name, @checked AS tables_checked, N'all populated' AS result;

-- 3. Freshness: newest timestamp vs the restore point (enforced on PITR runs only;
--    LTR backups are old by design)
IF @fresh_table <> N'' AND @fresh_column <> N''
BEGIN
    DECLARE @newest datetime2(0);
    SET @sql = N'SELECT @newest = DATEADD(MINUTE, -@tz, CONVERT(datetime2(0), MAX(' + QUOTENAME(@fresh_column) + N'))) FROM '
             + QUOTENAME(ISNULL(PARSENAME(@fresh_table, 2), N'dbo')) + N'.' + QUOTENAME(PARSENAME(@fresh_table, 1)) + N';';
    EXEC sys.sp_executesql @sql, N'@newest datetime2(0) OUTPUT, @tz int', @newest = @newest OUTPUT, @tz = @tz_offset;

    DECLARE @lag_min int = DATEDIFF(MINUTE, @newest, @restore_point);
    SELECT 'freshness' AS check_name,
           @fresh_table + N'.' + @fresh_column AS source_column,
           @restore_point AS restore_point_utc,
           @newest        AS newest_row_utc,
           @lag_min       AS lag_minutes;

    IF @check_lag = 1
    BEGIN
        IF @newest IS NULL
            THROW 50002, 'Freshness column has no values in restored copy', 1;
        IF @lag_min < -5
            THROW 50003, 'Newest row is AFTER the restore point: the column is probably not UTC, set CHECK_TZ_OFFSET_MINUTES (240 for UTC+4)', 1;
        IF @lag_min > @max_lag
        BEGIN
            SET @msg = N'Newest row is ' + CAST(@lag_min AS nvarchar(20)) + N' minutes before the restore point (limit '
                     + CAST(@max_lag AS nvarchar(20)) + N')';
            THROW 50004, @msg, 1;
        END;
    END;
END
ELSE
    SELECT 'freshness' AS check_name, N'skipped: CHECK_FRESHNESS_TABLE / CHECK_FRESHNESS_COLUMN not set' AS result;

SELECT 'data_checks' AS check_name, 'OK' AS result;
