package functionTools

import (
	"HackerTeam/service/engine/tools/modeltext"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

func WriteFile(ctx context.Context, req struct {
	Path    string `json:"path" jsonschema:"description=要写入的文件路径。"`
	Content string `json:"content" jsonschema:"description=写入的文件内容"`
	Append  bool   `json:"append" jsonschema:"description=是否启用追加模式，默认为false即全文覆盖，如果为true则在文件末尾追加写入。"`
}) (map[string]string, error) {

	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	var fd *os.File
	var err error
	if req.Append {
		fd, err = os.OpenFile(req.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return nil, err
		}
		defer fd.Close()
	} else {
		fd, err = os.OpenFile(req.Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return nil, err
		}
		defer fd.Close()
	}

	length, err := fd.WriteString(req.Content)
	if err != nil {
		return nil, err
	}

	return map[string]string{
		"wrote": strconv.Itoa(length),
	}, nil
}

type readFileRequest struct {
	Path      string `json:"path" jsonschema:"description=要读取的文件路径。"`
	StartLine int    `json:"start_line" jsonschema:"description=按行读取模式的起始行号（从 1 开始），默认为 1。不能与 offset/bytes 混用。"`
	Limit     int    `json:"limit" jsonschema:"description=按行读取模式最多读取的行数，默认一直读到 EOF（受 64KB 内联 JSON 预算约束）。不能与 offset/bytes 混用。"`
	Bytes     int    `json:"bytes" jsonschema:"description=按字节分页模式：读取窗口大小，单位为字节。与 offset 搭配使用（如读超大命令输出末尾）。"`
	Offset    int    `json:"offset" jsonschema:"description=按字节分页模式：读取偏移位置，单位为字节。"`
}

func ReadFile(ctx context.Context, req readFileRequest) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	if req.StartLine < 0 {
		return nil, errors.New("`start_line` must >= 0")
	}
	if req.Limit < 0 {
		return nil, errors.New("`limit` must >= 0")
	}
	if req.Bytes < 0 {
		return nil, errors.New("`bytes` must >= 0")
	}
	if req.Offset < 0 {
		return nil, errors.New("`offset` must >= 0")
	}
	lineMode := req.StartLine > 0 || req.Limit > 0
	byteMode := req.Offset > 0 || req.Bytes > 0
	if lineMode && byteMode {
		return nil, errors.New("cannot combine start_line/limit with offset/bytes")
	}
	if byteMode {
		return readFileBytes(req)
	}
	return readFileLines(req)
}

