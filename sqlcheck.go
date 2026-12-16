package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	mssql "github.com/microsoft/go-mssqldb"

	"github.com/aquibsayyed9/db-backup-verifier/internal/checks"
)

const sqlScope = "https://database.windows.net/.default"

// openDB connects to a database on the target instance.
func (r *runner) openDB(dbName string) (*sql.DB, error) {
	q := url.Values{}
	q.Set("database", dbName)
	q.Set("encrypt", "true")
	// "dial timeout" limits connecting only. ("connection timeout" in this
	// driver limits every read and would cut off a long CHECKDB.)
	q.Set("dial timeout", "60")
	u := &url.URL{Scheme: "sqlserver", Host: r.cfg.DstFQDN, RawQuery: q.Encode()}

	if r.cfg.SQLUser != "" {
		u.User = url.UserPassword(r.cfg.SQLUser, r.cfg.SQLPassword)
		conn, err := mssql.NewConnector(u.String())
		if err != nil {
			return nil, fmt.Errorf("sql connector: %w", err)
		}
		return sql.OpenDB(conn), nil
	}
	if r.cred == nil {
		return nil, errors.New("no Azure credential to sign in to SQL with")
	}
	conn, err := mssql.NewAccessTokenConnector(u.String(), func() (string, error) {
		tk, err := r.cred.GetToken(context.Background(), policy.TokenRequestOptions{Scopes: []string{sqlScope}})
		return tk.Token, err
	})
	if err != nil {
		return nil, fmt.Errorf("sql connector: %w", err)
	}
	return sql.OpenDB(conn), nil
}

// logLoginHint explains how to fix a refused Microsoft Entra sign-in: the
// identity usually has no login on the test instance yet. The statement uses
// the identity's object ID, read from its token, so it works for a user, a
// service principal or a managed identity alike.
func (r *runner) logLoginHint(ctx context.Context, err error) {
	var sqlErr mssql.Error
	if r.cfg.SQLUser != "" || !errors.As(err, &sqlErr) || sqlErr.Number != 18456 { // 18456: login failed
		return
	}
	tk, terr := r.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{sqlScope}})
	if terr != nil {
		return
	}
	objectID := tokenObjectID(tk.Token)
	if objectID == "" {
		return
	}
	log.Printf("[preflight] the test instance refused this identity (object ID %s). If it has no login yet, "+
		"run this in master as the instance's Microsoft Entra admin:\n"+
		"    CREATE LOGIN [db-backup-verifier] FROM EXTERNAL PROVIDER WITH OBJECT_ID = '%s';\n"+
		"    ALTER SERVER ROLE sysadmin ADD MEMBER [db-backup-verifier];",
		objectID, objectID)
}

// tokenObjectID reads the oid claim from a Microsoft Entra access token. The
// token is not verified: this is only used to print a hint.
func tokenObjectID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		OID string `json:"oid"`
	}
	_ = json.Unmarshal(payload, &claims)
	return claims.OID
}

var checkdbLogRe = regexp.MustCompile(`found (\d+) errors`)

// runCheckDB runs DBCC CHECKDB and watches it from a second connection.
// CHECKDB sends nothing until it finishes, and a firewall or VPN can drop such
// an idle connection, leaving the client waiting forever. So progress is logged
// every minute, and if the CHECKDB request disappears from the server while
// the client still waits, the result is read from the SQL Server error log
// instead. A hard timeout covers everything else.
func (r *runner) runCheckDB(ctx context.Context, db *sql.DB) error {
	start := time.Now().UTC()
	cctx, cancel := context.WithTimeout(ctx, r.cfg.CheckDBTimeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(cctx, "DBCC CHECKDB WITH NO_INFOMSGS, ALL_ERRORMSGS;")
		done <- err
	}()

	mon, err := r.openDB("master")
	if err != nil {
		return err
	}
	defer mon.Close()

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var goneSince time.Time
	for {
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("DBCC CHECKDB: %w", err)
			}
			return nil
		case <-cctx.Done():
			return fmt.Errorf("DBCC CHECKDB did not finish within %s", r.cfg.CheckDBTimeout)
		case <-ticker.C:
		}

		var pct float64
		err := mon.QueryRowContext(cctx,
			`SELECT TOP 1 percent_complete FROM sys.dm_exec_requests
			 WHERE command LIKE 'DBCC%' AND database_id = DB_ID(@p1)`, r.testDB).Scan(&pct)
		switch {
		case err == nil:
			goneSince = time.Time{}
			log.Printf("[checkdb] running: %.0f%% after %s", pct, time.Since(start).Round(time.Second))
			continue
		case !errors.Is(err, sql.ErrNoRows):
			log.Printf("[checkdb] WARNING: progress query failed: %v", err)
			continue
		}

		found, ok, lerr := r.checkDBResultFromLog(cctx, mon, start)
		if lerr != nil {
			log.Printf("[checkdb] WARNING: reading the error log: %v", lerr)
		}
		if ok {
			log.Print("[checkdb] finished on the server; result read from the error log (client connection was lost)")
			if found > 0 {
				return fmt.Errorf("DBCC CHECKDB found %d errors (from the error log)", found)
			}
			return nil
		}
		if goneSince.IsZero() {
			goneSince = time.Now()
		} else if time.Since(goneSince) > 5*time.Minute {
			return errors.New("DBCC CHECKDB is no longer running and no result was found in the error log")
		}
	}
}

