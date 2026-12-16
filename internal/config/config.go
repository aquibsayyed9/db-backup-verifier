// Package config loads and validates the tool's settings from environment
// variables, optionally seeded from a KEY=VALUE file.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TestDBPrefix starts the name of every database the tool creates. The tool
// only ever deletes databases with this prefix.
const TestDBPrefix = "RestoreTest_"

// Config holds every setting. See Sample for descriptions.
type Config struct {
	Mode string // pitr or ltr

	SrcSub, SrcRG, SrcMI, SrcDB string
	DstSub, DstRG, DstMI        string
	DstFQDN                     string // optional, read from Azure when empty

	RestoreOffset     time.Duration
	RestoreTimeout    time.Duration
	CheckDBTimeout    time.Duration
	MaxDataLagMinutes int

	ChecksFile    string // optional, the embedded checks are used when empty
	KeepOnFailure bool
	ReportDir     string
	RunID         string
	RunURL        string

	SQLUser, SQLPassword string

	SlackWebhookURL string
	NotifyOnSuccess bool

	ResultsDB, ResultsTable string

	EvidenceAccount, EvidenceContainer string
}

// CrossSubscription reports whether source and target are in different subscriptions.
func (c Config) CrossSubscription() bool { return !strings.EqualFold(c.SrcSub, c.DstSub) }

var (
	resultsTableRe = regexp.MustCompile(`^[A-Za-z0-9_]+\.[A-Za-z0-9_]+$`)
	runIDCleanRe   = regexp.MustCompile(`[^A-Za-z0-9_]`)
)

// Load reads the settings through lookup (normally os.LookupEnv) and validates them.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(k string) string {
		v, _ := lookup(k)
		return strings.TrimSpace(v)
	}
	var missing []string
	req := func(k string) string {
		v := get(k)
		if v == "" {
			missing = append(missing, k)
		}
		return v
	}
	opt := func(k, def string) string {
		if v := get(k); v != "" {
			return v
		}
		return def
	}
	flag := func(k string, def bool) bool {
		v := strings.ToLower(get(k))
		switch v {
		case "":
			return def
		case "1", "true", "yes", "y", "on":
			return true
		default:
			return false
		}
	}

	c := Config{
		Mode:              strings.ToLower(opt("MODE", "pitr")),
		SrcSub:            req("SRC_SUBSCRIPTION_ID"),
		SrcRG:             req("SRC_RG"),
		SrcMI:             req("SRC_MI"),
		SrcDB:             req("SRC_DB"),
		DstRG:             req("DST_RG"),
		DstMI:             req("DST_MI"),
		DstFQDN:           get("DST_FQDN"),
		ChecksFile:        get("CHECKS_SQL"),
		KeepOnFailure:     flag("KEEP_ON_FAILURE", false),
		ReportDir:         opt("REPORT_DIR", "restore-report"),
		SQLUser:           get("SQL_USER"),
		SlackWebhookURL:   get("SLACK_WEBHOOK_URL"),
		NotifyOnSuccess:   flag("NOTIFY_ON_SUCCESS", true),
		ResultsDB:         get("RESULTS_DB"),
		ResultsTable:      opt("RESULTS_TABLE", "restoretest.runs"),
		EvidenceAccount:   get("EVIDENCE_STORAGE_ACCOUNT"),
		EvidenceContainer: get("EVIDENCE_CONTAINER"),
	}
	if v, ok := lookup("SQL_PASSWORD"); ok {
		c.SQLPassword = v // not trimmed: spaces can be part of a password
	}
	c.DstSub = opt("DST_SUBSCRIPTION_ID", c.SrcSub)

	// Run ID: explicit, else the CI run, else "manual". Used in the test database name.
	c.RunID = runIDCleanRe.ReplaceAllString(opt("RUN_ID", opt("GITHUB_RUN_ID", "manual")), "")
	if c.RunID == "" {
		c.RunID = "manual"
	}
	if srv, repo, id := get("GITHUB_SERVER_URL"), get("GITHUB_REPOSITORY"), get("GITHUB_RUN_ID"); srv != "" && repo != "" && id != "" {
		c.RunURL = fmt.Sprintf("%s/%s/actions/runs/%s", srv, repo, id)
	}

	if len(missing) > 0 {
		return c, fmt.Errorf("missing required settings: %s (run with 'init' for a sample config)", strings.Join(missing, ", "))
	}

	var errs []string
	if c.Mode != "pitr" && c.Mode != "ltr" {
		errs = append(errs, fmt.Sprintf("MODE must be pitr or ltr, got %q", c.Mode))
	}
	if strings.EqualFold(c.SrcSub, c.DstSub) && strings.EqualFold(c.SrcRG, c.DstRG) && strings.EqualFold(c.SrcMI, c.DstMI) {
		errs = append(errs, "the target instance is the source instance: point DST_* at a separate test instance")
	}
	if c.DstFQDN != "" && strings.HasPrefix(strings.ToLower(c.DstFQDN), strings.ToLower(c.SrcMI)+".") {
		errs = append(errs, "DST_FQDN points at the source instance")
	}
	if c.SQLUser != "" && c.SQLPassword == "" {
		errs = append(errs, "SQL_PASSWORD is required when SQL_USER is set")
	}
	if c.ResultsDB != "" {
		if strings.HasPrefix(c.ResultsDB, TestDBPrefix) {
			errs = append(errs, fmt.Sprintf("RESULTS_DB must not start with %s: those databases are deleted", TestDBPrefix))
		}
		if !resultsTableRe.MatchString(c.ResultsTable) {
			errs = append(errs, fmt.Sprintf("RESULTS_TABLE must look like schema.table, got %q", c.ResultsTable))
		}
	}
	if (c.EvidenceAccount == "") != (c.EvidenceContainer == "") {
		errs = append(errs, "set both EVIDENCE_STORAGE_ACCOUNT and EVIDENCE_CONTAINER, or neither")
	}

	minutes := func(k string, def int) time.Duration {
		v := opt(k, strconv.Itoa(def))
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Sprintf("%s must be a whole number of minutes, got %q", k, v))
			return 0
		}
		return time.Duration(n) * time.Minute
	}
	c.RestoreOffset = minutes("RESTORE_OFFSET_MINUTES", 120)
	c.RestoreTimeout = minutes("RESTORE_TIMEOUT_MINUTES", 360)
	c.CheckDBTimeout = minutes("CHECKDB_TIMEOUT_MINUTES", 180)
	c.MaxDataLagMinutes = int(minutes("MAX_DATA_LAG_MINUTES", 60) / time.Minute)

	if len(errs) > 0 {
		return c, errors.New(strings.Join(errs, "; "))
	}
	return c, nil
}