func readFileBytes(req readFileRequest) (map[string]string, error) {
	if req.Bytes == 0 {
		req.Bytes = 1024
	}
	fd, err := os.OpenFile(req.Path, os.O_RDONLY, 0644)
	if err != nil {
		return nil, err
	}
	defer fd.Close()
	fi, err := fd.Stat()
	if err != nil {
		return nil, err
	}
	total := fi.Size()
	// bytes 来自模型，设上限防止超大请求直接分配超大缓冲区；之后还会按序列化大小收缩。
	window := req.Bytes
	if window > modeltext.MaxInlineBytes {
		window = modeltext.MaxInlineBytes
	}
	var content []byte
	for {
		// 错误必须检查：Offset 非法时指针会停在 0，静默读回文件开头；窗口收缩重读后也要重新 Seek。
		if _, err := fd.Seek(int64(req.Offset), io.SeekStart); err != nil {
			return nil, fmt.Errorf("failed to seek to offset %d: %w", req.Offset, err)
		}
		buf := make([]byte, window)
		// Read 不保证填满缓冲区（short read 合法），文件被后台写入时会误判成 EOF；ReadFull 保证读满。EOF/ErrUnexpectedEOF 属正常。
		n, err := io.ReadFull(fd, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		// 按实际读取长度截取并对齐 rune 边界，去掉被窗口劈开的半个多字节字符；
		// 被去掉的半个字符下次从 nextOffset 读取时会重新取回，不丢数据。
		content = modeltext.TrimPartialRune(buf[:n])
		// 整个窗口都是二进制时不能再 trim：trim 到空会卡在同一 offset 无限重读，原样返回，进度优先。
		if len(content) == 0 && n > 0 {
			content = buf[:n]
		}
		// 一页的体量按 JSON 序列化后的大小设防（非法字符序列化后会成倍膨胀，见 modeltext）：
		// 超限就窗口减半重读，nextOffset 分页语义不变；减到 1 字节时必不超限，循环必终止。
		if window == 1 || modeltext.Size(string(content)) <= modeltext.MaxInlineBytes {
			break
		}
		window /= 2
	}
	next := req.Offset + len(content)
	return map[string]string{
		"length":     strconv.Itoa(len(content)),
		"nextOffset": strconv.Itoa(next), //分页续读时直接把这个值传给 offset，无需自己计算
		"totalSize":  strconv.Itoa(int(total)),
		"eof":        strconv.FormatBool(int64(next) >= total),
		"content":    string(content),
	}, nil
}

func readFileLines(req readFileRequest) (map[string]string, error) {
	fd, err := os.OpenFile(req.Path, os.O_RDONLY, 0644)
	if err != nil {
		return nil, err
	}
	defer fd.Close()

	startLine := req.StartLine
	if startLine == 0 {
		startLine = 1
	}

	reader := bufio.NewReader(fd)
	var collected []string
	totalLines := 0
	rawBudget := 0
	budgetTruncated := false

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			totalLines++
			withinLimit := req.Limit == 0 || len(collected) < req.Limit
			if totalLines >= startLine && withinLimit && !budgetTruncated {
				clean := strings.TrimRight(string(line), "\r\n")
				// 快速预估：行号前缀最多 ~10 字节，避免对超长大文件无谓收集过多行。
				if len(collected) > 0 && rawBudget+len(clean)+12 > modeltext.MaxInlineBytes {
					budgetTruncated = true
				} else {
					collected = append(collected, clean)
					rawBudget += len(clean) + 1
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, readErr
		}
	}

	if totalLines == 0 || startLine > totalLines {
		res := map[string]string{
			"start_line":  strconv.Itoa(startLine),
			"end_line":    "0",
			"total_lines": strconv.Itoa(totalLines),
			"eof":         "true",
			"content":     "",
		}
		if totalLines > 0 && startLine > totalLines {
			res["note"] = fmt.Sprintf("start_line %d is beyond EOF (total %d lines).", startLine, totalLines)
		}
		return res, nil
	}

	formatCollected := func(lines []string) string {
		if len(lines) == 0 {
			return ""
		}
		endNum := startLine + len(lines) - 1
		numW := len(strconv.Itoa(endNum))
		var sb strings.Builder
		for i, l := range lines {
			if i > 0 {
				sb.WriteByte('\n')
			}
			fmt.Fprintf(&sb, "%*d | %s", numW, startLine+i, l)
		}
		return sb.String()
	}

	// 留出外层 map 键名和元字段余量，确保整体序列化严格在 64KB 预算内。
	const overheadReserve = 512
	limitBudget := modeltext.MaxInlineBytes - overheadReserve
	singleLineTruncated := false
	var formatted string
	for {
		formatted = formatCollected(collected)
		if modeltext.Size(formatted) <= limitBudget {
			break
		}
		if len(collected) > 1 {
			collected = collected[:len(collected)-1]
			budgetTruncated = true
			continue
		}
		// 单行自身超预算：按 rune 边界收缩到预算内
		singleLineTruncated = true
		budgetTruncated = true
		prefix := fmt.Sprintf("%d | ", startLine)
		raw := []byte(collected[0])
		capBytes := len(raw)
		for capBytes > 0 {
			capBytes /= 2
			trimmed := modeltext.TrimPartialRune(raw[:capBytes])
			if len(trimmed) == 0 && capBytes > 0 {
				trimmed = raw[:capBytes]
			}
			candidate := prefix + string(trimmed)
			if modeltext.Size(candidate) <= limitBudget || capBytes <= 1 {
				collected[0] = string(trimmed)
				formatted = candidate
				break
			}
		}
		break
	}

	actualEnd := startLine + len(collected) - 1
	eof := actualEnd >= totalLines && !singleLineTruncated
	res := map[string]string{
		"start_line":  strconv.Itoa(startLine),
		"end_line":    strconv.Itoa(actualEnd),
		"total_lines": strconv.Itoa(totalLines),
		"eof":         strconv.FormatBool(eof),
		"content":     formatted,
	}
	if !eof && !singleLineTruncated {
		res["next_line"] = strconv.Itoa(actualEnd + 1)
	}
	if budgetTruncated {
		if singleLineTruncated {
			res["note"] = fmt.Sprintf(
				"Line %d exceeded the %d-byte inline budget and was truncated; use offset/bytes byte-pagination mode to read the rest of this line.",
				startLine, modeltext.MaxInlineBytes)
		} else {
			res["note"] = fmt.Sprintf(
				"Result capped at the %d-byte inline budget (lines %d-%d of %d); pass start_line=%d to continue reading.",
				modeltext.MaxInlineBytes, startLine, actualEnd, totalLines, actualEnd+1)
		}
	}
	return res, nil
}

// EditFile：编辑指定文件中的内容，支持替换指定的旧内容为新内容。默认仅允许唯一匹配时替换（多处匹配会报错），设置replace_all为true则全量替换。
func EditFile(ctx context.Context, req struct {
	Path       string `json:"path" jsonschema:"description=要编辑的文件路径。"`
	Old        string `json:"old" jsonschema:"description=要替换的旧内容。"`
	New        string `json:"new" jsonschema:"description=要替换的新内容。"`
	ReplaceAll bool   `json:"replace_all" jsonschema:"description=是否替换文件中所有匹配的字符串，默认为false仅允许唯一匹配（多处匹配会报错）。设置为true则全量替换。"`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	if req.Old == "" {
		return nil, errors.New("`old` cannot be empty")
	}
	oldBytes, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, err
	}
	oldContent := string(oldBytes)

	Indexes := []int{}
	offset := 0
	for {
		idx := strings.Index(oldContent[offset:], req.Old)
		if idx == -1 {
			break
		}
		offset += idx
		Indexes = append(Indexes, offset)
		offset += len(req.Old)
	}
	if len(Indexes) == 0 {
		return nil, errors.New("`old` content not found in file")
	}
	if !req.ReplaceAll && len(Indexes) > 1 {
		return nil, errors.New("multiple matches found for `old`, but `replace_all` is false")
	}

	newContent := strings.ReplaceAll(oldContent, req.Old, req.New)
	err = os.WriteFile(req.Path, []byte(newContent), 0644)
	if err != nil {
		return nil, err
	}

	// 生成 unified diff，方便 LLM 验证编辑结果
	diff := difflib.UnifiedDiff{
		A:        difflib.SplitLines(oldContent),
		B:        difflib.SplitLines(newContent),
		FromFile: req.Path,
		ToFile:   req.Path,
		Context:  3,
	}
	text, err := difflib.GetUnifiedDiffString(diff)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"diff": text,
	}, nil
}

