package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
)

type Config struct {
	MSSQLHost     string
	MSSQLPort     int
	MSSQLUser     string
	MSSQLPassword string
	MSSQLDatabase string

	BlobBaseURL  string
	BlobSASToken string

	SampleDBName string

	RestoreTestDBName string
}

func Load() (*Config, error) {
	portStr := getEnv("MSSQL_PORT", "1433")
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("invalid MSSQL_PORT %q: %w", portStr, err)
	}

	cfg := &Config{
		MSSQLHost:     getEnv("MSSQL_HOST", "localhost"),
		MSSQLPort:     port,
		MSSQLUser:     getEnv("MSSQL_USER", "sa"),
		MSSQLPassword: os.Getenv("MSSQL_PASSWORD"),
		MSSQLDatabase: getEnv("MSSQL_DATABASE", "master"),

		BlobBaseURL:  os.Getenv("BLOB_BASE_URL"),
		BlobSASToken: os.Getenv("BLOB_SAS_TOKEN"),

		SampleDBName: getEnv("SAMPLE_DB_NAME", "SampleDB"),

		RestoreTestDBName: getEnv("RESTORE_TEST_DB_NAME", "SampleDB_RestoreTest"),
	}

	if cfg.MSSQLPassword == "" {
		return nil, fmt.Errorf("MSSQL_PASSWORD is required")
	}
	if cfg.BlobBaseURL == "" {
		return nil, fmt.Errorf("BLOB_BASE_URL is required")
	}
	if cfg.BlobSASToken == "" {
		return nil, fmt.Errorf("BLOB_SAS_TOKEN is required")
	}

	return cfg, nil
}

func (c *Config) ConnectionString() string {
	user := url.QueryEscape(c.MSSQLUser)
	pass := url.QueryEscape(c.MSSQLPassword)
	db := url.QueryEscape(c.MSSQLDatabase)
	return fmt.Sprintf("sqlserver://%s:%s@%s:%d?database=%s",
		user, pass, c.MSSQLHost, c.MSSQLPort, db)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
