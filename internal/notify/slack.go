// Package notify posts run results to Slack.
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aquibsayyed9/db-backup-verifier/internal/report"
)

var esc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// SlackPayload builds the incoming-webhook message for a report.
func SlackPayload(rep *report.Report, host string) ([]byte, error) {
	icon, color := ":white_check_mark:", "#2eb886"
	if !rep.Passed() {
		icon, color = ":x:", "#d40e0d"
	}
	lines := []string{
		"*Mode:* " + strings.ToUpper(rep.Mode),
		"*Source:* " + esc(rep.Source),
		"*Target:* " + esc(rep.Target),
		"*Backup point verified (UTC):* " + esc(rep.RestorePoint),
		fmt.Sprintf("*Restore:* %d min   *CHECKDB:* %d min", rep.RestoreSeconds/60, rep.CheckDBSeconds/60),
	}
	if rep.FailedStage != nil {
		msg := rep.Error
		if len(msg) > 500 {
			msg = msg[:500] + "..."
		}
		lines = append(lines, "*Failed stage:* "+esc(*rep.FailedStage), "*Error:* "+esc(msg))
	}
	if rep.RunURL != "" {
		lines = append(lines, "<"+rep.RunURL+"|Open run>")
	}
	return json.Marshal(map[string]any{
		"text": fmt.Sprintf("%s *Backup restore test %s*", icon, rep.Status),
		"attachments": []any{map[string]any{
			"color":  color,
			"text":   strings.Join(lines, "\n"),
			"footer": "db-backup-verifier " + rep.Version + " on " + host,
		}},
	})
}

// Slack posts the report to a Slack incoming webhook.
func Slack(ctx context.Context, webhook string, rep *report.Report, host string) error {
	payload, err := SlackPayload(rep, host)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned %s", resp.Status)
	}
	return nil
}