const (
	maxGrepSideRunes   = 500  // 匹配锚点前后各自最多向前/后寻找 \n 的 rune 数
	maxGrepSideBytes   = 2048 // 防止非法单字节序列绕过 rune 计数
	maxGrepMatchBytes  = 4096 // 跨行或贪婪正则单次匹配本身的最大保留字节
	maxGrepWindowBytes = 4096 // 同一长行内相邻命中窗口合并上限
)

type matchInfo struct {
	StartlineNum int    `json:"start_line_num"`
	EndlineNum   int    `json:"end_line_num"`
	MatchContent string `json:"match_content"`
}

// grepRequest 是 grep 工具的请求；正则约束（RE2 语法等）见工具的 WithDescription。
type grepRequest struct {
	Path  string `json:"path" jsonschema:"description=要搜索的文件路径。"`
	Regex string `json:"regex" jsonschema:"description=要搜索的正则表达式。"`
}

type grepWindow struct {
	startLine  int
	endLine    int
	winStart   int
	winEnd     int
	truncLeft  bool
	truncRight bool
}

// expandMatchWindow 从匹配区间 [startOff, endOff) 向前后有界寻找 '\n' 扩展为完整行；
// 若 '\n' 超出 maxGrepSideRunes/maxGrepSideBytes 则在 rune 边界截断并标记。
func expandMatchWindow(content []byte, startOff, endOff int) grepWindow {
	endAnchor := endOff
	if endOff > startOff && content[endOff-1] == '\n' {
		endAnchor = endOff - 1
	}
	if endAnchor < startOff {
		endAnchor = startOff
	}

	startLine := bytes.Count(content[:startOff], []byte{'\n'}) + 1
	endLine := bytes.Count(content[:endAnchor], []byte{'\n'}) + 1

	winStart := startOff
	truncLeft := false
	runesLeft := 0
	bytesLeft := 0
	for winStart > 0 {
		if content[winStart-1] == '\n' {
			break
		}
		if runesLeft >= maxGrepSideRunes || bytesLeft >= maxGrepSideBytes {
			truncLeft = true
			break
		}
		_, size := utf8.DecodeLastRune(content[:winStart])
		if size == 0 {
			break
		}
		winStart -= size
		runesLeft++
		bytesLeft += size
	}

	winEnd := endAnchor
	truncRight := false
	if winEnd-startOff > maxGrepMatchBytes {
		trimmed := modeltext.TrimPartialRune(content[startOff : startOff+maxGrepMatchBytes])
		if len(trimmed) == 0 {
			trimmed = content[startOff : startOff+maxGrepMatchBytes]
		}
		winEnd = startOff + len(trimmed)
		truncRight = true
	} else {
		runesRight := 0
		bytesRight := 0
		for winEnd < len(content) {
			if content[winEnd] == '\n' {
				break
			}
			if runesRight >= maxGrepSideRunes || bytesRight >= maxGrepSideBytes {
				truncRight = true
				break
			}
			_, size := utf8.DecodeRune(content[winEnd:])
			if size == 0 {
				break
			}
			winEnd += size
			runesRight++
			bytesRight += size
		}
	}
	if !truncRight && winEnd > winStart && content[winEnd-1] == '\r' {
		winEnd--
	}
	return grepWindow{
		startLine:  startLine,
		endLine:    endLine,
		winStart:   winStart,
		winEnd:     winEnd,
		truncLeft:  truncLeft,
		truncRight: truncRight,
	}
}

