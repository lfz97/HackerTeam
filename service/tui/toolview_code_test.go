package tui

import (
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"

	tools "HackerTeam/service/engine/tools"
)

func TestLexerFor(t *testing.T) {
	l1 := lexerFor("x.go", "")
	if l1 == nil || l1.Config() == nil {
		t.Fatalf("want go lexer for .go file")
	}
	if n := l1.Config().Name; n != "Go" && n != "go" {
		t.Errorf(".go lexer name = %q", n)
	}
	if l2 := lexerFor("x.go", ""); l2 != l1 {
		t.Errorf("lexer not memoized")
	}
	l3 := lexerFor("", "package main\nfunc main() {}\n")
	if l3 == nil || l3.Config() == nil {
		t.Fatalf("want analysed lexer for plain name")
	}
}

func TestHighlightCode(t *testing.T) {
	src := "func main() { return 42 }"
	out := highlightCode(src, "x.go", nil)
	if out == src {
		t.Fatalf("want ANSI highlighted output, got plain")
	}
	if got := strings.TrimSpace(ansi.Strip(out)); got != src {
		t.Errorf("content mangled: %q", got)
	}
	if out2 := highlightCode(src, "x.go", nil); out2 != out {
		t.Errorf("non-deterministic output")
	}
	out3 := highlightCode(src, "x.py", nil)
	if out3 == out {
		t.Errorf("lexer not selected by filename")
	}
	bg := highlightCode(src, "x.go", cDiffAddBg)
	if !strings.Contains(bg, "48;2;") {
		t.Errorf("bg not stamped into tokens: %q", bg)
	}
	if ansi.Strip(bg) != ansi.Strip(out) {
		t.Errorf("bg variant changed text content")
	}
}

func TestHighlightCodeConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = highlightCode("var x = 1", "x.go", nil)
			_ = highlightCode("print('hi')", "x.py", nil)
		}(i)
	}
	wg.Wait()
}

func TestCodeBlockLines(t *testing.T) {
	content := strings.Repeat("line\n", 45)
	lines := codeBlockLines("x.go", content, 1, 120)
	if len(lines) != 41 {
		t.Fatalf("want 41 lines, got %d", len(lines))
	}
	if !strings.Contains(ansi.Strip(lines[0]), " 1") {
		t.Errorf("missing line number: %q", lines[0])
	}
	last := ansi.Strip(lines[40])
	if !strings.Contains(last, "45 lines total") || !strings.Contains(last, "showing first 40") {
		t.Errorf("truncation note wrong: %q", last)
	}
	short := codeBlockLines("x.go", strings.Repeat("l\n", 5), 1, 120)
	if len(short) != 5 {
		t.Fatalf("short content should show all lines, got %d", len(short))
	}
	if lines[0] == ansi.Strip(lines[0]) {
		t.Errorf("no syntax highlighting applied")
	}
	shifted := codeBlockLines("x.go", "a\nb\nc\n", 99, 120)
	if len(shifted) != 3 {
		t.Fatalf("want 3 lines, got %d", len(shifted))
	}
	if !strings.HasPrefix(ansi.Strip(shifted[0]), " 99  ") {
		t.Errorf("line 99 alignment wrong: %q", ansi.Strip(shifted[0]))
	}
	if !strings.HasPrefix(ansi.Strip(shifted[2]), "101  ") {
		t.Errorf("line 101 alignment wrong: %q", ansi.Strip(shifted[2]))
	}
}

func TestToolViewWriteFileArgsContentHighlighted(t *testing.T) {
	withMappers(t, map[string]*tools.ParamMapper{
		"write_file": {Name: "write_file", In: []string{"path", "content"}, Out: []string{"wrote"}},
	})
	args := []byte(`{"path":"x.go","content":"func main() {\n\treturn 42\n}\n"}`)
	out := toolView("write_file", args, `{"wrote":"44"}`, 120)
	flat := ansi.Strip(out)
	if !strings.Contains(flat, "func main()") || !strings.Contains(flat, "return 42") {
		t.Errorf("args-side content should be rendered as code block:\n%s", flat)
	}
	if strings.Count(flat, "func main()") != 1 {
		t.Errorf("content duplicated:\n%s", flat)
	}
	if strings.Contains(flat, "content") {
		t.Errorf("scalar content row should be suppressed:\n%s", flat)
	}
	if !strings.Contains(flat, "path") || !strings.Contains(flat, "wrote") {
		t.Errorf("path/wrote rows missing:\n%s", flat)
	}
}

