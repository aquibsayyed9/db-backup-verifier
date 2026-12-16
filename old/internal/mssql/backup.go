package mssql

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"

	"db-backup-verifier/internal/config"
)

type BackupFileInfo struct {
	LogicalName  string
	PhysicalName string
	Type         string // 'D' for Data, 'L' for Log
}

type BackupResult struct {
	BackupURL string
	Duration  time.Duration
	Size      int64
}

type Verifier struct {
	cfg    *config.Config
	db     *sql.DB
	pinger Pinger
}

type Pinger interface {
	PingContext(ctx context.Context) error
}

func NewVerifier(cfg *config.Config) *Verifier {
	return &Verifier{cfg: cfg}
}

func NewVerifierWithDB(cfg *config.Config, db *sql.DB) *Verifier {
	return &Verifier{cfg: cfg, db: db}
}

func (v *Verifier) Connect(ctx context.Context) error {
	sqldb, err := sql.Open("sqlserver", v.cfg.ConnectionString())
	if err != nil {
		return fmt.Errorf("opening connection: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := sqldb.PingContext(pingCtx); err != nil {
		sqldb.Close()
		return fmt.Errorf("pinging mssql: %w", err)
	}

	v.db = sqldb
	v.pinger = sqldb
	return nil
}

func (v *Verifier) Close() error {
	if v.db != nil {
		return v.db.Close()
	}
	return nil
}

func (v *Verifier) Ping(ctx context.Context) error {
	if v.pinger == nil {
		return fmt.Errorf("not connected")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return v.pinger.PingContext(pingCtx)
}

func (v *Verifier) Backup(ctx context.Context) (*BackupResult, error) {
	if v.db == nil {
		return nil, fmt.Errorf("not connected")
	}

	start := time.Now()
	dbName := v.cfg.SampleDBName
	backupURL := v.buildBackupURL()

	query := fmt.Sprintf(`BACKUP DATABASE [%s] TO URL = @p1 WITH COMPRESSION, STATS = 10`, dbName)

	_, err := v.db.ExecContext(ctx, query, backupURL)
	if err != nil {
		if sqlErr, ok := err.(mssqldb.Error); ok {
			return nil, fmt.Errorf("SQL ERROR - Number: %d, Class: %d, State: %d, Message: %s",
				sqlErr.Number, sqlErr.Class, sqlErr.State, sqlErr.Message)
		}
		return nil, fmt.Errorf("backup failed: %w", err)
	}

	return &BackupResult{
		BackupURL: backupURL,
		Duration:  time.Since(start),
	}, nil
}

func (v *Verifier) VerifyOnly(ctx context.Context, backupURL string) error {
	if v.db == nil {
		return fmt.Errorf("not connected")
	}

	query := `RESTORE VERIFYONLY FROM URL = @p1 WITH CREDENTIAL = @p2`
	_, err := v.db.ExecContext(ctx, query, backupURL, v.credentialURL())
	if err != nil {
		if sqlErr, ok := err.(mssqldb.Error); ok {
			return fmt.Errorf("SQL ERROR - Number: %d, Class: %d, State: %d, Message: %s",
				sqlErr.Number, sqlErr.Class, sqlErr.State, sqlErr.Message)
		}
		return fmt.Errorf("verify failed: %w", err)
	}
	return nil
}

func (v *Verifier) GetFileList(ctx context.Context, fileURL string) ([]BackupFileInfo, error) {
	if v.db == nil {
		return nil, fmt.Errorf("not connected")
	}

	cleanURL := strings.ReplaceAll(fileURL, "'", "''")
	query := fmt.Sprintf("RESTORE FILELISTONLY FROM URL = N'%s'", cleanURL)

	rows, err := v.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("RESTORE FILELISTONLY failed: %w", err)
	}
	defer rows.Close()

	var files []BackupFileInfo
	for rows.Next() {
		var f BackupFileInfo
		var dummy any

		cols, _ := rows.Columns()
		dest := make([]any, len(cols))
		for i := range dest {
			dest[i] = &dummy
		}
		dest[0] = &f.LogicalName
		dest[1] = &f.PhysicalName
		dest[2] = &f.Type

		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scanning filelist row: %w", err)
		}
		files = append(files, f)
	}
	return files, nil
}