func Grep(ctx context.Context, req grepRequest) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	if req.Regex == "" {
		return nil, errors.New("`regex` cannot be empty")
	}
	re_p, err := regexp.Compile(req.Regex) //不用MustCompile：失败时Panic，Compile返回error
	if err != nil {
		return nil, errors.New("invalid regex pattern")
	}
	contentBytes, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, err
	}

	matches := re_p.FindAllIndex(contentBytes, -1)
	windows := make([]grepWindow, 0, len(matches))
	for _, match := range matches {
		w := expandMatchWindow(contentBytes, match[0], match[1])
		if len(windows) > 0 {
			last := &windows[len(windows)-1]
			if w.winStart <= last.winEnd && w.winEnd-last.winStart <= maxGrepWindowBytes {
				if w.winStart < last.winStart {
					last.winStart = w.winStart
					last.truncLeft = w.truncLeft
				}
				if w.winEnd > last.winEnd {
					last.winEnd = w.winEnd
					last.truncRight = w.truncRight
				} else if w.winEnd == last.winEnd {
					last.truncRight = last.truncRight && w.truncRight
				}
				if w.endLine > last.endLine {
					last.endLine = w.endLine
				}
				continue
			}
		}
		windows = append(windows, w)
	}

	// 匹配列表按 inline 预算设防：防止宽松正则把整个文件（序列化后放大数倍）塞进模型上下文，超限即截断并告知总数。
	const overheadReserve = 512
	m := map[string]string{}
	index := 0
	total := 0
	truncated := false
	for _, w := range windows {
		var sb strings.Builder
		if w.truncLeft {
			sb.WriteString("…")
		}
		sb.Write(contentBytes[w.winStart:w.winEnd])
		if w.truncRight {
			sb.WriteString("…")
		}
		info := matchInfo{
			StartlineNum: w.startLine,
			EndlineNum:   w.endLine,
			MatchContent: sb.String(),
		}
		infoBytes, err := json.Marshal(info)
		if err != nil {
			return nil, err
		}
		// 条目开销按最终序列化形式度量（值 + `"N":` 键 + 逗号），预算按完整开销累计，保证结果不超限。
		cost := modeltext.Size(strconv.Itoa(index)) + 2 + modeltext.Size(string(infoBytes))
		if total+cost > modeltext.MaxInlineBytes-overheadReserve {
			truncated = true
			break
		}
		m[strconv.Itoa(index)] = string(infoBytes)
		total += cost
		index++
	}
	if truncated {
		m["truncated"] = "true"
		m["totalMatches"] = strconv.Itoa(len(windows))
		m["note"] = fmt.Sprintf(
			"Result truncated at the %d-byte inline budget after %d matches; %d matches in total. "+
				"Narrow the regex or read the file with `read_file` instead.",
			modeltext.MaxInlineBytes, index, len(windows))
	}
	return m, nil
}

func DeleteFile(ctx context.Context, req struct {
	Path string `json:"path" jsonschema:"description=要删除的文件路径。"`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	err := os.RemoveAll(req.Path)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"deleted": req.Path,
	}, nil
}

