package config

import (
	"os"
	"strings"
	"testing"
)

func unsetConfigVars(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"MSSQL_HOST", "MSSQL_PORT", "MSSQL_USER", "MSSQL_PASSWORD",
		"MSSQL_DATABASE", "BLOB_BASE_URL", "BLOB_SAS_TOKEN",
		"SAMPLE_DB_NAME", "RESTORE_TEST_DB_NAME",
	} {
		t.Setenv(k, "")
	}
}

func TestConfigLoadDefaults(t *testing.T) {
	unsetConfigVars(t)
	t.Setenv("MSSQL_PASSWORD", "testpass")
	t.Setenv("BLOB_BASE_URL", "https://example.blob.core.windows.net/container")
	t.Setenv("BLOB_SAS_TOKEN", "sv=2022&sig=abc")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.MSSQLHost != "localhost" {
		t.Errorf("host: got %q", cfg.MSSQLHost)
	}
	if cfg.MSSQLPort != 1433 {
		t.Errorf("port: got %d", cfg.MSSQLPort)
	}
	if cfg.MSSQLUser != "sa" {
		t.Errorf("user: got %q", cfg.MSSQLUser)
	}
	if cfg.MSSQLDatabase != "master" {
		t.Errorf("db: got %q", cfg.MSSQLDatabase)
	}
	if cfg.SampleDBName != "SampleDB" {
		t.Errorf("sample: got %q", cfg.SampleDBName)
	}
	if cfg.RestoreTestDBName != "SampleDB_RestoreTest" {
		t.Errorf("restore: got %q", cfg.RestoreTestDBName)
	}
	want := "sqlserver://sa:testpass@localhost:1433?database=master"
	if got := cfg.ConnectionString(); got != want {
		t.Errorf("connstr: got %q want %q", got, want)
	}
}

func TestConfigLoadAllVarsSet(t *testing.T) {
	unsetConfigVars(t)
	t.Setenv("MSSQL_HOST", "db.example.com")
	t.Setenv("MSSQL_PORT", "2345")
	t.Setenv("MSSQL_USER", "admin")
	t.Setenv("MSSQL_PASSWORD", "secret")
	t.Setenv("MSSQL_DATABASE", "mydb")
	t.Setenv("BLOB_BASE_URL", "https://acct.blob.core.windows.net/c")
	t.Setenv("BLOB_SAS_TOKEN", "token")
	t.Setenv("SAMPLE_DB_NAME", "Orders")
	t.Setenv("RESTORE_TEST_DB_NAME", "Orders_Verify")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.MSSQLHost != "db.example.com" {
		t.Errorf("host")
	}
	if cfg.MSSQLPort != 2345 {
		t.Errorf("port: got %d", cfg.MSSQLPort)
	}
	if cfg.MSSQLUser != "admin" {
		t.Errorf("user")
	}
	if cfg.MSSQLPassword != "secret" {
		t.Errorf("pass")
	}
	if cfg.MSSQLDatabase != "mydb" {
		t.Errorf("db")
	}
	if cfg.BlobBaseURL != "https://acct.blob.core.windows.net/c" {
		t.Errorf("baseurl")
	}
	if cfg.BlobSASToken != "token" {
		t.Errorf("sas")
	}
	if cfg.SampleDBName != "Orders" {
		t.Errorf("sample")
	}
	if cfg.RestoreTestDBName != "Orders_Verify" {
		t.Errorf("restore")
	}
	want := "sqlserver://admin:secret@db.example.com:2345?database=mydb"
	if got := cfg.ConnectionString(); got != want {
		t.Errorf("connstr: got %q want %q", got, want)
	}
}

func TestConfigLoadMissingRequired(t *testing.T) {
	tests := []struct {
		name string
		set  func()
	}{
		{"missing MSSQL_PASSWORD", func() {
			unsetConfigVars(t)
			t.Setenv("BLOB_BASE_URL", "https://x")
			t.Setenv("BLOB_SAS_TOKEN", "tok")
		}},
		{"missing BLOB_BASE_URL", func() {
			unsetConfigVars(t)
			t.Setenv("MSSQL_PASSWORD", "pass")
			t.Setenv("BLOB_SAS_TOKEN", "tok")
		}},
		{"missing BLOB_SAS_TOKEN", func() {
			unsetConfigVars(t)
			t.Setenv("MSSQL_PASSWORD", "pass")
			t.Setenv("BLOB_BASE_URL", "https://x")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.set()
			if _, err := Load(); err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestConfigPortParsing(t *testing.T) {
	t.Run("valid port", func(t *testing.T) {
		unsetConfigVars(t)
		t.Setenv("MSSQL_PORT", "2345")
		t.Setenv("MSSQL_PASSWORD", "pass")
		t.Setenv("BLOB_BASE_URL", "https://x")
		t.Setenv("BLOB_SAS_TOKEN", "tok")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if cfg.MSSQLPort != 2345 {
			t.Errorf("port: got %d", cfg.MSSQLPort)
		}
	})
	t.Run("empty port defaults to 1433", func(t *testing.T) {
		unsetConfigVars(t)
		t.Setenv("MSSQL_PORT", "")
		t.Setenv("MSSQL_PASSWORD", "pass")
		t.Setenv("BLOB_BASE_URL", "https://x")
		t.Setenv("BLOB_SAS_TOKEN", "tok")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		if cfg.MSSQLPort != 1433 {
			t.Errorf("port: got %d", cfg.MSSQLPort)
		}
	})
	t.Run("invalid port returns error", func(t *testing.T) {
		unsetConfigVars(t)
		t.Setenv("MSSQL_PORT", "notanumber")
		t.Setenv("MSSQL_PASSWORD", "pass")
		t.Setenv("BLOB_BASE_URL", "https://x")
		t.Setenv("BLOB_SAS_TOKEN", "tok")
		if _, err := Load(); err == nil {
			t.Error("expected error for invalid port, got nil")
		} else if !strings.Contains(err.Error(), "invalid MSSQL_PORT") {
			t.Errorf("unexpected error: %v", err)
		}
	})
}

func TestGetEnv(t *testing.T) {
	t.Setenv("TEST_GETENV_SET", "value")
	if got := getEnv("TEST_GETENV_SET", "fallback"); got != "value" {
		t.Errorf("set: got %q", got)
	}
	t.Setenv("TEST_GETENV_EMPTY", "")
	if got := getEnv("TEST_GETENV_EMPTY", "fallback"); got != "fallback" {
		t.Errorf("empty: got %q", got)
	}
	os.Unsetenv("TEST_GETENV_UNSET")
	if got := getEnv("TEST_GETENV_UNSET", "fallback"); got != "fallback" {
		t.Errorf("unset: got %q", got)
	}
}

func TestConfigConnectionStringEncoding(t *testing.T) {
	cfg := &Config{
		MSSQLUser:     "user@corp",
		MSSQLPassword: "p@ss:w/ord",
		MSSQLHost:     "host",
		MSSQLPort:     1433,
		MSSQLDatabase: "my/db",
	}
	got := cfg.ConnectionString()
	want := "sqlserver://user%40corp:p%40ss%3Aw%2Ford@host:1433?database=my%2Fdb"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
