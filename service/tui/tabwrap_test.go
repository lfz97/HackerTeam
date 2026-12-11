package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestCleanBlockExpandsTabs(t *testing.T) {
	if got := cleanBlock("a\tb\tc"); got != "a    b    c" {
		t.Fatalf("cleanBlock tabs = %q, want expanded to 4 spaces", got)
	}
}

func TestCompactLineExpandsTabs(t *testing.T) {
	if got := compactLine("a\tb"); !strings.HasPrefix(got, "a") || strings.Contains(got, "\t") {
		t.Fatalf("compactLine keeps tabs: %q", got)
	}
}

func TestBlockWithTabsNoOverflow(t *testing.T) {
	logLine := "2026-10-13T14:07:41+08:00\tDEBUG\tprocessor/identity.go:121\tIdentity request processor: sent preprocessing event"
	out := testRenderer(nil).toolView("command_run",
		[]byte(`{"process":"bash","args":["-c","tail"]}`),
		`{"id":"x","status":"done","exitCode":0,"output":`+quoteJSON(logLine)+`}`,
		110)
	padded := msgIndent.Render(out)
	for i, ln := range strings.Split(padded, "\n") {
		if w := ansi.StringWidth(ln); w > 110 {
			t.Fatalf("line %d overflows (width %d): %q", i, w, ansi.Strip(ln))
		}
		if strings.Contains(ln, "\t") {
			t.Fatalf("line %d still contains tab", i)
		}
	}
}

func quoteJSON(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	return `"` + b.String() + `"`
}