func TestRenderDiffBlockLineNumbers(t *testing.T) {
	diff := "--- a/x.go\n+++ b/x.go\n@@ -10,3 +10,4 @@\n ctx\n-old\n+new\n+new2\n"
	lines := renderDiffBlock(textBlock{text: diff, isDiff: true}, "x.go", 120)
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	flat := ansi.Strip(strings.Join(lines, "\n"))
	for _, noise := range []string{"--- a/x.go", "+++", "@@"} {
		if strings.Contains(flat, noise) {
			t.Errorf("raw diff header leaked: %q\n%s", noise, flat)
		}
	}
	for _, want := range []string{"10", "11", "12"} {
		if !strings.Contains(flat, want) {
			t.Errorf("line number %q missing:\n%s", want, flat)
		}
	}
	if !strings.Contains(flat, "11 - old") || !strings.Contains(flat, "11 + new") {
		t.Errorf("diff content missing:\n%s", flat)
	}
	if strings.Count(strings.Join(lines, "\n"), "\x1b[38;2;") == 0 {
		t.Errorf("no 24-bit color in diff block")
	}
}

func TestRenderDiffBlockHunkGap(t *testing.T) {
	diff := "@@ -1,2 +1,2 @@\n a\n-b\n@@ -10,2 +10,2 @@\n c\n+d\n"
	lines := renderDiffBlock(textBlock{text: diff, isDiff: true}, "x.go", 120)
	flat := ansi.Strip(strings.Join(lines, "\n"))
	if strings.Count(flat, "…") != 1 {
		t.Errorf("want exactly one hunk gap:\n%s", flat)
	}
	if !strings.Contains(flat, "- b") || !strings.Contains(flat, "+ d") {
		t.Errorf("hunk content missing:\n%s", flat)
	}
}