// checkDBResultFromLog finds the line SQL Server writes after every CHECKDB:
// "DBCC CHECKDB (db) ... found 0 errors and repaired 0 errors".
func (r *runner) checkDBResultFromLog(ctx context.Context, mon *sql.DB, since time.Time) (int, bool, error) {
	rows, err := mon.QueryContext(ctx,
		`EXEC master.sys.xp_readerrorlog 0, 1, N'DBCC CHECKDB', @p1, @p2, NULL, N'desc'`,
		r.testDB, since.Add(-time.Minute).Format("2006-01-02 15:04:05"))
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var logDate time.Time
		var proc, text string
		if err := rows.Scan(&logDate, &proc, &text); err != nil {
			return 0, false, err
		}
		if m := checkdbLogRe.FindStringSubmatch(text); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, true, nil
		}
	}
	return 0, false, rows.Err()
}

// runChecks runs the data checks script as one batch and keeps every result
// set for the report. A THROW in the script fails the run.
func (r *runner) runChecks(ctx context.Context, db *sql.DB) ([]any, error) {
	raw := checks.DefaultScript
	source := "built-in checks"
	if r.cfg.ChecksFile != "" {
		b, err := os.ReadFile(r.cfg.ChecksFile)
		if err != nil {
			return nil, err
		}
		raw, source = string(b), r.cfg.ChecksFile
	}
	checkLag := "0"
	if r.cfg.Mode == "pitr" {
		checkLag = "1" // LTR backups are old by design: freshness is enforced on PITR runs only
	}
	script, applied := checks.Render(raw, map[string]string{
		"RestorePoint":  r.rep.RestorePoint,
		"MaxLagMinutes": strconv.Itoa(r.cfg.MaxDataLagMinutes),
		"CheckLag":      checkLag,
	}, os.Environ())
	log.Printf("[checks] running %s", source)
	for _, a := range applied {
		log.Printf("[checks] %s", a)
	}

	qctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	rows, err := db.QueryContext(qctx, script)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []any
	for {
		cols, err := rows.Columns()
		if err != nil {
			return out, err
		}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return out, err
			}
			row := map[string]any{}
			for i, c := range cols {
				if b, ok := vals[i].([]byte); ok {
					vals[i] = string(b)
				}
				row[c] = vals[i]
			}
			log.Printf("[checks] %v", row)
			out = append(out, row)
		}
		if !rows.NextResultSet() {
			break
		}
	}
	return out, rows.Err()
}

// recordResult adds one row per run to the results table (see sql/results-table.sql).
func (r *runner) recordResult(ctx context.Context) error {
	schema, table, _ := strings.Cut(r.cfg.ResultsTable, ".") // format validated in config
	db, err := r.openDB(r.cfg.ResultsDB)
	if err != nil {
		return err
	}
	defer db.Close()

	reportJSON, _ := json.Marshal(r.rep)
	nullIfEmpty := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	stage := ""
	if r.rep.FailedStage != nil {
		stage = *r.rep.FailedStage
	}
	var restorePoint any
	if t, err := time.Parse(time.RFC3339, r.rep.RestorePoint); err == nil {
		restorePoint = t.UTC()
	}
	started, _ := time.Parse(time.RFC3339, r.rep.StartedAt)
	finished, _ := time.Parse(time.RFC3339, r.rep.FinishedAt)
	runBy := "unknown"
	for _, k := range []string{"AZURE_CLIENT_ID", "USERNAME", "USER"} {
		if v := os.Getenv(k); v != "" {
			runBy = strings.ToLower(k) + ":" + v
			break
		}
	}

	q := fmt.Sprintf(`INSERT INTO [%s].[%s]
		(run_started_utc, run_finished_utc, mode, status, failed_stage, error_message,
		 source_instance, source_database, target_instance, restore_point_utc, ltr_backup_id,
		 restore_seconds, checkdb_seconds, host, run_by, report_json)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10, @p11, @p12, @p13, @p14, @p15, @p16)`, schema, table)
	ictx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err = db.ExecContext(ictx, q,
		started.UTC(), finished.UTC(), r.rep.Mode, r.rep.Status, nullIfEmpty(stage), nullIfEmpty(r.rep.Error),
		r.cfg.SrcMI, r.cfg.SrcDB, r.cfg.DstMI, restorePoint, nullIfEmpty(r.rep.LTRBackupID),
		r.rep.RestoreSeconds, r.rep.CheckDBSeconds, r.rep.Host, runBy, string(reportJSON))
	return err
}
