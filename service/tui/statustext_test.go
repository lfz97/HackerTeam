package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func assertNoWideLine(t *testing.T, out string, limit int) {
	t.Helper()
	for i, ln := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(ln); w > limit {
			t.Fatalf("line %d overflows (width %d > %d): %q", i, w, limit, ansi.Strip(ln))
		}
	}
}

func TestErrTextWrapsWithinWidth(t *testing.T) {
	text := strings.Repeat("connection reset by peer while streaming response chunk ", 12)
	out := errText(text, 60)
	assertNoWideLine(t, out, 60)
	lines := strings.Split(out, "\n")
	if len(lines) < 10 {
		t.Fatalf("expected wrapped multi-line output, got %d lines", len(lines))
	}
	if !strings.HasPrefix(ansi.Strip(lines[0]), " ERROR  connection") {
		t.Fatalf("first line missing badge: %q", ansi.Strip(lines[0]))
	}
	for i, ln := range lines[1:] {
		if !strings.HasPrefix(ansi.Strip(ln), strings.Repeat(" ", 8)) {
			t.Fatalf("line %d not hanging-indented: %q", i+1, ansi.Strip(ln))
		}
	}
}

func TestErrTextChineseHardwraps(t *testing.T) {
	text := strings.Repeat("连接被对方重置流式响应中断", 30)
	assertNoWideLine(t, errText(text, 40), 40)
}

func TestWarnSummarySuccessWrap(t *testing.T) {
	text := strings.Repeat("skill load failed: ", 20)
	assertNoWideLine(t, warnText(text, 50), 50)
	assertNoWideLine(t, summaryText(text, 50), 50)
	assertNoWideLine(t, successText(text, 50), 50)
	if !strings.Contains(summaryText(text, 50), "summary generated:") {
		t.Fatalf("summary header lost")
	}
}

func TestStatusTextTabAndCrExpanded(t *testing.T) {
	text := "2026-10-13T14:07:41+08:00\tDEBUG\tprocessor/identity.go:121\tIdentity request processor failed" + strings.Repeat(" retrying", 20)
	out := errText(text, 80)
	assertNoWideLine(t, out, 80)
	if strings.Contains(out, "\t") {
		t.Fatalf("tab not expanded")
	}
	if strings.Contains(out, "\r") {
		t.Fatalf("carriage return not stripped")
	}
}

func TestStatusTextPreservesNewlines(t *testing.T) {
	text := "line one " + strings.Repeat("x", 100) + "\nline two"
	out := warnText(text, 40)
	assertNoWideLine(t, out, 40)
	if got := len(strings.Split(out, "\n")); got < 4 {
		t.Fatalf("expected structure preserved and wrapped, got %d lines", got)
	}
}
