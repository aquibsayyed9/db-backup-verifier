package main

import (
	"testing"
	"time"
)

func TestTestDBNameRoundTrip(t *testing.T) {
	started := time.Date(2026, 12, 5, 1, 23, 45, 0, time.UTC)
	name := testDBName("pitr", "backup_verify_pitr", started)
	if name != "RestoreTest_pitr_20261205_0123_backup_verify_pitr" {
		t.Fatalf("name = %s", name)
	}
	got, ok := testDBStarted(name)
	if !ok || !got.Equal(started.Truncate(time.Minute)) {
		t.Fatalf("testDBStarted(%s) = %v, %v", name, got, ok)
	}
}

func TestIsLeftover(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	maxAge := 10 * time.Hour
	yes := "true"
	cases := map[string]struct {
		name   string
		tags   map[string]*string
		remove bool
	}{
		"old run":                 {name: "RestoreTest_ltr_20261201_0147_manual", remove: true},
		"run still in progress":   {name: "RestoreTest_pitr_20261205_1100_manual"},
		"kept for investigation":  {name: "RestoreTest_ltr_20261101_0147_manual", tags: map[string]*string{keepTag: &yes}},
		"start time not readable": {name: "RestoreTest_something_else"},
	}
	for desc, c := range cases {
		remove, why := isLeftover(c.name, c.tags, now, maxAge)
		if remove != c.remove || why == "" {
			t.Errorf("%s: isLeftover(%s) = %v, %q", desc, c.name, remove, why)
		}
	}
}

func TestTokenObjectID(t *testing.T) {
	// header.payload.signature, payload {"oid":"11111111-2222-3333-4444-555555555555"}
	token := "eyJhbGciOiJub25lIn0.eyJvaWQiOiIxMTExMTExMS0yMjIyLTMzMzMtNDQ0NC01NTU1NTU1NTU1NTUifQ.sig"
	if got := tokenObjectID(token); got != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("tokenObjectID = %q", got)
	}
	if got := tokenObjectID("not-a-token"); got != "" {
		t.Fatalf("tokenObjectID(garbage) = %q", got)
	}
}
