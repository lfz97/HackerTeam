package functionTools

// 模型侧体量预算的回归测试：结果经 JSON 序列化后会被放大，ReadFile 的窗口与
// SearchInFile 的匹配列表都按 modeltext.Size 度量设防。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"HackerTeam/service/engine/tools/modeltext"
)

// inlineJSONSize 返回工具结果经 JSON 序列化后的大小，即模型实际收到的字节数。
func inlineJSONSize(t *testing.T, res map[string]string) int {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return len(b)
}

func TestWriteFileNoContentEcho(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")

	res, err := WriteFile(context.Background(), struct {
		Path    string `json:"path" jsonschema:"description=要写入的文件路径。"`
		Content string `json:"content" jsonschema:"description=写入的文件内容"`
		Append  bool   `json:"append" jsonschema:"description=是否启用追加模式，默认为false即全文覆盖，如果为true则在文件末尾追加写入。"`
	}{
		Path:    path,
		Content: "hello world",
	})
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if res["wrote"] != "11" {
		t.Fatalf("wrote = %q, want 11", res["wrote"])
	}
	if _, ok := res["content"]; ok {
		t.Fatal("WriteFile should not echo content in result")
	}
	if _, ok := res["Content"]; ok {
		t.Fatal("WriteFile should not echo Content in result")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "hello world" {
		t.Fatalf("file content = %q, err = %v", string(got), err)
	}
}

// 请求超大窗口时页体量按序列化后大小收缩到预算内；nextOffset 保持分页语义，数据不丢。
func TestReadFileShrinksWindowToBudget(t *testing.T) {
	dir := t.TempDir()

	// 64KB 的 'a'：序列化 1:1，64KB 窗口恰好超限 2 字节（引号），减半到 32KB。
	text := make([]byte, modeltext.MaxInlineBytes)
	for i := range text {
		text[i] = 'a'
	}
	textPath := filepath.Join(dir, "text.txt")
	if err := os.WriteFile(textPath, text, 0644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile(context.Background(), readFileRequest{Path: textPath, Bytes: 1 << 20})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if size := inlineJSONSize(t, res); size > modeltext.MaxInlineBytes+64 {
		t.Fatalf("text page serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
	}
	if res["length"] == strconv.Itoa(modeltext.MaxInlineBytes) {
		t.Fatal("window should have been shrunk for the over-budget page")
	}

	// 分页语义：从 nextOffset 连续续读（trim 掉的截断字节下一页补回）直至 EOF，
	// 每一页都在预算内、页偏移严格前进。
	binPath := filepath.Join(dir, "bin.dat")
	bin := make([]byte, 16<<10)
	for i := range bin {
		bin[i] = 0xFF
	}
	if err := os.WriteFile(binPath, bin, 0644); err != nil {
		t.Fatal(err)
	}
	offset := 0
	prevNext := -1
	for page := 0; ; page++ {
		if page > 10 {
			t.Fatal("pagination did not reach EOF within 10 pages")
		}
		res2, err := ReadFile(context.Background(), readFileRequest{Path: binPath, Bytes: modeltext.MaxInlineBytes, Offset: offset})
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if size := inlineJSONSize(t, res2); size > modeltext.MaxInlineBytes+64 {
			t.Fatalf("binary page serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
		}
		if n, _ := strconv.Atoi(res2["length"]); n >= modeltext.MaxInlineBytes {
			t.Fatalf("binary page should be far smaller than the window, got %d bytes", n)
		}
		next, _ := strconv.Atoi(res2["nextOffset"])
		if next <= prevNext {
			t.Fatalf("nextOffset did not advance: %d after %d", next, prevNext)
		}
		prevNext = next
		if res2["eof"] == "true" {
			if next != len(bin) {
				t.Fatalf("EOF at nextOffset %d, want %d", next, len(bin))
			}
			break
		}
		offset = next
	}
}

func TestReadFileLineMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, fmt.Sprintf("line %d content", i))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := ReadFile(context.Background(), readFileRequest{Path: path})
	if err != nil {
		t.Fatalf("ReadFile default: %v", err)
	}
	if res["startLine"] != "1" || res["endLine"] != "12" || res["totalLines"] != "12" || res["eof"] != "true" {
		t.Fatalf("unexpected metadata: %#v", res)
	}
	if !strings.Contains(res["content"], " 1 | line 1 content\n") || !strings.Contains(res["content"], "12 | line 12 content") {
		t.Fatalf("unexpected numbered content:\n%s", res["content"])
	}

	resRange, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 9, EndLine: 11})
	if err != nil {
		t.Fatalf("ReadFile range: %v", err)
	}
	if resRange["startLine"] != "9" || resRange["endLine"] != "11" || resRange["eof"] != "false" || resRange["nextLine"] != "12" {
		t.Fatalf("unexpected range metadata: %#v", resRange)
	}
	wantRange := " 9 | line 9 content\n10 | line 10 content\n11 | line 11 content"
	if resRange["content"] != wantRange {
		t.Fatalf("content = %q, want %q", resRange["content"], wantRange)
	}

	resPast, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 20})
	if err != nil {
		t.Fatalf("ReadFile past EOF: %v", err)
	}
	if resPast["endLine"] != "0" || resPast["eof"] != "true" || resPast["content"] != "" || resPast["note"] == "" {
		t.Fatalf("unexpected past-EOF result: %#v", resPast)
	}

	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 1, Offset: 10}); err == nil {
		t.Fatal("expected error when combining startLine and offset")
	}
	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 5, EndLine: 3}); err == nil {
		t.Fatal("expected error when endLine < startLine")
	}
}

func TestReadFileLineModeBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	var sb strings.Builder
	for i := 1; i <= 2000; i++ {
		fmt.Fprintf(&sb, "line %04d: %s\n", i, strings.Repeat("x", 80))
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 1})
	if err != nil {
		t.Fatalf("ReadFile big: %v", err)
	}
	if size := inlineJSONSize(t, res); size > modeltext.MaxInlineBytes {
		t.Fatalf("line mode exceeded 64KB budget: %d", size)
	}
	if res["eof"] != "false" || res["nextLine"] == "" || res["note"] == "" {
		t.Fatalf("expected truncated pagination metadata, got %#v", res)
	}
	nextLine, _ := strconv.Atoi(res["nextLine"])
	endLine, _ := strconv.Atoi(res["endLine"])
	if nextLine != endLine+1 {
		t.Fatalf("nextLine %d != endLine+1 (%d)", nextLine, endLine+1)
	}

	oneLinePath := filepath.Join(dir, "oneline.txt")
	if err := os.WriteFile(oneLinePath, []byte(strings.Repeat("y", modeltext.MaxInlineBytes*2)), 0644); err != nil {
		t.Fatal(err)
	}
	resOne, err := ReadFile(context.Background(), readFileRequest{Path: oneLinePath})
	if err != nil {
		t.Fatalf("ReadFile one big line: %v", err)
	}
	if size := inlineJSONSize(t, resOne); size > modeltext.MaxInlineBytes {
		t.Fatalf("single-line truncation exceeded 64KB budget: %d", size)
	}
	if resOne["eof"] != "false" || resOne["note"] == "" {
		t.Fatalf("expected note and eof=false for truncated single line, got %#v", resOne)
	}
}