func (v *Verifier) RestoreAndCheck(ctx context.Context, testDBName string, fileURL string) error {
	if v.db == nil {
		return fmt.Errorf("not connected")
	}

	defer v.cleanupDB(ctx, testDBName)

	files, err := v.GetFileList(ctx, fileURL)
	if err != nil {
		return fmt.Errorf("retrieving backup headers: %w", err)
	}

	var moveClauses []string
	for _, f := range files {
		var ext string
		if f.Type == "L" {
			ext = ".ldf"
		} else {
			ext = ".mdf"
		}
		cleanDBName := strings.ReplaceAll(testDBName, "]", "]]")
		targetPath := fmt.Sprintf("/var/opt/mssql/data/%s_%s%s", cleanDBName, f.LogicalName, ext)
		moveClauses = append(moveClauses, fmt.Sprintf("MOVE N'%s' TO N'%s'", strings.ReplaceAll(f.LogicalName, "'", "''"), targetPath))
	}

	cleanURL := strings.ReplaceAll(fileURL, "'", "''")
	cleanDBName := strings.ReplaceAll(testDBName, "]", "]]")
	restoreQuery := fmt.Sprintf(
		"RESTORE DATABASE [%s] FROM URL = N'%s' WITH %s, REPLACE, RECOVERY, STATS = 10;",
		cleanDBName,
		cleanURL,
		strings.Join(moveClauses, ", "),
	)
	if _, err = v.db.ExecContext(ctx, restoreQuery); err != nil {
		return fmt.Errorf("RESTORE DATABASE failed: %w", err)
	}

	checkdbQuery := fmt.Sprintf(`DBCC CHECKDB ('%s') WITH NO_INFOMSGS, ALL_ERRORMSGS;`, cleanDBName)
	_, err = v.db.ExecContext(ctx, checkdbQuery)
	if err != nil {
		return fmt.Errorf("DBCC CHECKDB failed: %w", err)
	}

	rowCountQuery := fmt.Sprintf(
		"SELECT COALESCE(SUM(p.rows), 0) FROM [%s].sys.tables t "+
			"JOIN [%s].sys.partitions p ON t.object_id = p.object_id AND p.index_id IN (0,1) "+
			"WHERE t.is_ms_shipped = 0;",
		cleanDBName, cleanDBName,
	)

	var totalRows int64
	if err = v.db.QueryRowContext(ctx, rowCountQuery).Scan(&totalRows); err != nil {
		return fmt.Errorf("table row validation failed: %w", err)
	}

	if totalRows == 0 {
		return fmt.Errorf("validation warning: database restored successfully but contains 0 user rows")
	}

	return nil
}

func (v *Verifier) cleanupDB(ctx context.Context, dbName string) {
	if v.db == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cleanDBName := strings.ReplaceAll(dbName, "]", "]]")
	dropQuery := fmt.Sprintf(
		"IF DB_ID('%s') IS NOT NULL BEGIN ALTER DATABASE [%s] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [%s]; END",
		cleanDBName, cleanDBName, cleanDBName,
	)
	_, _ = v.db.ExecContext(cleanupCtx, dropQuery)
}

func (v *Verifier) buildBackupURL() string {
	dbName := v.cfg.SampleDBName
	datePart := time.Now().Format("20060102")
	timePart := time.Now().Format("1504")
	filename := fmt.Sprintf("%s_%s_%s.bak", strings.ToLower(dbName), datePart, timePart)
	return fmt.Sprintf("%s/%s?%s", v.cfg.BlobBaseURL, filename, v.cfg.BlobSASToken)
}

func (v *Verifier) credentialURL() string {
	return fmt.Sprintf("%s?%s", v.cfg.BlobBaseURL, v.cfg.BlobSASToken)
}
