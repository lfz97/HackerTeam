package functionTools

// 模型侧体量预算的回归测试：结果经 JSON 序列化后会被放大，ReadFile 的窗口与
// Grep 的匹配列表都按 modeltext.Size 度量设防。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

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

func TestReadFileLineModeWithLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, fmt.Sprintf("line %d content", i))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// 1) 默认模式（无参数）走带行号整文件读取
	res, err := ReadFile(context.Background(), readFileRequest{Path: path})
	if err != nil {
		t.Fatalf("ReadFile default: %v", err)
	}
	if res["start_line"] != "1" || res["end_line"] != "12" || res["total_lines"] != "12" || res["eof"] != "true" {
		t.Fatalf("unexpected metadata: %#v", res)
	}
	if !strings.Contains(res["content"], " 1 | line 1 content\n") || !strings.Contains(res["content"], "12 | line 12 content") {
		t.Fatalf("unexpected numbered content:\n%s", res["content"])
	}

	// 2) start_line + limit（从第 9 行起读 3 行 -> [9..11]）
	resLimit, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 9, Limit: 3})
	if err != nil {
		t.Fatalf("ReadFile limit: %v", err)
	}
	if resLimit["start_line"] != "9" || resLimit["end_line"] != "11" || resLimit["eof"] != "false" || resLimit["next_line"] != "12" {
		t.Fatalf("unexpected limit metadata: %#v", resLimit)
	}
	wantLimit := " 9 | line 9 content\n10 | line 10 content\n11 | line 11 content"
	if resLimit["content"] != wantLimit {
		t.Fatalf("content = %q, want %q", resLimit["content"], wantLimit)
	}

	// 3) limit 超出文件末尾时 eof=true，无 next_line
	resTail, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 10, Limit: 10})
	if err != nil {
		t.Fatalf("ReadFile tail: %v", err)
	}
	if resTail["end_line"] != "12" || resTail["eof"] != "true" || resTail["next_line"] != "" {
		t.Fatalf("unexpected tail metadata: %#v", resTail)
	}

	// 4) start_line 越过 EOF
	resPast, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 20})
	if err != nil {
		t.Fatalf("ReadFile past EOF: %v", err)
	}
	if resPast["end_line"] != "0" || resPast["eof"] != "true" || resPast["content"] != "" || resPast["note"] == "" {
		t.Fatalf("unexpected past-EOF result: %#v", resPast)
	}

	// 5) 禁止混用行模式与字节模式
	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, StartLine: 1, Offset: 10}); err == nil {
		t.Fatal("expected error when combining start_line and offset")
	}
	if _, err := ReadFile(context.Background(), readFileRequest{Path: path, Limit: 5, Bytes: 100}); err == nil {
		t.Fatal("expected error when combining limit and bytes")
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
	if res["eof"] != "false" || res["next_line"] == "" || res["note"] == "" {
		t.Fatalf("expected truncated pagination metadata, got %#v", res)
	}
	nextLine, _ := strconv.Atoi(res["next_line"])
	endLine, _ := strconv.Atoi(res["end_line"])
	if nextLine != endLine+1 {
		t.Fatalf("next_line %d != end_line+1 (%d)", nextLine, endLine+1)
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
	if resOne["eof"] != "false" || resOne["note"] == "" {
		t.Fatalf("expected note and eof=false for truncated single line, got %#v", resOne)
	}
}

// 匹配列表超预算时截断，并附 truncated/totalMatches/note；单条返回完整行与超长行居中截断。
func TestGrepTruncatesToBudget(t *testing.T) {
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
	res, err := Grep(context.Background(), grepRequest{Path: path, Regex: "match"})
	if err != nil {
		t.Fatalf("Grep: %v", err)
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

	// 少量匹配不受影响：无 truncated 标记，且返回完整行内容。
	res2, err := Grep(context.Background(), grepRequest{Path: path, Regex: "unique"})
	if err != nil {
		t.Fatalf("Grep: %v", err)
	}
	if _, ok := res2["truncated"]; ok {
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

func TestGrepFullLineAndLongLineTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "long.txt")

	// 第 1 行：普通代码行（含 CRLF 和同行的两次命中，应合并为 1 条完整行）
	// 第 2 行：超长压缩单行（左侧 1200 个中文 rune，中间 NEEDLE，右侧 1200 个英文 rune）
	// 第 3 行：同一超长行远端第二个命中 FAR_HIT 应保留各自局部上下文
	line1 := "prefix foo middle foo suffix\r\n"
	longLeft := strings.Repeat("字", 1200)
	longRight := strings.Repeat("b", 1200)
	longMid := strings.Repeat("c", 5000)
	line2 := longLeft + "NEEDLE" + longRight + longMid + "FAR_HIT" + strings.Repeat("d", 1200) + "\n"
	if err := os.WriteFile(path, []byte(line1+line2), 0644); err != nil {
		t.Fatal(err)
	}

	// 同行多次命中去重并返回完整行（剥掉 \r）
	resDup, err := Grep(context.Background(), grepRequest{Path: path, Regex: "foo"})
	if err != nil {
		t.Fatalf("Grep foo: %v", err)
	}
	if _, extra := resDup["1"]; extra {
		t.Fatalf("expected same-line matches deduplicated into 1 entry, got %#v", resDup)
	}
	var info1 matchInfo
	if err := json.Unmarshal([]byte(resDup["0"]), &info1); err != nil {
		t.Fatal(err)
	}
	if info1.StartlineNum != 1 || info1.EndlineNum != 1 || info1.MatchContent != "prefix foo middle foo suffix" {
		t.Fatalf("unexpected line1 match: %+v", info1)
	}

	// 超长单行：向前后有界寻找 \n，超出 rune 界限按 rune 边界截断并带 '…'，匹配文本本身保留完整且合法 UTF-8
	resLong, err := Grep(context.Background(), grepRequest{Path: path, Regex: "NEEDLE|FAR_HIT"})
	if err != nil {
		t.Fatalf("Grep long: %v", err)
	}
	if _, ok := resLong["0"]; !ok {
		t.Fatalf("missing match 0: %#v", resLong)
	}
	if _, ok := resLong["1"]; !ok {
		t.Fatalf("expected distant match on same minified line to be preserved: %#v", resLong)
	}
	var m0, m1 matchInfo
	_ = json.Unmarshal([]byte(resLong["0"]), &m0)
	_ = json.Unmarshal([]byte(resLong["1"]), &m1)
	if !strings.HasPrefix(m0.MatchContent, "…") || !strings.HasSuffix(m0.MatchContent, "…") || !strings.Contains(m0.MatchContent, "NEEDLE") {
		t.Fatalf("unexpected NEEDLE snippet: len=%d prefix=%q suffix=%q",
			len(m0.MatchContent), m0.MatchContent[:min(20, len(m0.MatchContent))], m0.MatchContent[max(0, len(m0.MatchContent)-20):])
	}
	if !utf8.ValidString(m0.MatchContent) {
		t.Fatalf("NEEDLE snippet split a UTF-8 rune: %q", m0.MatchContent)
	}
	if !strings.Contains(m1.MatchContent, "FAR_HIT") || !strings.HasPrefix(m1.MatchContent, "…") || !strings.HasSuffix(m1.MatchContent, "…") {
		t.Fatalf("unexpected FAR_HIT snippet: %q", m1.MatchContent)
	}
}

func TestEditAndDiffErrorsMatchSchemaFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dup.txt")
	if err := os.WriteFile(path, []byte("alpha\nalpha\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := EditFile(context.Background(), struct {
		Path       string `json:"path" jsonschema:"description=要编辑的文件路径。"`
		Old        string `json:"old" jsonschema:"description=要替换的旧内容。"`
		New        string `json:"new" jsonschema:"description=要替换的新内容。"`
		ReplaceAll bool   `json:"replace_all" jsonschema:"description=是否替换文件中所有匹配的字符串，默认为false仅允许唯一匹配（多处匹配会报错）。设置为true则全量替换。"`
	}{Path: path, Old: "alpha", New: "beta"}); err == nil || !strings.Contains(err.Error(), "`replace_all`") {
		t.Fatalf("expected error referencing `replace_all`, got %v", err)
	}
	if _, err := DiffFiles(context.Background(), struct {
		Src string `json:"src" jsonschema:"description=要比较的第一个文件路径。"`
		Dst string `json:"dst" jsonschema:"description=要比较的第二个文件路径。"`
	}{}); err == nil || !strings.Contains(err.Error(), "`src`") || !strings.Contains(err.Error(), "`dst`") {
		t.Fatalf("expected error referencing `src` and `dst`, got %v", err)
	}
}

func TestRegisteredFunctionToolNamesSnakeCase(t *testing.T) {
	want := map[string]bool{
		"write_file":  true,
		"read_file":   true,
		"edit_file":   true,
		"grep":        true,
		"delete_file": true,
		"file_stat":   true,
		"diff_files":  true,
		"list_dir":    true,
		"make_dir":    true,
		"copy_path":   true,
		"move_path":   true,
		"glob":        true,
		"view_image":  true,
		"todo_write":  true,
	}
	got := map[string]bool{}
	for _, tl := range append(append(append(GetFileOperationsTools(), GetFileSystemTools()...), GetViewImageTools()...), GetTodoTools()...) {
		name := tl.Declaration().Name
		if got[name] {
			t.Fatalf("duplicate tool name %q", name)
		}
		got[name] = true
	}
	if len(got) != len(want) {
		t.Fatalf("tool count = %d, want %d; got=%v", len(got), len(want), got)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("missing expected tool %q (got=%v)", k, got)
		}
	}
}
