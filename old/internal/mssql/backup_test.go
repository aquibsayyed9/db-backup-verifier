package mssql

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	mssqldb "github.com/microsoft/go-mssqldb"

	"db-backup-verifier/internal/config"
)

func newTestConfig() *config.Config {
	return &config.Config{
		MSSQLHost:         "localhost",
		MSSQLPort:         1433,
		MSSQLUser:         "sa",
		MSSQLPassword:     "pass",
		MSSQLDatabase:     "master",
		BlobBaseURL:       "https://account.blob.core.windows.net/container",
		BlobSASToken:      "sv=2022&sig=abc",
		SampleDBName:      "SampleDB",
		RestoreTestDBName: "SampleDB_RestoreTest",
	}
}

// newTestVerifier returns a Verifier backed by sqlmock with exact-query matching,
// so expectations read as the real SQL with no regex escaping.
func newTestVerifier(t *testing.T) (*Verifier, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(
		sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual),
		sqlmock.MonitorPingsOption(true),
	)
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewVerifierWithDB(newTestConfig(), db), mock
}

// wantErr fails the test unless err is non-nil and contains substring.
func wantErr(t *testing.T, err error, substring string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substring)
	}
	if !strings.Contains(err.Error(), substring) {
		t.Fatalf("expected error containing %q, got %q", substring, err)
	}
}

func notConnected() *Verifier {
	return NewVerifier(newTestConfig())
}

func TestNewVerifier(t *testing.T) {
	v := notConnected()
	if v.db != nil {
		t.Error("expected nil db")
	}
	wantErr(t, v.Ping(context.Background()), "not connected")
}

func TestNewVerifierWithDB(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := NewVerifierWithDB(newTestConfig(), db)
	if v.db != db {
		t.Error("db not set")
	}
}

