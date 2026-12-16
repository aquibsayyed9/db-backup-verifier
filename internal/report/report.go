// Package report defines the result of one restore test run.
package report

// Report is written to report.json, posted to Slack, uploaded as evidence and
// recorded in the results table.
type Report struct {
	Status         string  `json:"status"` // PASSED or FAILED
	FailedStage    *string `json:"failed_stage"`
	Error          string  `json:"error,omitempty"`
	Mode           string  `json:"mode"` // pitr or ltr
	CrossSub       bool    `json:"cross_subscription"`
	Source         string  `json:"source"`
	Target         string  `json:"target"`
	RestorePoint   string  `json:"restore_point"` // backup point verified, RFC 3339 UTC
	LTRBackupID    string  `json:"ltr_backup_id,omitempty"`
	RestoreSeconds int     `json:"restore_seconds"`
	CheckDBSeconds int     `json:"checkdb_seconds"`
	StartedAt      string  `json:"started_at"`
	FinishedAt     string  `json:"finished_at"`
	RunID          string  `json:"run_id"`
	RunURL         string  `json:"run_url,omitempty"`
	Host           string  `json:"host,omitempty"`
	Version        string  `json:"tool_version"`
	CheckOutput    []any   `json:"check_output"`
}

// Passed reports whether the run passed.
func (r *Report) Passed() bool { return r.Status == "PASSED" }