// ParseEnvFile reads KEY=VALUE lines. Blank lines and lines starting with #
// are ignored, an optional "export " prefix is allowed, and a value may be
// wrapped in single or double quotes.
func ParseEnvFile(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", n)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	return out, sc.Err()
}

// ApplyEnvFile loads a KEY=VALUE file into the process environment. Variables
// that are already set win over the file, so one file can be shared and a
// single value overridden for one run.
func ApplyEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	vals, err := ParseEnvFile(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for k, v := range vals {
		if _, set := os.LookupEnv(k); !set {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Sample is printed by the init command.
const Sample = `# db-backup-verifier settings. Lines are KEY=VALUE; environment variables
# override this file. Only the six "Required" settings are needed to start.

# --- Required -----------------------------------------------------------------
# Source: the production managed instance whose backups you want to verify
SRC_SUBSCRIPTION_ID=00000000-0000-0000-0000-000000000000
SRC_RG=my-prod-rg
SRC_MI=my-prod-mi
SRC_DB=MyDatabase

# Target: a separate test managed instance in the same region (never production)
DST_RG=my-test-rg
DST_MI=my-test-mi

# --- Optional -----------------------------------------------------------------
# Target subscription, if different from the source (same tenant and region)
#DST_SUBSCRIPTION_ID=
# Target host name; read from Azure when not set
#DST_FQDN=

# pitr = point-in-time restore (default), ltr = a random long-term retention backup
#MODE=pitr
# PITR restore point: this many minutes before now
#RESTORE_OFFSET_MINUTES=120
#RESTORE_TIMEOUT_MINUTES=360
#CHECKDB_TIMEOUT_MINUTES=180
# Keep the restored copy when a check fails, for investigation
#KEEP_ON_FAILURE=false
#REPORT_DIR=restore-report

# SQL sign-in. Default: Microsoft Entra with the same identity as Azure
# (az login, managed identity, workload identity). SQL logins: manual runs only.
#SQL_USER=
#SQL_PASSWORD=

# Data checks (see the 'checks' command for the SQL). Unset = skipped/defaults.
#CHECK_ROWCOUNT_TABLES=dbo.Orders,dbo.Customers
#CHECK_ROWCOUNT_TOP=15
#CHECK_NONEMPTY_TABLES=dbo.Customers
#CHECK_FRESHNESS_TABLE=dbo.AuditLog
#CHECK_FRESHNESS_COLUMN=CreatedAt
#CHECK_TZ_OFFSET_MINUTES=0
#MAX_DATA_LAG_MINUTES=60
# Your own checks file instead of the built-in one
#CHECKS_SQL=

# Slack incoming webhook for PASSED/FAILED messages
#SLACK_WEBHOOK_URL=
#NOTIFY_ON_SUCCESS=true

# Record every run in a table on the test instance (see sql/results-table.sql)
#RESULTS_DB=
#RESULTS_TABLE=restoretest.runs

# Upload report.json and run.log to Azure Blob Storage
#EVIDENCE_STORAGE_ACCOUNT=
#EVIDENCE_CONTAINER=
`
