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
		Path    string `json:"Path" jsonschema:"description=Path of the file to write."`
		Content string `json:"Content" jsonschema:"description=Content to write into the file."`
		Append  bool   `json:"Append" jsonschema:"description=Enable append mode. Defaults to false which overwrites the whole file; true appends to the end of the file."`
	}{
		Path:    path,
		Content: "hello world",
	})
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if res["BytesWritten"] != "11" {
		t.Fatalf("BytesWritten = %q, want 11", res["BytesWritten"])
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

// 请求超大窗口时页体量按序列化后大小收缩到预算内；NextOffset 保持分页语义，数据不丢。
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
	if res["ReadLength"] == strconv.Itoa(modeltext.MaxInlineBytes) {
		t.Fatal("window should have been shrunk for the over-budget page")
	}

	// 分页语义：从 NextOffset 连续续读（trim 掉的截断字节下一页补回）直至 EOF，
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
		if n, _ := strconv.Atoi(res2["ReadLength"]); n >= modeltext.MaxInlineBytes {
			t.Fatalf("binary page should be far smaller than the window, got %d bytes", n)
		}
		next, _ := strconv.Atoi(res2["NextOffset"])
		if next <= prevNext {
			t.Fatalf("NextOffset did not advance: %d after %d", next, prevNext)
		}
		prevNext = next
		if res2["EOF"] == "true" {
			if next != len(bin) {
				t.Fatalf("EOF at NextOffset %d, want %d", next, len(bin))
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

	// 1) 默认模式（无 StartLine/EndLine/Offset/Bytes）走带行号整文件读取
	res, err := ReadFile(context.Background(), readFileRequest{Path: path})
	if err != nil {
		t.Fatalf("ReadFile default: %v", err)
	}
	if res["StartLine"] != "1" || res["EndLine"] != "12" || res["TotalLines"] != "12" || res["EOF"] != "true" {
		t.Fatalf("unexpected metadata: %#v", res)
	}
	if !strings.Contains(res["Content"], " 1 | line 1 content\n") || !strings.Contains(res["Content"], "12 | line 12 content") {
		t.Fatalf("unexpected numbered content:\n%s", res["Content"])
	}

	// 2) StartLine/EndLine 1-based 闭区间 [9, 11]
	resRange, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 9, EndLine: 11})
	if err != nil {
		t.Fatalf("ReadFile range: %v", err)
	}
	if resRange["StartLine"] != "9" || resRange["EndLine"] != "11" || resRange["EOF"] != "false" || resRange["NextLine"] != "12" {
		t.Fatalf("unexpected range metadata: %#v", resRange)
	}
	wantRange := " 9 | line 9 content\n10 | line 10 content\n11 | line 11 content"
	if resRange["Content"] != wantRange {
		t.Fatalf("Content = %q, want %q", resRange["Content"], wantRange)
	}

	// 3) 越过 EOF 的 StartLine
	resPast, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 20})
	if err != nil {
		t.Fatalf("ReadFile past EOF: %v", err)
	}
	if resPast["EndLine"] != "0" || resPast["EOF"] != "true" || resPast["Content"] != "" || resPast["Note"] == "" {
		t.Fatalf("unexpected past-EOF result: %#v", resPast)
	}

	// 4) 参数校验：禁止混用行模式与字节模式，且 EndLine >= StartLine
	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 1, Offset: 10}); err == nil {
		t.Fatal("expected error when combining StartLine and Offset")
	}
	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 5, EndLine: 3}); err == nil {
		t.Fatal("expected error when EndLine < StartLine")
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
	if res["EOF"] != "false" || res["NextLine"] == "" || res["Note"] == "" {
		t.Fatalf("expected truncated pagination metadata, got %#v", res)
	}
	nextLine, _ := strconv.Atoi(res["NextLine"])
	endLine, _ := strconv.Atoi(res["EndLine"])
	if nextLine != endLine+1 {
		t.Fatalf("NextLine %d != EndLine+1 (%d)", nextLine, endLine+1)
	}

	// 单行本身超过 64KB 时也能安全截断在预算内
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
	if resOne["EOF"] != "false" || resOne["Note"] == "" {
		t.Fatalf("expected Note and EOF=false for truncated single line, got %#v", resOne)
	}
}

