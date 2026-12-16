package config

import (
	"strings"
	"testing"
	"time"
)

func lookupFrom(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func minimal() map[string]string {
	return map[string]string{
		"SRC_SUBSCRIPTION_ID": "sub-a", "SRC_RG": "rg-prod", "SRC_MI": "prod-mi", "SRC_DB": "AppDb",
		"DST_RG": "rg-test", "DST_MI": "test-mi",
	}
}

func TestLoadMinimalUsesDefaults(t *testing.T) {
	c, err := Load(lookupFrom(minimal()))
	if err != nil {
		t.Fatal(err)
	}
	if c.DstSub != "sub-a" || c.CrossSubscription() {
		t.Errorf("target subscription should default to the source, got %q", c.DstSub)
	}
	if c.Mode != "pitr" || c.RestoreOffset != 2*time.Hour || c.MaxDataLagMinutes != 60 || !c.NotifyOnSuccess {
		t.Errorf("unexpected defaults: %+v", c)
	}
	if c.RunID != "manual" || c.ResultsTable != "restoretest.runs" {
		t.Errorf("unexpected defaults: run id %q, table %q", c.RunID, c.ResultsTable)
	}
}

func TestLoadReportsAllMissing(t *testing.T) {
	_, err := Load(lookupFrom(map[string]string{"SRC_RG": "x"}))
	if err == nil || !strings.Contains(err.Error(), "SRC_SUBSCRIPTION_ID") || !strings.Contains(err.Error(), "DST_MI") {
		t.Fatalf("want every missing setting named, got %v", err)
	}
}

func TestLoadRefusesSourceAsTarget(t *testing.T) {
	m := minimal()
	m["DST_RG"], m["DST_MI"] = "rg-prod", "PROD-MI"
	if _, err := Load(lookupFrom(m)); err == nil || !strings.Contains(err.Error(), "source instance") {
		t.Fatalf("want refusal, got %v", err)
	}
	m = minimal()
	m["DST_FQDN"] = "prod-mi.abc.database.windows.net"
	if _, err := Load(lookupFrom(m)); err == nil {
		t.Fatal("want refusal for DST_FQDN pointing at the source")
	}
}

func TestLoadValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"mode":           {"MODE": "full"},
		"minutes":        {"RESTORE_OFFSET_MINUTES": "-5"},
		"sql password":   {"SQL_USER": "sa"},
		"results prefix": {"RESULTS_DB": "RestoreTest_x"},
		"results table":  {"RESULTS_DB": "Ops", "RESULTS_TABLE": "runs; DROP TABLE x"},
		"evidence pair":  {"EVIDENCE_STORAGE_ACCOUNT": "acct"},
	}
	for name, extra := range cases {
		m := minimal()
		for k, v := range extra {
			m[k] = v
		}
		if _, err := Load(lookupFrom(m)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestRunIDIsSanitised(t *testing.T) {
	m := minimal()
	m["RUN_ID"] = "run-42/../x"
	c, err := Load(lookupFrom(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.RunID != "run42x" {
		t.Errorf("got %q", c.RunID)
	}
}

func TestParseEnvFile(t *testing.T) {
	in := "# comment\n\nexport SRC_RG = rg-prod \nSRC_DB=\"App Db\"\nSQL_PASSWORD='p=ss#1'\n"
	got, err := ParseEnvFile(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got["SRC_RG"] != "rg-prod" || got["SRC_DB"] != "App Db" || got["SQL_PASSWORD"] != "p=ss#1" {
		t.Errorf("got %v", got)
	}
	if _, err := ParseEnvFile(strings.NewReader("NOEQUALS\n")); err == nil {
		t.Error("want an error for a line without =")
	}
}

func TestSampleLoads(t *testing.T) {
	vals, err := ParseEnvFile(strings.NewReader(Sample))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(lookupFrom(vals)); err != nil {
		t.Fatalf("the sample config should be valid as printed: %v", err)
	}
}
