// db-backup-verifier proves that Azure SQL Managed Instance backups can be
// restored: it restores a backup onto a separate test instance, checks the
// copy for corruption and expected data, records the result, and deletes the
// copy again.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/aquibsayyed9/db-backup-verifier/internal/checks"
	"github.com/aquibsayyed9/db-backup-verifier/internal/config"
	"github.com/aquibsayyed9/db-backup-verifier/internal/notify"
	"github.com/aquibsayyed9/db-backup-verifier/internal/report"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3"
var version = "dev"

const usageText = `db-backup-verifier: verify Azure SQL Managed Instance backups by restoring them.

Usage:
  db-backup-verifier [run] [-config FILE] [-mode pitr|ltr]   restore, check, record, clean up
  db-backup-verifier preflight [-config FILE]                check settings, sign-in and access only
  db-backup-verifier init                                    print a sample config file
  db-backup-verifier checks                                  print the built-in checks SQL
  db-backup-verifier version

Settings come from environment variables, optionally seeded from -config FILE
(KEY=VALUE lines; environment variables win). Start with:
  db-backup-verifier init > restore.env

Exit codes: 0 passed, 1 failed, 2 bad usage or settings.
`

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)

	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "init":
		fmt.Print(config.Sample)
		return
	case "checks":
		fmt.Print(checks.DefaultScript)
		return
	case "version":
		fmt.Println(version)
		return
	case "help":
		fmt.Print(usageText)
		return
	case "run", "preflight":
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usageText)
		os.Exit(2)
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usageText) }
	cfgFile := fs.String("config", "", "KEY=VALUE settings file")
	mode := fs.String("mode", "", "pitr or ltr (overrides MODE)")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *cfgFile != "" {
		if err := config.ApplyEnvFile(*cfgFile); err != nil {
			fmt.Fprintf(os.Stderr, "config: %v\n", err)
			os.Exit(2)
		}
	}
	if *mode != "" {
		os.Setenv("MODE", *mode)
	}
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(2)
	}
	os.Exit(execute(cfg, cmd == "preflight"))
}

// execute runs one test and returns the process exit code.
func execute(cfg config.Config, preflightOnly bool) int {
	started := time.Now()
	host, _ := os.Hostname()

	if err := os.MkdirAll(cfg.ReportDir, 0o755); err == nil {
		if f, err := os.Create(filepath.Join(cfg.ReportDir, "run.log")); err == nil {
			defer f.Close()
			log.SetOutput(io.MultiWriter(os.Stdout, f))
		}
	}

	sqlAuth := "Microsoft Entra (same identity as Azure)"
	if cfg.SQLUser != "" {
		sqlAuth = "SQL login " + cfg.SQLUser
	}
	log.Printf("=== db-backup-verifier %s: %s ===", version, map[bool]string{true: "preflight", false: "run"}[preflightOnly])
	log.Printf("mode=%s source=%s/%s/%s target=%s/%s cross-subscription=%v",
		cfg.Mode, cfg.SrcRG, cfg.SrcMI, cfg.SrcDB, cfg.DstRG, cfg.DstMI, cfg.CrossSubscription())
	log.Printf("sql auth=%s, restore timeout=%s, checkdb timeout=%s, keep on failure=%v",
		sqlAuth, cfg.RestoreTimeout, cfg.CheckDBTimeout, cfg.KeepOnFailure)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	testDB := testDBName(cfg.Mode, cfg.RunID, started)
	if !preflightOnly {
		log.Printf("restoring into test database %s", testDB)
	}
	rep := &report.Report{
		Mode:      cfg.Mode,
		CrossSub:  cfg.CrossSubscription(),
		Source:    fmt.Sprintf("%s/%s/%s", cfg.SrcRG, cfg.SrcMI, cfg.SrcDB),
		Target:    fmt.Sprintf("%s/%s/%s", cfg.DstRG, cfg.DstMI, testDB),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		RunID:     cfg.RunID,
		RunURL:    cfg.RunURL,
		Host:      host,
		Version:   version,
	}
	r := &runner{cfg: cfg, rep: rep, testDB: testDB}

	if preflightOnly {
		if err := r.preflight(ctx); err != nil {
			log.Printf("=== Preflight FAILED: %v ===", err)
			return 1
		}
		log.Print("=== Preflight passed: settings, sign-in, permissions and target access look good ===")
		return 0
	}

	runErr := r.run(ctx)

	// Cleanup and reporting use a fresh context so they still happen after Ctrl+C.
	cctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	if runErr != nil {
		log.Printf("FAILED in stage %q: %v", r.stage, runErr)
	}
	if r.restoreStarted {
		if runErr != nil && cfg.KeepOnFailure {
			r.keepDB(cctx, testDB)
		} else {
			r.dropDB(cctx, testDB)
		}
	}

	rep.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	if runErr == nil {
		rep.Status = "PASSED"
	} else {
		rep.Status = "FAILED"
		stage := r.stage
		rep.FailedStage = &stage
		rep.Error = runErr.Error()
	}

	reportPath, err := r.writeReport()
	if err != nil {
		log.Printf("[report] WARNING: %v", err)
	}
	if cfg.ResultsDB != "" {
		if err := r.recordResult(cctx); err != nil {
			log.Printf("[results] WARNING: could not record the result in %s.%s: %v", cfg.ResultsDB, cfg.ResultsTable, err)
		} else {
			log.Printf("[results] recorded in %s.%s", cfg.ResultsDB, cfg.ResultsTable)
		}
	}
	if cfg.SlackWebhookURL != "" && (runErr != nil || cfg.NotifyOnSuccess) {
		if err := notify.Slack(cctx, cfg.SlackWebhookURL, rep, host); err != nil {
			log.Printf("[notify] WARNING: Slack: %v", err)
		} else {
			log.Print("[notify] Slack message sent")
		}
	}

	result := rep.Status
	if runErr != nil {
		result += " in stage " + r.stage
	}
	log.Printf("=== Result: %s; backup point %s; restore %s, checkdb %s, total %s ===",
		result, orNone(rep.RestorePoint),
		time.Duration(rep.RestoreSeconds)*time.Second, time.Duration(rep.CheckDBSeconds)*time.Second,
		time.Since(started).Round(time.Second))

	// Upload last, so run.log is complete up to this line.
	if cfg.EvidenceAccount != "" {
		r.uploadEvidence(cctx, reportPath, filepath.Join(cfg.ReportDir, "run.log"))
	}

	if runErr != nil {
		return 1
	}
	return 0
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
