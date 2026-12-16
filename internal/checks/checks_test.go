package checks

import (
	"strings"
	"testing"
)

func TestRenderFillsAndEscapes(t *testing.T) {
	raw := "a=N'$(RestorePoint)' b=N'$(CHECK_NONEMPTY_TABLES)' c=N'$(CHECK_UNSET)'"
	out, applied := Render(raw, map[string]string{"RestorePoint": "2026-01-01T00:00:00Z"},
		[]string{"PATH=/bin", "check_nonempty_tables=dbo.Users,O'Brien"})
	want := "a=N'2026-01-01T00:00:00Z' b=N'dbo.Users,O''Brien' c=N''"
	if out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
	if len(applied) != 1 || applied[0] != "CHECK_NONEMPTY_TABLES=dbo.Users,O'Brien" {
		t.Errorf("applied = %v", applied)
	}
}

func TestDefaultScriptRendersCompletely(t *testing.T) {
	out, _ := Render(DefaultScript, map[string]string{
		"RestorePoint": "2026-01-01T00:00:00Z", "MaxLagMinutes": "60", "CheckLag": "1",
	}, nil)
	if strings.Contains(out, "$(") {
		t.Error("placeholders left in the rendered default script")
	}
	if strings.Contains(out, "\nGO\n") {
		t.Error("the script must be a single batch")
	}
}