// 匹配列表超预算时截断，并附 Truncated/TotalMatches/Note。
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
	if res["Truncated"] != "true" {
		t.Fatal("expected Truncated = true")
	}
	if total, _ := strconv.Atoi(res["TotalMatches"]); total != 2000 {
		t.Fatalf("TotalMatches = %q, want 2000", res["TotalMatches"])
	}

	// 少量匹配不受影响：无 Truncated 标记，且返回完整匹配行。
	res2, err := SearchInFile(context.Background(), searchInFileRequest{Path: path, Regex: "unique"})
	if err != nil {
		t.Fatalf("SearchInFile: %v", err)
	}
	if _, ok := res2["Truncated"]; ok {
		t.Fatal("small result should not be truncated")
	}
	var info matchInfo
	if err := json.Unmarshal([]byte(res2["0"]), &info); err != nil {
		t.Fatalf("unmarshal matchInfo: %v", err)
	}
	if info.MatchContent != "unique first line" {
		t.Fatalf("MatchContent = %q, want full line %q", info.MatchContent, "unique first line")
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

	// 1) 目录递归：跳过 .git、node_modules、二进制文件，返回完整匹配行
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

	// 2) Glob 过滤 + Context 上下文窗口合并：
	// main.go 第 3 行和第 5 行在 Context=1 下窗口 [2..4] 和 [4..6] 重叠，合并为 [2..6]；
	// 第 9 行窗口 [8..10] 独立；sub/util.go 第 2 行窗口 [1..3]（钳位到 [1..2]）。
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
		if err := json.Unmarshal([]byte(res["Matches"]), &raw); err != nil {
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
		t.Fatal("expected error for empty Pattern")
	}
	if _, err := Glob(context.Background(), globRequest{Pattern: "[unclosed", Root: dir}); err == nil {
		t.Fatal("expected error for invalid glob pattern")
	}
}

func TestReadFileShortEscapedAndBinaryGuards(t *testing.T) {
	dir := t.TempDir()

	// 1) 65536 个空行：验证增量预算与二分收缩不会退化为 O(N^2) 重格式化，且严格在 64KB 预算内。
	emptyLinesPath := filepath.Join(dir, "emptylines.txt")
	if err := os.WriteFile(emptyLinesPath, []byte(strings.Repeat("\n", modeltext.MaxInlineBytes)), 0644); err != nil {
		t.Fatal(err)
	}
	resEmpty, err := ReadFile(context.Background(), readFileRequest{Path: emptyLinesPath})
	if err != nil {
		t.Fatalf("ReadFile empty lines: %v", err)
	}
	if size := inlineJSONSize(t, resEmpty); size > modeltext.MaxInlineBytes {
		t.Fatalf("empty-lines page serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
	}
	if resEmpty["EOF"] != "false" || resEmpty["TotalLines"] != strconv.Itoa(modeltext.MaxInlineBytes) {
		t.Fatalf("unexpected empty-lines metadata: TotalLines=%q EOF=%q", resEmpty["TotalLines"], resEmpty["EOF"])
	}

	// 2) 含大量 JSON 转义膨胀字符（< > & 序列化为 \u003c 等 6 倍膨胀）的短行文件：严格不超 64KB。
	escapedPath := filepath.Join(dir, "escaped.html")
	if err := os.WriteFile(escapedPath, []byte(strings.Repeat("<div>&amp;</div>\n", 4000)), 0644); err != nil {
		t.Fatal(err)
	}
	resEsc, err := ReadFile(context.Background(), readFileRequest{Path: escapedPath})
	if err != nil {
		t.Fatalf("ReadFile escaped lines: %v", err)
	}
	if size := inlineJSONSize(t, resEsc); size > modeltext.MaxInlineBytes {
		t.Fatalf("escaped-lines page serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
	}

	// 3) 二进制文件在默认行模式下直接报错提示改用 Offset/Bytes 或 view，避免乱码或无换行大块内存占用。
	binPath := filepath.Join(dir, "sample.bin")
	if err := os.WriteFile(binPath, []byte("header\x00\x01\x02binary"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(context.Background(), readFileRequest{Path: binPath}); err == nil {
		t.Fatal("expected error when reading binary file in line mode")
	}
}

func TestGlobBudgetAndSymlinkSafety(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	// 5500 个短路径：双层 JSON 序列化会转义所有内层双引号与路径分隔符，验证外层总字节严格 <= 64KB。
	for i := 0; i < 5500; i++ {
		p := filepath.Join(sub, fmt.Sprintf("f%04d.go", i))
		if err := os.WriteFile(p, []byte("package pkg\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// 指向目录的循环符号链接与悬空符号链接不得混入结果或引发死循环
	_ = os.Symlink(dir, filepath.Join(sub, "loop.go"))
	_ = os.Symlink(filepath.Join(dir, "missing"), filepath.Join(sub, "dangling.go"))

	res, err := Glob(context.Background(), globRequest{Pattern: "**/*.go", Root: dir})
	if err != nil {
		t.Fatalf("Glob budget test: %v", err)
	}
	if size := inlineJSONSize(t, res); size > modeltext.MaxInlineBytes {
		t.Fatalf("Glob serialized to %d bytes, over budget %d", size, modeltext.MaxInlineBytes)
	}
	if res["Truncated"] != "true" || res["TotalMatches"] != "5500" {
		t.Fatalf("expected Truncated=true and TotalMatches=5500, got Truncated=%q TotalMatches=%q", res["Truncated"], res["TotalMatches"])
	}

	// 已取消的 context 立即返回错误
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Glob(canceledCtx, globRequest{Pattern: "**/*.go", Root: dir}); err == nil {
		t.Fatal("expected error for canceled context in Glob")
	}
	if _, err := SearchInFile(canceledCtx, searchInFileRequest{Path: dir, Regex: "package"}); err == nil {
		t.Fatal("expected error for canceled context in Grep")
	}
}