func TestClose(t *testing.T) {
	t.Run("nil db is a no-op", func(t *testing.T) {
		if err := notConnected().Close(); err != nil {
			t.Errorf("expected nil error, got %v", err)
		}
	})

	t.Run("closes the underlying db", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		v := NewVerifierWithDB(newTestConfig(), db)
		mock.ExpectClose()
		if err := v.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
}

func TestPing(t *testing.T) {
	t.Run("not connected", func(t *testing.T) {
		wantErr(t, notConnected().Ping(context.Background()), "not connected")
	})

	newPingVerifier := func(t *testing.T) (*Verifier, sqlmock.Sqlmock) {
		t.Helper()
		db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		v := NewVerifierWithDB(newTestConfig(), db)
		v.pinger = db
		return v, mock
	}

	t.Run("success", func(t *testing.T) {
		v, mock := newPingVerifier(t)
		mock.ExpectPing()
		if err := v.Ping(context.Background()); err != nil {
			t.Errorf("ping: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		v, mock := newPingVerifier(t)
		mock.ExpectPing().WillReturnError(errors.New("down"))
		if err := v.Ping(context.Background()); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestBackup(t *testing.T) {
	t.Run("not connected", func(t *testing.T) {
		_, err := notConnected().Backup(context.Background())
		wantErr(t, err, "not connected")
	})

	t.Run("success", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		url := v.buildBackupURL()
		mock.ExpectExec("BACKUP DATABASE [SampleDB] TO URL = @p1 WITH COMPRESSION, STATS = 10").
			WithArgs(url).
			WillReturnResult(sqlmock.NewResult(0, 0))

		res, err := v.Backup(context.Background())
		if err != nil {
			t.Fatalf("backup: %v", err)
		}
		if res.BackupURL != url {
			t.Errorf("url: got %q want %q", res.BackupURL, url)
		}
		if res.Duration <= 0 {
			t.Error("expected positive duration")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("mssql error is formatted", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectExec("BACKUP DATABASE [SampleDB] TO URL = @p1 WITH COMPRESSION, STATS = 10").
			WillReturnError(mssqldb.Error{Number: 3013, Class: 16, State: 1, Message: "aborted"})
		_, err := v.Backup(context.Background())
		wantErr(t, err, "SQL ERROR - Number: 3013, Class: 16, State: 1, Message: aborted")
	})

	t.Run("generic error", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectExec("BACKUP DATABASE [SampleDB] TO URL = @p1 WITH COMPRESSION, STATS = 10").
			WillReturnError(errors.New("boom"))
		_, err := v.Backup(context.Background())
		wantErr(t, err, "backup failed")
	})
}

func TestVerifyOnly(t *testing.T) {
	t.Run("not connected", func(t *testing.T) {
		err := notConnected().VerifyOnly(context.Background(), "http://x/b.bak")
		wantErr(t, err, "not connected")
	})

	t.Run("success passes url and credential", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		backupURL := "https://account.blob.core.windows.net/container/db.bak?tok"
		mock.ExpectExec("RESTORE VERIFYONLY FROM URL = @p1 WITH CREDENTIAL = @p2").
			WithArgs(backupURL, v.credentialURL()).
			WillReturnResult(sqlmock.NewResult(0, 0))

		if err := v.VerifyOnly(context.Background(), backupURL); err != nil {
			t.Fatalf("verifyonly: %v", err)
		}
		want := "https://account.blob.core.windows.net/container?sv=2022&sig=abc"
		if got := v.credentialURL(); got != want {
			t.Errorf("credentialURL: got %q want %q", got, want)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("mssql error is formatted", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectExec("RESTORE VERIFYONLY FROM URL = @p1 WITH CREDENTIAL = @p2").
			WillReturnError(mssqldb.Error{Number: 3241, Class: 16, State: 1, Message: "verifyfail"})
		wantErr(t, v.VerifyOnly(context.Background(), "http://x"), "SQL ERROR - Number: 3241")
	})

	t.Run("generic error", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectExec("RESTORE VERIFYONLY FROM URL = @p1 WITH CREDENTIAL = @p2").
			WillReturnError(errors.New("boom"))
		wantErr(t, v.VerifyOnly(context.Background(), "http://x"), "verify failed")
	})
}

func TestGetFileList(t *testing.T) {
	t.Run("not connected", func(t *testing.T) {
		_, err := notConnected().GetFileList(context.Background(), "http://x")
		wantErr(t, err, "not connected")
	})

	t.Run("success", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		fileURL := "http://x/a.bak"
		mock.ExpectQuery("RESTORE FILELISTONLY FROM URL = N'http://x/a.bak'").
			WillReturnRows(sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}).
				AddRow("DataFile", "/var/data/DataFile.mdf", "D").
				AddRow("LogFile", "/var/data/LogFile.ldf", "L"))

		files, err := v.GetFileList(context.Background(), fileURL)
		if err != nil {
			t.Fatalf("getfilelist: %v", err)
		}
		if len(files) != 2 {
			t.Fatalf("expected 2 files, got %d", len(files))
		}
		if files[0].LogicalName != "DataFile" || files[0].Type != "D" {
			t.Errorf("files[0]: %+v", files[0])
		}
		if files[1].Type != "L" {
			t.Errorf("files[1]: %+v", files[1])
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("escapes single quotes in url", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery("RESTORE FILELISTONLY FROM URL = N'http://x/a''quoted.bak'").
			WillReturnRows(sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}))
		_, err := v.GetFileList(context.Background(), "http://x/a'quoted.bak")
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("sql error", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery("RESTORE FILELISTONLY FROM URL = N'http://x/a.bak'").
			WillReturnError(errors.New("boom"))
		_, err := v.GetFileList(context.Background(), "http://x/a.bak")
		wantErr(t, err, "RESTORE FILELISTONLY failed")
	})

	t.Run("scan error on null row", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		// NULL values cannot scan into *string, producing a scan error.
		mock.ExpectQuery("RESTORE FILELISTONLY FROM URL = N'http://x/a.bak'").
			WillReturnRows(sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}).
				AddRow(nil, nil, nil))
		_, err := v.GetFileList(context.Background(), "http://x/a.bak")
		wantErr(t, err, "scanning filelist row")
	})
}

func TestRestoreAndCheck(t *testing.T) {
	const fileURL = "http://x/a.bak"
	const filelistQuery = "RESTORE FILELISTONLY FROM URL = N'http://x/a.bak'"

	// newRestoreContext wires up the full happy-path SQL sequence for the given
	// server-side file list, returning total rows recorded by the row-count query.
	newRestoreContext := func(t *testing.T, dbName string, files [][]string, totalRows int64) (*Verifier, sqlmock.Sqlmock) {
		t.Helper()
		v, mock := newTestVerifier(t)
		rows := sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"})
		for _, f := range files {
			rows.AddRow(f[0], f[1], f[2])
		}
		mock.ExpectQuery(filelistQuery).WillReturnRows(rows)

		var moves []string
		for _, f := range files {
			ext := ".mdf"
			if f[2] == "L" {
				ext = ".ldf"
			}
			moves = append(moves, "MOVE N'"+f[0]+"' TO N'/var/opt/mssql/data/"+dbName+"_"+f[0]+ext+"'")
		}
		restore := "RESTORE DATABASE [" + dbName + "] FROM URL = N'" + fileURL + "' WITH " +
			strings.Join(moves, ", ") + ", REPLACE, RECOVERY, STATS = 10;"
		mock.ExpectExec(restore).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec("DBCC CHECKDB ('" + dbName + "') WITH NO_INFOMSGS, ALL_ERRORMSGS;").
			WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectQuery("SELECT COALESCE(SUM(p.rows), 0) FROM [" + dbName + "].sys.tables t " +
			"JOIN [" + dbName + "].sys.partitions p ON t.object_id = p.object_id AND p.index_id IN (0,1) " +
			"WHERE t.is_ms_shipped = 0;").
			WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(totalRows))

		mock.ExpectExec(cleanupQuery(dbName)).WillReturnResult(sqlmock.NewResult(0, 0))
		return v, mock
	}

	t.Run("not connected", func(t *testing.T) {
		err := notConnected().RestoreAndCheck(context.Background(), "TestDB", fileURL)
		wantErr(t, err, "not connected")
	})

	t.Run("filelist failure", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery(filelistQuery).WillReturnError(errors.New("boom"))
		err := v.RestoreAndCheck(context.Background(), "TestDB", fileURL)
		wantErr(t, err, "retrieving backup headers")
	})

	t.Run("success", func(t *testing.T) {
		v, mock := newRestoreContext(t, "TestDB", [][]string{
			{"Ord", "Ord.mdf", "D"},
			{"Ord_log", "Ord_log.ldf", "L"},
		}, 120)
		if err := v.RestoreAndCheck(context.Background(), "TestDB", fileURL); err != nil {
			t.Fatalf("restore/check: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("restore failure", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery(filelistQuery).WillReturnRows(
			sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}).AddRow("Ord", "Ord.mdf", "D"))
		mock.ExpectExec("RESTORE DATABASE [TestDB] FROM URL = N'http://x/a.bak' WITH " +
			"MOVE N'Ord' TO N'/var/opt/mssql/data/TestDB_Ord.mdf', REPLACE, RECOVERY, STATS = 10;").
			WillReturnError(errors.New("boom"))
		mock.ExpectExec(cleanupQuery("TestDB")).WillReturnResult(sqlmock.NewResult(0, 0))
		wantErr(t, v.RestoreAndCheck(context.Background(), "TestDB", fileURL), "RESTORE DATABASE failed")
	})

	t.Run("checkdb failure", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery(filelistQuery).WillReturnRows(
			sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}).AddRow("Ord", "Ord.mdf", "D"))
		mock.ExpectExec("RESTORE DATABASE [TestDB] FROM URL = N'http://x/a.bak' WITH " +
			"MOVE N'Ord' TO N'/var/opt/mssql/data/TestDB_Ord.mdf', REPLACE, RECOVERY, STATS = 10;").
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("DBCC CHECKDB ('TestDB') WITH NO_INFOMSGS, ALL_ERRORMSGS;").
			WillReturnError(errors.New("corrupt"))
		mock.ExpectExec(cleanupQuery("TestDB")).WillReturnResult(sqlmock.NewResult(0, 0))
		wantErr(t, v.RestoreAndCheck(context.Background(), "TestDB", fileURL), "DBCC CHECKDB failed")
	})

	t.Run("row count scan failure", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectQuery(filelistQuery).WillReturnRows(
			sqlmock.NewRows([]string{"LogicalName", "PhysicalName", "Type"}).AddRow("Ord", "Ord.mdf", "D"))
		mock.ExpectExec("RESTORE DATABASE [TestDB] FROM URL = N'http://x/a.bak' WITH " +
			"MOVE N'Ord' TO N'/var/opt/mssql/data/TestDB_Ord.mdf', REPLACE, RECOVERY, STATS = 10;").
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("DBCC CHECKDB ('TestDB') WITH NO_INFOMSGS, ALL_ERRORMSGS;").
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("SELECT COALESCE(SUM(p.rows), 0)").
			WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow("notanumber"))
		mock.ExpectExec(cleanupQuery("TestDB")).WillReturnResult(sqlmock.NewResult(0, 0))
		wantErr(t, v.RestoreAndCheck(context.Background(), "TestDB", fileURL), "table row validation failed")
	})

	t.Run("zero rows warning", func(t *testing.T) {
		v, _ := newRestoreContext(t, "TestDB", [][]string{{"Ord", "Ord.mdf", "D"}}, 0)
		err := v.RestoreAndCheck(context.Background(), "TestDB", fileURL)
		wantErr(t, err, "contains 0 user rows")
	})
}