func FileStat(ctx context.Context, req struct {
	Path string `json:"path" jsonschema:"description=要获取信息的文件路径。"`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	info, err := os.Stat(req.Path)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"name":     info.Name(),
		"size":     strconv.FormatInt(info.Size(), 10),
		"is_dir":   strconv.FormatBool(info.IsDir()),
		"mode":     info.Mode().String(),
		"mod_time": info.ModTime().String(),
	}, nil
}

func DiffFiles(ctx context.Context, req struct {
	Src string `json:"src" jsonschema:"description=要比较的第一个文件路径。"`
	Dst string `json:"dst" jsonschema:"description=要比较的第二个文件路径。"`
}) (map[string]string, error) {
	if req.Src == "" || req.Dst == "" {
		return nil, errors.New("`src` and `dst` cannot be empty")
	}
	if req.Src == req.Dst {
		return map[string]string{
			"message": "The two paths are the same, no differences.",
		}, nil
	}
	fileA_bytes, err := os.ReadFile(req.Src)
	if err != nil {
		return nil, err
	}
	fileB_bytes, err := os.ReadFile(req.Dst)
	if err != nil {
		return nil, err
	}

	diff := difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(fileA_bytes)),
		B:        difflib.SplitLines(string(fileB_bytes)),
		FromFile: filepath.Base(req.Src),
		ToFile:   filepath.Base(req.Dst),
		Context:  3,
	}
	text, err := difflib.GetUnifiedDiffString(diff)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"diff": text,
	}, nil
}

// 获取文件操作工具集合（write_file/read_file/edit_file/grep/delete_file/file_stat/diff_files）。
const (
	writeFileToolName  string = "write_file"
	readFileToolName   string = "read_file"
	editFileToolName   string = "edit_file"
	grepToolName       string = "grep"
	deleteFileToolName string = "delete_file"
	fileStatToolName   string = "file_stat"
	diffFilesToolName  string = "diff_files"
)

func GetFileOperationsTools() []tool.Tool {
	writeFileTool := function.NewFunctionTool(
		WriteFile,
		function.WithName(writeFileToolName),
		function.WithDescription("将内容写入指定文件，如果文件不存在则创建，已存在则覆盖。"),
	)
	readFileTool := function.NewFunctionTool(
		ReadFile,
		function.WithName(readFileToolName),
		function.WithDescription("读取指定文件内容，支持两种模式：（1）按行读取（默认，可用 start_line 指定 1-based 起始行并可选 limit 限制行数），返回带行号的 content 与 next_line；（2）按字节分页（传 offset/bytes，如读超大命令输出末尾），返回原始 content 与 nextOffset。两种模式均严格受 64KB 内联 JSON 预算约束。"),
	)
	editFileTool := function.NewFunctionTool(
		EditFile,
		function.WithName(editFileToolName),
		function.WithDescription("编辑指定文件中的内容，支持替换指定的旧内容为新内容。默认仅允许唯一匹配时替换（多处匹配会报错），设置 `replace_all` 为 true 则全量替换。"),
	)
	grepTool := function.NewFunctionTool(
		Grep,
		function.WithName(grepToolName),
		function.WithDescription("通过正则表达式在指定文件中搜索内容，返回所有匹配项的行号和完整匹配行（超长行在匹配周围以 '…' 截断）。使用 Go RE2 语法，不支持 lookahead/lookbehind/backreference。`.` 默认不匹配换行，跨行匹配用 `(?s)`。`^` 和 `$` 默认匹配文本首尾，匹配行首行尾用 `(?m)`。结果受内联预算约束：截断时 `truncated` 为 true，`totalMatches` 报总匹配数。"),
	)
	deleteFileTool := function.NewFunctionTool(
		DeleteFile,
		function.WithName(deleteFileToolName),
		function.WithDescription("删除指定文件或目录，目录会被递归删除，请谨慎使用。"),
	)
	fileStatTool := function.NewFunctionTool(
		FileStat,
		function.WithName(fileStatToolName),
		function.WithDescription("获取指定文件或目录的信息，包括名称、大小、是否为目录、权限模式和修改时间等。"),
	)
	diffFilesTool := function.NewFunctionTool(
		DiffFiles,
		function.WithName(diffFilesToolName),
		function.WithDescription("比较两个文件的差异，返回 unified diff 格式的结果。"),
	)
	return []tool.Tool{writeFileTool, readFileTool, editFileTool, grepTool, deleteFileTool, fileStatTool, diffFilesTool}
}