// 匹配列表超预算时截断，并附 truncated/totalMatches/note。
func TestSearchInFileTruncatesToBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "many.txt")
	// 2000 行 "match"：每条匹配序列化后 ~60 字节，总量远超 64KB 预算；
	// 首行放一个唯一的 token 供「少量匹配」用例使用。
	content := "unique first line\n"
	for i := 0; i < 2000; i++ {
		content += "match something\n"
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	res, err := SearchInFile(context.Background(), searchInFileRequest{Path: path, Regex: "match"})
	if err != nil {
		t.Fatalf("SearchInFile: %v", err)
	}
	if size := inlineJSONSize(t, res); size > modeltext.MaxInlineBytes {
		t.Fatalf("search result serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
	}
	if res["truncated"] != "true" {
		t.Fatal("expected truncated = true")
	}
	if total, _ := strconv.Atoi(res["totalMatches"]); total != 2000 {
		t.Fatalf("totalMatches = %q, want 2000", res["totalMatches"])
	}

	// 少量匹配不受影响：无 truncated 标记，且返回完整匹配行。
	res2, err := SearchInFile(context.Background(), searchInFileRequest{Path: path, Regex: "unique"})
	if err != nil {
		t.Fatalf("SearchInFile: %v", err)
	}
	if _, ok := res2["truncated"]; ok {
		t.Fatal("small result should not be truncated")
	}
	var info matchInfo
	if err := json.Unmarshal([]byte(res2["0"]), &info); err != nil {
		t.Fatalf("unmarshal matchInfo: %v", err)
	}
	if info.MatchContent != "unique first line" {
		t.Fatalf("match_content = %q, want full line %q", info.MatchContent, "unique first line")
	}
}

func TestGrepDirectoryGlobAndContext(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("main.go", []byte("line1\nline2\nneedle one\nline4\nneedle two\nline6\nline7\nline8\nneedle three\nline10\n"))
	mustWrite("sub/util.go", []byte("package sub\nfunc needleHelper() {}\n"))
	mustWrite("sub/readme.md", []byte("needle in markdown\n"))
	mustWrite(".git/config", []byte("needle in git\n"))
	mustWrite("node_modules/pkg/index.js", []byte("needle in node_modules\n"))
	mustWrite("bin.dat", []byte("needle\x00binary"))

	res, err := SearchInFile(context.Background(), searchInFileRequest{Path: dir, Regex: "needle"})
	if err != nil {
		t.Fatalf("Grep dir: %v", err)
	}
	var gotPaths []string
	for i := 0; ; i++ {
		raw, ok := res[strconv.Itoa(i)]
		if !ok {
			break
		}
		var info matchInfo
		if err := json.Unmarshal([]byte(raw), &info); err != nil {
			t.Fatal(err)
		}
		gotPaths = append(gotPaths, filepath.ToSlash(strings.TrimPrefix(info.Path, dir+string(os.PathSeparator))))
	}
	wantPaths := []string{"main.go", "main.go", "main.go", "sub/readme.md", "sub/util.go"}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("dir grep paths = %v, want %v", gotPaths, wantPaths)
	}

	resCtx, err := SearchInFile(context.Background(), searchInFileRequest{
		Path:    dir,
		Regex:   "needle",
		Glob:    "*.go",
		Context: 1,
	})
	if err != nil {
		t.Fatalf("Grep glob+context: %v", err)
	}
	if _, ok := resCtx["3"]; ok {
		t.Fatalf("expected 3 merged windows (keys 0,1,2), got extra key 3: %#v", resCtx)
	}
	var m0, m1, m2 matchInfo
	_ = json.Unmarshal([]byte(resCtx["0"]), &m0)
	_ = json.Unmarshal([]byte(resCtx["1"]), &m1)
	_ = json.Unmarshal([]byte(resCtx["2"]), &m2)
	if m0.StartlineNum != 2 || m0.EndlineNum != 6 {
		t.Fatalf("merged window m0 = %d..%d, want 2..6", m0.StartlineNum, m0.EndlineNum)
	}
	if m1.StartlineNum != 8 || m1.EndlineNum != 10 {
		t.Fatalf("window m1 = %d..%d, want 8..10", m1.StartlineNum, m1.EndlineNum)
	}
	if filepath.Base(m2.Path) != "util.go" || m2.StartlineNum != 1 || m2.EndlineNum != 2 {
		t.Fatalf("window m2 = %+v, want util.go 1..2", m2)
	}
}

func TestGlobDoublestarAndExclusions(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		"a.go",
		"b.md",
		"sub/c.go",
		"sub/deep/d.go",
		"sub/deep/e.ts",
		".git/HEAD",
		".git/objects/x.go",
		"node_modules/pkg/f.go",
	} {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	runGlob := func(pattern string) []string {
		t.Helper()
		res, err := Glob(context.Background(), globRequest{Pattern: pattern, Root: dir})
		if err != nil {
			t.Fatalf("Glob(%q): %v", pattern, err)
		}
		var raw []string
		if err := json.Unmarshal([]byte(res["matches"]), &raw); err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(raw))
		for i, p := range raw {
			rel, _ := filepath.Rel(dir, p)
			out[i] = filepath.ToSlash(rel)
		}
		return out
	}

	if got := runGlob("*.go"); !reflect.DeepEqual(got, []string{"a.go"}) {
		t.Fatalf("Glob *.go = %v, want [a.go]", got)
	}
	if got := runGlob("**/*.go"); !reflect.DeepEqual(got, []string{"a.go", "sub/c.go", "sub/deep/d.go"}) {
		t.Fatalf("Glob **/*.go = %v, want [a.go sub/c.go sub/deep/d.go]", got)
	}
	if got := runGlob("**/*.{md,ts}"); !reflect.DeepEqual(got, []string{"b.md", "sub/deep/e.ts"}) {
		t.Fatalf("Glob **/*.{md,ts} = %v, want [b.md sub/deep/e.ts]", got)
	}
	if _, err := Glob(context.Background(), globRequest{Pattern: "", Root: dir}); err == nil {
		t.Fatal("expected error for empty pattern")
	}
	if _, err := Glob(context.Background(), globRequest{Pattern: "[unclosed", Root: dir}); err == nil {
		t.Fatal("expected error for invalid glob pattern")
	}
}
