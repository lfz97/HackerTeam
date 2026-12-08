package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestRecalcComponentSizeKeepsBottomFollow(t *testing.T) {
	tu := NewTui(&fakeView{})
	ta, _ := NewPrettyTextArea(90, 1, 0)
	tu.ta = ta
	tu.width, tu.height = 100, 24
	tu.recalcComponentSize()

	tu.vp.SetContent(strings.Repeat("line\n", 200))
	tu.vp.GotoBottom()
	if !tu.vp.AtBottom() {
		t.Fatalf("precondition: viewport not at bottom")
	}

	tu.todoText = strings.Repeat("[TODO] item\n", 8)
	tu.recalcComponentSize()
	if !tu.vp.AtBottom() {
		t.Fatalf("viewport lost bottom follow after todo bar shrank it (offset=%d)", tu.vp.YOffset())
	}
}

func TestRecalcComponentSizeShrinksToContentAndCapsAtAvailable(t *testing.T) {
	tu := NewTui(&fakeView{})
	ta, _ := NewPrettyTextArea(90, 1, 0)
	tu.ta = ta
	tu.width, tu.height = 100, 30

	tu.recalcComponentSize()
	if got := tu.vp.Height(); got != 1 {
		t.Fatalf("empty viewport height = %d, want 1", got)
	}

	tu.applyViewText("\nline1\nline2\nline3\nline4\nline5")
	tu.recalcComponentSize()
	if got := tu.vp.Height(); got != 7 {
		t.Fatalf("banner viewport height = %d, want 7 (6 content lines + 1 gap)", got)
	}
	if !tu.vp.AtBottom() || tu.vp.YOffset() != 0 {
		t.Fatalf("banner state broken: atBottom=%v yOffset=%d", tu.vp.AtBottom(), tu.vp.YOffset())
	}

	tu.applyViewText(strings.Repeat("msg\n", 40))
	tu.recalcComponentSize()
	if got := tu.vp.Height(); got != 26 {
		t.Fatalf("full viewport height = %d, want 26", got)
	}
	if !tu.vp.AtBottom() {
		t.Fatalf("full viewport lost bottom follow (offset=%d)", tu.vp.YOffset())
	}

	tu.applyViewText("")
	tu.recalcComponentSize()
	if got := tu.vp.Height(); got != 1 {
		t.Fatalf("cleared viewport height = %d, want 1", got)
	}
	if screenH := strings.Count(tu.draw(), "\n") + 1; screenH != 30 {
		t.Fatalf("full rendered frame height = %d, want 30", screenH)
	}
}

func TestRecalcPaddingFullWidth(t *testing.T) {
	cases := []struct {
		width  int
		wantCW int
	}{
		{100, 96},
		{170, 166},
		{184, 180},
		{240, 236},
		{241, 237},
		{300, 296},
	}
	for _, c := range cases {
		tt := &TUI{leftPadding: 2, rightPadding: 2}
		tt.width = c.width
		tt.recalcPadding()
		if tt.leftPadding != 2 || tt.rightPadding != 2 {
			t.Errorf("width=%d: paddings=(%d,%d), want (2,2)",
				c.width, tt.leftPadding, tt.rightPadding)
		}
		if got := tt.componentWidth(); got != c.wantCW {
			t.Errorf("width=%d: componentWidth=%d, want %d", c.width, got, c.wantCW)
		}
	}
}

func TestFullWidthRendering(t *testing.T) {
	const fullW = 236

	longSentence := strings.Repeat("alpha beta gamma delta ", 16)
	for name, rendered := range map[string]string{
		"thinking":      renderThinking(longSentence, fullW),
		"warn":          warnView(longSentence, fullW),
		"error":         errView(longSentence, fullW),
		"summary":       summaryView(longSentence, fullW),
		"body":          renderBody(longSentence, fullW),
		"user":          userBlock(longSentence, fullW),
		"fatal_success": renderFatal(longSentence, "success", fullW),
		"fatal_error":   renderFatal(longSentence, "error", fullW),
		"fatal_plain":   renderFatal(longSentence, "", fullW),
	} {
		maxW := 0
		for _, ln := range strings.Split(rendered, "\n") {
			lw := ansi.StringWidth(ln)
			if lw > maxW {
				maxW = lw
			}
			if lw > fullW {
				t.Errorf("%s line width = %d > %d: %q", name, lw, fullW, ansi.Strip(ln))
			}
		}
		if maxW <= 180 {
			t.Errorf("%s did not utilize full width beyond 180 cols (max width=%d)", name, maxW)
		}
	}

	longCodeLine := "var longIdentifier = \"" + strings.Repeat("x", 180) + "\""
	wideFence := "```go\n" + longCodeLine + "\n```"
	bodyOut := renderBody(wideFence, fullW)
	maxBodyW := 0
	for _, ln := range strings.Split(bodyOut, "\n") {
		lw := ansi.StringWidth(ln)
		if lw > maxBodyW {
			maxBodyW = lw
		}
		if lw > fullW {
			t.Errorf("wide renderBody line width = %d > %d: %q", lw, fullW, ansi.Strip(ln))
		}
	}
	if maxBodyW <= 180 {
		t.Errorf("wide fenced renderBody did not expand beyond 180 cols (max width=%d)", maxBodyW)
	}

	out := toolView("read_file", []byte(`{"path":"x.go"}`), `{"content":`+`"`+strings.ReplaceAll(longCodeLine, `"`, `\"`)+`"}`, fullW)
	if strings.Contains(ansi.Strip(out), "…") {
		t.Errorf("203-col code line should not truncate at w=%d:\n%s", fullW, ansi.Strip(out))
	}

	fake := &fakeView{records: []string{
		`{"type":"message","msg":{"role":"assistant","content":"` + longSentence + `"}}`,
	}}
	tu := NewTui(fake)
	tu.pull.width = fullW
	view, _ := tu.composeView(tu.pull)
	maxComposeW := 0
	for _, ln := range strings.Split(view, "\n") {
		lw := ansi.StringWidth(ln)
		if lw > maxComposeW {
			maxComposeW = lw
		}
		if lw > fullW {
			t.Errorf("composeView line width = %d > %d: %q", lw, fullW, ansi.Strip(ln))
		}
	}
	if maxComposeW <= 180 {
		t.Errorf("composeView did not expand beyond 180 cols (max width=%d)", maxComposeW)
	}
}

func TestComposeHintFitsWidth(t *testing.T) {
	for _, w := range []int{120, 80, 71, 70, 60, 52, 51, 40, 24, 20, 0} {
		for _, running := range []bool{false, true} {
			h := ansi.Strip(composeHint(running, w))
			limit := max(1, w-hintSpinnerW)
			if got := ansi.StringWidth(h); got > limit {
				t.Errorf("w=%d running=%v: hint width %d > %d: %q", w, running, got, limit, h)
			}
			if h == "" {
				t.Errorf("w=%d running=%v: empty hint", w, running)
			}
		}
	}
}
