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
	"sort"
	"strconv"
	"strings"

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
		return nil, errors.New("`Path` cannot be empty")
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
	StartLine int    `json:"startLine" jsonschema:"description=可选：行范围读取的起始行号（1-based 闭区间）。不能与 offset/bytes 混用。"`
	EndLine   int    `json:"endLine" jsonschema:"description=可选：行范围读取的结束行号（1-based 闭区间），默认读至文件末尾（受 64KB 内联预算限制）。不能与 offset/bytes 混用。"`
	Bytes     int    `json:"bytes" jsonschema:"description=字节分页模式：读取窗口大小（字节），常与 offset 配合用于读取超长命令输出尾部。"`
	Offset    int    `json:"offset" jsonschema:"description=字节分页模式：读取文件的起始字节偏移量。"`
}

func ReadFile(ctx context.Context, req readFileRequest) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	if req.StartLine < 0 {
		return nil, errors.New("`startLine` must >= 0")
	}
	if req.EndLine < 0 {
		return nil, errors.New("`endLine` must >= 0")
	}
	if req.Bytes < 0 {
		return nil, errors.New("`bytes` must >= 0")
	}
	if req.Offset < 0 {
		return nil, errors.New("`offset` must >= 0")
	}
	lineModeRequested := req.StartLine > 0 || req.EndLine > 0
	byteModeRequested := req.Offset > 0 || req.Bytes > 0
	if lineModeRequested && byteModeRequested {
		return nil, errors.New("cannot combine startLine/endLine with offset/bytes")
	}
	if req.StartLine > 0 && req.EndLine > 0 && req.EndLine < req.StartLine {
		return nil, errors.New("`endLine` must >= `startLine`")
	}

	if byteModeRequested {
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
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			totalLines++
			if totalLines >= startLine && (req.EndLine == 0 || totalLines <= req.EndLine) && !budgetTruncated {
				clean := strings.TrimRight(line, "\r\n")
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
			"startLine":  strconv.Itoa(startLine),
			"endLine":    "0",
			"totalLines": strconv.Itoa(totalLines),
			"eof":        "true",
			"content":    "",
		}
		if totalLines > 0 && startLine > totalLines {
			res["note"] = fmt.Sprintf("startLine %d is beyond EOF (total %d lines).", startLine, totalLines)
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

	const overheadReserve = 512
	limit := modeltext.MaxInlineBytes - overheadReserve
	singleLineTruncated := false
	var formatted string
	for {
		formatted = formatCollected(collected)
		if modeltext.Size(formatted) <= limit {
			break
		}
		if len(collected) > 1 {
			collected = collected[:len(collected)-1]
			budgetTruncated = true
			continue
		}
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
			if modeltext.Size(candidate) <= limit || capBytes <= 1 {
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
		"startLine":  strconv.Itoa(startLine),
		"endLine":    strconv.Itoa(actualEnd),
		"totalLines": strconv.Itoa(totalLines),
		"eof":        strconv.FormatBool(eof),
		"content":    formatted,
	}
	if !eof && !singleLineTruncated {
		res["nextLine"] = strconv.Itoa(actualEnd + 1)
	}
	if budgetTruncated {
		if singleLineTruncated {
			res["note"] = fmt.Sprintf(
				"Line %d exceeded the %d-byte inline budget and was truncated; use offset/bytes byte-pagination mode to read the rest of this line.",
				startLine, modeltext.MaxInlineBytes)
		} else {
			res["note"] = fmt.Sprintf(
				"Result capped at the %d-byte inline budget (lines %d-%d of %d); pass startLine=%d to continue reading.",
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
		return nil, errors.New("`Path` cannot be empty")
	}
	if req.Old == "" {
		return nil, errors.New("`Old` cannot be empty")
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
		return nil, errors.New("oldContent not found in file")
	}
	if !req.ReplaceAll && len(Indexes) > 1 {
		return nil, errors.New("multiple matches found for oldContent, but replace_all is set to false")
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
	binaryCheckBytes = 8192
	maxGrepLineBytes = 16384 // 防止压缩后的超长单行（如 minified JS）撑爆单条结果预算
)

type matchInfo struct {
	Path         string `json:"path"`
	StartlineNum int    `json:"start_line_num"`
	EndlineNum   int    `json:"end_line_num"`
	MatchContent string `json:"match_content"`
}

// searchInFileRequest 是 Grep 工具的请求；正则约束（RE2 语法等）见工具的 WithDescription。
type searchInFileRequest struct {
	Path    string `json:"path" jsonschema:"description=要搜索的文件或目录路径。"`
	Regex   string `json:"regex" jsonschema:"description=要搜索的正则表达式。"`
	Glob    string `json:"glob" jsonschema:"description=可选：搜索目录时用于过滤文件的 glob 模式（如 '*.go'、'src/**/*.ts'）。"`
	Context int    `json:"context" jsonschema:"description=可选：每条匹配前后附带的上下文行数，默认为 0。"`
}

type lineWindow struct {
	start int // 1-based inclusive
	end   int // 1-based inclusive
}

func readTextFileForGrep(path string) ([]byte, bool, error) {
	fd, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer fd.Close()

	head := make([]byte, binaryCheckBytes)
	n, err := io.ReadFull(fd, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, false, err
	}
	head = head[:n]
	if bytes.IndexByte(head, 0) >= 0 {
		return nil, true, nil
	}
	if n < binaryCheckBytes || err == io.EOF || err == io.ErrUnexpectedEOF {
		return head, false, nil
	}
	rest, err := io.ReadAll(fd)
	if err != nil {
		return nil, false, err
	}
	buf := make([]byte, len(head)+len(rest))
	copy(buf, head)
	copy(buf[len(head):], rest)
	return buf, false, nil
}

func splitLinesWithOffsets(content []byte) ([]string, []int) {
	if len(content) == 0 {
		return nil, nil
	}
	var lines []string
	var starts []int
	start := 0
	for start < len(content) {
		starts = append(starts, start)
		idx := bytes.IndexByte(content[start:], '\n')
		if idx == -1 {
			lines = append(lines, strings.TrimSuffix(string(content[start:]), "\r"))
			break
		}
		lines = append(lines, strings.TrimSuffix(string(content[start:start+idx]), "\r"))
		start += idx + 1
	}
	return lines, starts
}

func lineOfOffset(starts []int, off int) int {
	if len(starts) == 0 {
		return 0
	}
	line := sort.Search(len(starts), func(i int) bool { return starts[i] > off })
	if line < 1 {
		return 1
	}
	if line > len(starts) {
		return len(starts)
	}
	return line
}

func matchLineRange(starts []int, startOff, endOff int) (int, int) {
	startLine := lineOfOffset(starts, startOff)
	endLine := startLine
	if endOff > startOff {
		endLine = lineOfOffset(starts, endOff-1)
	}
	return startLine, endLine
}

func formatWindowLines(lines []string, start, end int) string {
	var sb strings.Builder
	for i := start; i <= end; i++ {
		if i > start {
			sb.WriteByte('\n')
		}
		l := lines[i-1]
		if len(l) > maxGrepLineBytes {
			trimmed := modeltext.TrimPartialRune([]byte(l[:maxGrepLineBytes]))
			if len(trimmed) == 0 {
				trimmed = []byte(l[:maxGrepLineBytes])
			}
			l = string(trimmed) + "… [line truncated]"
		}
		sb.WriteString(l)
	}
	return sb.String()
}

func grepFileMatches(filePath string, re *regexp.Regexp, ctxLines int, isDir bool) ([]matchInfo, error) {
	contentBytes, isBin, err := readTextFileForGrep(filePath)
	if err != nil {
		if isDir {
			return nil, nil
		}
		return nil, err
	}
	if isBin || len(contentBytes) == 0 {
		return nil, nil
	}

	matches := re.FindAllIndex(contentBytes, -1)
	if len(matches) == 0 {
		return nil, nil
	}

	lines, starts := splitLinesWithOffsets(contentBytes)
	if len(lines) == 0 {
		return nil, nil
	}

	var windows []lineWindow
	for _, match := range matches {
		sLine, eLine := matchLineRange(starts, match[0], match[1])
		winStart := sLine - ctxLines
		if winStart < 1 {
			winStart = 1
		}
		winEnd := eLine + ctxLines
		if winEnd > len(lines) {
			winEnd = len(lines)
		}
		if len(windows) == 0 {
			windows = append(windows, lineWindow{start: winStart, end: winEnd})
			continue
		}
		last := &windows[len(windows)-1]
		mergeLimit := last.end
		if ctxLines > 0 {
			mergeLimit = last.end + 1
		}
		if winStart <= mergeLimit {
			if winEnd > last.end {
				last.end = winEnd
			}
		} else {
			windows = append(windows, lineWindow{start: winStart, end: winEnd})
		}
	}

	res := make([]matchInfo, 0, len(windows))
	for _, w := range windows {
		res = append(res, matchInfo{
			Path:         filePath,
			StartlineNum: w.start,
			EndlineNum:   w.end,
			MatchContent: formatWindowLines(lines, w.start, w.end),
		})
	}
	return res, nil
}

func SearchInFile(ctx context.Context, req searchInFileRequest) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	if req.Regex == "" {
		return nil, errors.New("`Regex` cannot be empty")
	}
	if req.Context < 0 {
		return nil, errors.New("`context` must >= 0")
	}
	re_p, err := regexp.Compile(req.Regex) //不用MustCompile：失败时Panic，Compile返回error
	if err != nil {
		return nil, errors.New("invalid regex pattern")
	}
	fi, err := os.Stat(req.Path)
	if err != nil {
		return nil, err
	}
	isDir := fi.IsDir()

	// 匹配列表按 inline 预算设防：防止宽松正则把大量文件（序列化后放大数倍）塞进模型上下文，超限即截断并告知总数。
	m := map[string]string{}
	index := 0
	totalMatches := 0
	total := 0
	truncated := false
	const overheadReserve = 512

	err = walkFiles(req.Path, req.Glob, true, func(filePath string) error {
		fileMatches, err := grepFileMatches(filePath, re_p, req.Context, isDir)
		if err != nil {
			return err
		}
		for _, info := range fileMatches {
			totalMatches++
			if truncated {
				continue
			}
			infoBytes, err := json.Marshal(info)
			if err != nil {
				return err
			}
			// 条目开销按最终序列化形式度量（值 + `"N":` 键 + 逗号），预算按完整开销累计，保证结果不超限。
			cost := modeltext.Size(strconv.Itoa(index)) + 2 + modeltext.Size(string(infoBytes))
			if total+cost > modeltext.MaxInlineBytes-overheadReserve {
				truncated = true
				continue
			}
			m[strconv.Itoa(index)] = string(infoBytes)
			total += cost
			index++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if truncated {
		m["truncated"] = "true"
		m["totalMatches"] = strconv.Itoa(totalMatches)
		m["note"] = fmt.Sprintf(
			"Result truncated at the %d-byte inline budget after %d matches; %d matches in total. "+
				"Narrow the regex/glob or read specific files with `read` instead.",
			modeltext.MaxInlineBytes, index, totalMatches)
	}
	return m, nil
}

func DeleteFile(ctx context.Context, req struct {
	Path string `json:"path" jsonschema:"description=要删除的文件路径。"`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	err := os.RemoveAll(req.Path)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"deleted": req.Path,
	}, nil
}

func FileInfo(ctx context.Context, req struct {
	Path string `json:"path" jsonschema:"description=要获取信息的文件路径。"`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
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

func Diff(ctx context.Context, req struct {
	Src string `json:"src" jsonschema:"description=要比较的第一个文件路径。"`
	Dst string `json:"dst" jsonschema:"description=要比较的第二个文件路径。"`
}) (map[string]string, error) {
	if req.Src == "" || req.Dst == "" {
		return nil, errors.New("`PathA` and `PathB` cannot be empty")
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

// 获取文件操作工具集合（write/read/edit/Grep/delete/stat/diff）。
const (
	writeFileToolName  string = "write"
	readFileToolName   string = "read"
	editFileToolName   string = "edit"
	grepToolName       string = "Grep"
	deleteFileToolName string = "delete"
	fileStatToolName   string = "stat"
	diffToolName       string = "diff"
)

func GetFileOperationsTools() []tool.Tool {
	wftool := function.NewFunctionTool(
		WriteFile,
		function.WithName(writeFileToolName),
		function.WithDescription("将内容写入指定文件，如果文件不存在则创建，已存在则覆盖。"),
	)
	rftool := function.NewFunctionTool(
		ReadFile,
		function.WithName(readFileToolName),
		function.WithDescription("从指定文件读取内容，支持两种模式：（1）行范围模式（默认，或传 1-based 闭区间 startLine/endLine），返回带行号的 content 与 nextLine；（2）字节分页模式（传 offset/bytes，例如读取超长命令输出尾部），返回原始内容与 nextOffset。两种模式均受 64KB 内联 JSON 预算约束。"),
	)
	eftool := function.NewFunctionTool(
		EditFile,
		function.WithName(editFileToolName),
		function.WithDescription("编辑指定文件中的内容，支持替换指定的旧内容为新内容。默认仅允许唯一匹配时替换（多处匹配会报错），设置replace_all为true则全量替换。"),
	)
	sftool := function.NewFunctionTool(
		SearchInFile,
		function.WithName(grepToolName),
		function.WithDescription("通过正则表达式在文件或目录中递归搜索（自动跳过 .git、node_modules 与二进制文件），返回完整匹配行与可选 context 上下文（重叠窗口自动合并），支持可选 glob 过滤。使用Go RE2语法，不支持lookahead/lookbehind/backreference。`.`默认不匹配换行，跨行匹配用`(?s)`。`^`和`$`默认匹配文本首尾，匹配行首行尾用`(?m)`。结果受内联预算约束：截断时 truncated 为 true，totalMatches 报总匹配数。"),
	)
	dftool := function.NewFunctionTool(
		DeleteFile,
		function.WithName(deleteFileToolName),
		function.WithDescription("删除指定文件或目录，目录会被递归删除，请谨慎使用。"),
	)
	fitool := function.NewFunctionTool(
		FileInfo,
		function.WithName(fileStatToolName),
		function.WithDescription("获取指定文件或目录的信息，包括名称、大小、是否为目录、权限模式和修改时间等。"),
	)
	difftool := function.NewFunctionTool(
		Diff,
		function.WithName(diffToolName),
		function.WithDescription("比较两个文件的差异，返回unified diff格式的结果。"),
	)
	return []tool.Tool{wftool, rftool, eftool, sftool, dftool, fitool, difftool}
}
