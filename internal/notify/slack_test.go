package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aquibsayyed9/db-backup-verifier/internal/report"
)

func TestSlackFailureMessage(t *testing.T) {
	stage := "checkdb"
	rep := &report.Report{Status: "FAILED", FailedStage: &stage, Error: "x < y & z", Mode: "pitr", Version: "v1"}

	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()

	if err := Slack(context.Background(), srv.URL, rep, "host1"); err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Text        string `json:"text"`
		Attachments []struct {
			Color string `json:"color"`
			Text  string `json:"text"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Text, "FAILED") || msg.Attachments[0].Color != "#d40e0d" {
		t.Errorf("unexpected message: %s", body)
	}
	if !strings.Contains(msg.Attachments[0].Text, "x &lt; y &amp; z") {
		t.Errorf("error text not escaped: %s", msg.Attachments[0].Text)
	}
}

func TestSlackReportsHTTPErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	if err := Slack(context.Background(), srv.URL, &report.Report{Status: "PASSED"}, "h"); err == nil {
		t.Error("want an error for a 403")
	}
}