func cleanupQuery(dbName string) string {
	return "IF DB_ID('" + dbName + "') IS NOT NULL BEGIN ALTER DATABASE [" + dbName + "] " +
		"SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [" + dbName + "]; END"
}

func TestCleanupDB(t *testing.T) {
	t.Run("escapes ] in db name", func(t *testing.T) {
		v, mock := newTestVerifier(t)
		mock.ExpectExec(cleanupQuery("Test]]DB")).WillReturnResult(sqlmock.NewResult(0, 0))
		v.cleanupDB(context.Background(), "Test]DB")
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	t.Run("nil db is a no-op", func(t *testing.T) {
		notConnected().cleanupDB(context.Background(), "TestDB")
	})
}

func TestBuildBackupURL(t *testing.T) {
	v := NewVerifier(&config.Config{
		SampleDBName: "MyDB",
		BlobBaseURL:  "https://account.blob.core.windows.net/container",
		BlobSASToken: "sv=2022&sig=abc",
	})
	url := v.buildBackupURL()

	wantPrefix := "https://account.blob.core.windows.net/container/mydb_"
	if !strings.HasPrefix(url, wantPrefix) {
		t.Errorf("prefix: got %q want prefix %q", url, wantPrefix)
	}
	if !strings.HasSuffix(url, ".bak?sv=2022&sig=abc") {
		t.Errorf("suffix: got %q", url)
	}
}

func TestCredentialURL(t *testing.T) {
	v := NewVerifier(&config.Config{
		BlobBaseURL:  "https://account.blob.core.windows.net/container",
		BlobSASToken: "sv=2022&sig=abc",
	})
	want := "https://account.blob.core.windows.net/container?sv=2022&sig=abc"
	if got := v.credentialURL(); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
