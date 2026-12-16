// Package checks holds the built-in data checks script and fills in its settings.
package checks

import (
	_ "embed"
	"regexp"
	"sort"
	"strings"
)

// DefaultScript is the built-in checks script, used unless CHECKS_SQL names another file.
//
//go:embed checks.sql
var DefaultScript string

var placeholderRe = regexp.MustCompile(`\$\(CHECK_[A-Za-z0-9_]+\)`)

// Render fills the script's placeholders. builtins maps names such as
// "RestorePoint" to values; every CHECK_* variable in environ (KEY=VALUE
// entries, as from os.Environ) fills $(CHECK_*). Values are escaped for use
// inside N'...' literals. Placeholders with no value become empty, which the
// script treats as "not configured". It returns the script and the CHECK_*
// settings applied, sorted, for logging.
func Render(raw string, builtins map[string]string, environ []string) (string, []string) {
	var pairs, applied []string
	for k, v := range builtins {
		pairs = append(pairs, "$("+k+")", v)
	}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(strings.ToUpper(k), "CHECK_") {
			continue
		}
		k = strings.ToUpper(k)
		applied = append(applied, k+"="+v)
		pairs = append(pairs, "$("+k+")", strings.ReplaceAll(v, "'", "''"))
	}
	sort.Strings(applied)
	script := strings.NewReplacer(pairs...).Replace(raw)
	return placeholderRe.ReplaceAllString(script, ""), applied
}