func TestRenderDiffBlockBgStripes(t *testing.T) {
	diff := "--- a/x.go\n+++ b/x.go\n@@ -1,3 +1,3 @@\n ctx line\n-old line\n+new line\n"
	lines := renderDiffBlock(textBlock{text: diff, isDiff: true}, "x.go", 40)
	if len(lines) != 3 {
		t.Fatalf("want 3 lines, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[1], "48;2;58;48;48") {
		t.Errorf("del line missing red stripe: %q", lines[1])
	}
	if !strings.Contains(lines[2], "48;2;48;58;48") {
		t.Errorf("add line missing green stripe: %q", lines[2])
	}
	if strings.Contains(lines[0], "48;2;") {
		t.Errorf("ctx line should carry no background: %q", lines[0])
	}
	for i := 1; i <= 2; i++ {
		if w := ansi.StringWidth(lines[i]); w != 40 {
			t.Errorf("line %d stripe not filled to avail (width %d): %q", i, w, ansi.Strip(lines[i]))
		}
	}
}

func TestRenderDiffBlockStripeWrapKeepsBg(t *testing.T) {
	l := "+" + strings.Repeat("x", 60)
	lines := renderDiffBlock(textBlock{text: l, isDiff: true}, "x.go", 40)
	if len(lines) < 2 {
		t.Fatalf("want wrapped lines, got %d", len(lines))
	}
	for i, ln := range lines {
		if !strings.Contains(ln, "48;2;48;58;48") {
			t.Errorf("line %d lost add bg: %q", i, ln)
		}
		if w := ansi.StringWidth(ln); w != 40 {
			t.Errorf("line %d stripe not filled (width %d)", i, w)
		}
	}
}

func TestRenderDiffBlockTruncationCountsContent(t *testing.T) {
	var b strings.Builder
	b.WriteString("--- a/x.go\n+++ b/x.go\n@@ -1,45 +1,45 @@\n")
	for i := 0; i < 45; i++ {
		b.WriteString(" ctx\n")
	}
	lines := renderDiffBlock(textBlock{text: b.String(), isDiff: true}, "x.go", 120)
	if len(lines) != 41 {
		t.Fatalf("want 41 lines, got %d", len(lines))
	}
	last := ansi.Strip(lines[len(lines)-1])
	if !strings.Contains(last, "45 lines total") {
		t.Errorf("truncation note should count content lines only: %q", last)
	}
}

func TestToolViewWriteFileResultContent(t *testing.T) {
	withMappers(t, map[string]*tools.ParamMapper{
		"write_file": {Name: "write_file", In: []string{"path"}, Out: []string{"wrote"}},
	})
	args := []byte(`{"path":"x.py","content":"print(1)\nprint(2)\n"}`)
	result := `{"wrote":"20"}`
	out := toolView("write_file", args, result, 120)
	flat := ansi.Strip(out)
	if !strings.Contains(flat, "print(1)") || !strings.Contains(flat, "print(2)") {
		t.Errorf("arg content not rendered as code block:\n%s", flat)
	}
	if !strings.Contains(flat, "wrote") || !strings.Contains(flat, "20") {
		t.Errorf("wrote row missing:\n%s", flat)
	}
	if n := strings.Count(flat, "print(1)"); n != 1 {
		t.Errorf("content duplicated (%d occurrences)", n)
	}
}

func TestToolViewBodySectionLines(t *testing.T) {
	withMappers(t, map[string]*tools.ParamMapper{
		"list_dir": {Name: "list_dir", In: []string{"path"}, Out: []string{"files"}},
	})
	out := toolView("list_dir", []byte(`{"path":"/tmp"}`), `{"files":"/home/x"}`, 120)
	lines := strings.Split(out, "\n")
	if strings.HasPrefix(ansi.Strip(lines[0]), "│") {
		t.Errorf("header should not carry section line: %q", lines[0])
	}
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d:\n%s", len(lines), out)
	}
	if !strings.HasPrefix(lines[1], "\x1b[38;2;96;95;107m│") {
		t.Errorf("param line missing dark-gray line: %q", lines[1])
	}
	if strings.Contains(lines[2], "│") {
		t.Errorf("section separator should not carry line: %q", lines[2])
	}
	if !strings.HasPrefix(lines[3], "\x1b[38;2;18;199;143m│") {
		t.Errorf("result line missing soft-green line: %q", lines[3])
	}
}

func TestToolViewReadFileContent(t *testing.T) {
	withMappers(t, map[string]*tools.ParamMapper{
		"read_file": {Name: "read_file", In: []string{"path"}, Out: []string{"length"}},
	})
	result := `{"length":28,"content":"func main() {\n\treturn 42\n}\n"}`
	out := toolView("read_file", []byte(`{"path":"x.go","bytes":1024}`), result, 120)
	flat := ansi.Strip(out)
	if !strings.Contains(flat, "func main()") || !strings.Contains(flat, "return 42") {
		t.Errorf("read content not rendered as code block:\n%s", flat)
	}
	if !strings.Contains(flat, "length") {
		t.Errorf("length row missing:\n%s", flat)
	}
	if strings.Count(flat, "func main()") != 1 {
		t.Errorf("content duplicated (%d)", strings.Count(flat, "func main()"))
	}
}

func TestToolViewReadFileLineModeStartLine(t *testing.T) {
	withMappers(t, map[string]*tools.ParamMapper{
		"read_file": {Name: "read_file", In: []string{"path", "start_line", "limit"}, Out: []string{"start_line", "end_line", "total_lines"}},
	})
	result := `{"start_line":"10","end_line":"12","total_lines":"50","content":"10 | package main\n11 | \n12 | func main() {}\n"}`
	out := toolView("read_file", []byte(`{"path":"x.go","start_line":10,"limit":3}`), result, 120)
	if !strings.Contains(out, "\x1b[38;2;") {
		t.Errorf("read_file: expected ANSI syntax highlighting:\n%q", out)
	}
	flat := ansi.Strip(out)
	if strings.Contains(flat, "10 | ") {
		t.Errorf("read_file: embedded line-number prefix was not stripped:\n%s", flat)
	}
	for _, want := range []string{"10  package main", "11  ", "12  func main() {}"} {
		if !strings.Contains(flat, want) {
			t.Errorf("read_file: missing expected highlighted line %q in:\n%s", want, flat)
		}
	}
}
