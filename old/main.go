package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"db-backup-verifier/internal/config"
	"db-backup-verifier/internal/mssql"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}

	v := mssql.NewVerifier(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	fmt.Println("Step 1: Connecting to MSSQL...")
	if err := v.Connect(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "connection failed: %v\n", err)
		os.Exit(1)
	}
	defer v.Close()
	fmt.Println("Connected successfully.")

	fmt.Println("\nStep 2: Creating backup...")
	result, err := v.Backup(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "backup failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Backup complete: %s (took %s)\n", result.BackupURL, result.Duration)

	fmt.Println("\nStep 3: Verifying backup (RESTORE VERIFYONLY)...")
	if err := v.VerifyOnly(ctx, result.BackupURL); err != nil {
		fmt.Fprintf(os.Stderr, "verification failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Backup verified successfully.")

	fmt.Println("\nStep 4: Restoring and running DBCC CHECKDB...")
	if err := v.RestoreAndCheck(ctx, cfg.RestoreTestDBName, result.BackupURL); err != nil {
		fmt.Fprintf(os.Stderr, "restore/check failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Restore and integrity check passed.")

	fmt.Println("\nAll steps completed successfully.")
}
