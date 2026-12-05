package functionTools

import (
	"HackerTeam/service/engine/tools/modeltext"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/charlievieth/fastwalk"
	"github.com/pmezard/go-difflib/difflib"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

func WriteFile(ctx context.Context, req struct {
	Path    string `json:"Path" jsonschema:"description=Path of the file to write."`
	Content string `json:"Content" jsonschema:"description=Content to write into the file."`
	Append  bool   `json:"Append" jsonschema:"description=Enable append mode. Defaults to false which overwrites the whole file; true appends to the end of the file."`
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
		"BytesWritten": strconv.Itoa(length),
	}, nil
}

const (
	defaultByteReadWindow = 4096     // 与 localexec 落盘尾部 TotalBytes-4096 对齐
	maxLineCountScanBytes = 32 << 20 // 超过 32MB 的大文件不额外全盘扫剩余行数
)

type readFileRequest struct {
	Path      string `json:"Path" jsonschema:"description=Path of the file to read."`
	StartLine int    `json:"StartLine" jsonschema:"description=Optional 1-based start line (inclusive) for line-range mode. Cannot be combined with Offset/Bytes."`
	EndLine   int    `json:"EndLine" jsonschema:"description=Optional 1-based end line (inclusive) for line-range mode. Defaults to reading until EOF (subject to the 64KB inline budget). Cannot be combined with Offset/Bytes."`
	Bytes     int    `json:"Bytes" jsonschema:"description=Byte-pagination mode: read window size in bytes. Defaults to 4096 when Offset is set (e.g. reading large command output tails)."`
	Offset    int    `json:"Offset" jsonschema:"description=Byte-pagination mode: byte offset to start reading from."`
}

func ReadFile(ctx context.Context, req readFileRequest) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	if req.StartLine < 0 {
		return nil, errors.New("`StartLine` must >= 0")
	}
	if req.EndLine < 0 {
		return nil, errors.New("`EndLine` must >= 0")
	}
	if req.Bytes < 0 {
		return nil, errors.New("`Bytes` must >= 0")
	}
	if req.Offset < 0 {
		return nil, errors.New("`Offset` must >= 0")
	}
	lineModeRequested := req.StartLine > 0 || req.EndLine > 0
	byteModeRequested := req.Offset > 0 || req.Bytes > 0
	if lineModeRequested && byteModeRequested {
		return nil, errors.New("cannot combine StartLine/EndLine with Offset/Bytes")
	}
	if req.StartLine > 0 && req.EndLine > 0 && req.EndLine < req.StartLine {
		return nil, errors.New("`EndLine` must >= `StartLine`")
	}

	if byteModeRequested {
		return readFileBytes(req)
	}
	return readFileLines(ctx, req)
}

func readFileBytes(req readFileRequest) (map[string]string, error) {
	if req.Bytes == 0 {
		req.Bytes = defaultByteReadWindow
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
	// Bytes 来自模型，设上限防止超大请求直接分配超大缓冲区；之后还会按序列化大小收缩。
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
		// 被去掉的半个字符下次从 NextOffset 读取时会重新取回，不丢数据。
		content = modeltext.TrimPartialRune(buf[:n])
		// 整个窗口都是二进制时不能再 trim：trim 到空会卡在同一 Offset 无限重读，原样返回，进度优先。
		if len(content) == 0 && n > 0 {
			content = buf[:n]
		}
		// 一页的体量按 JSON 序列化后的大小设防（非法字符序列化后会成倍膨胀，见 modeltext）：
		// 超限就窗口减半重读，NextOffset 分页语义不变；减到 1 字节时必不超限，循环必终止。
		if window == 1 || modeltext.Size(string(content)) <= modeltext.MaxInlineBytes {
			break
		}
		window /= 2
	}
	next := req.Offset + len(content)
	return map[string]string{
		"ReadPath":   req.Path,
		"ReadLength": strconv.Itoa(len(content)),
		"NextOffset": strconv.Itoa(next), //分页续读时直接把这个值传给 Offset，无需自己计算
		"TotalSize":  strconv.Itoa(int(total)),
		"EOF":        strconv.FormatBool(int64(next) >= total),
		"Content":    string(content),
	}, nil
}

// readBoundedLine 用固定大小缓冲读取单行：超 64KB 的长行只保留前 64KB 有效 UTF-8 前缀并丢弃同行的剩余字节，防止无换行巨型文件 OOM。
func readBoundedLine(br *bufio.Reader) (line string, wasTruncated bool, hasLine bool, eof bool, err error) {
	frag, err := br.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		first := append([]byte(nil), frag...)
		for err == bufio.ErrBufferFull {
			_, err = br.ReadSlice('\n')
		}
		if err != nil && err != io.EOF {
			return "", false, false, false, err
		}
		trimmed := modeltext.TrimPartialRune(first)
		if len(trimmed) == 0 {
			trimmed = first
		}
		return string(trimmed), true, true, err == io.EOF, nil
	}
	if err != nil && err != io.EOF {
		return "", false, false, false, err
	}
	if len(frag) == 0 && err == io.EOF {
		return "", false, false, true, nil
	}
	clean := strings.TrimRight(string(frag), "\r\n")
	return clean, false, true, err == io.EOF, nil
}

// countRemainingLines 用固定栈缓冲统计剩余换行数，零字符串分配。
func countRemainingLines(ctx context.Context, r io.Reader) (int, error) {
	buf := make([]byte, 64<<10)
	lines := 0
	var lastByte byte
	hasBytes := false
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.Read(buf)
		if n > 0 {
			hasBytes = true
			chunk := buf[:n]
			lines += bytes.Count(chunk, []byte{'\n'})
			lastByte = chunk[n-1]
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return 0, err
		}
	}
	if hasBytes && lastByte != '\n' {
		lines++
	}
	return lines, nil
}

func readFileLines(ctx context.Context, req readFileRequest) (map[string]string, error) {
	fd, err := os.OpenFile(req.Path, os.O_RDONLY, 0644)
	if err != nil {
		return nil, err
	}
	defer fd.Close()

	fi, err := fd.Stat()
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, errors.New("path is a directory; use LS or Glob instead")
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("path is not a regular file")
	}

	startLine := req.StartLine
	if startLine == 0 {
		startLine = 1
	}
	if fi.Size() == 0 {
		return map[string]string{
			"ReadPath":   req.Path,
			"StartLine":  strconv.Itoa(startLine),
			"EndLine":    "0",
			"TotalLines": "0",
			"EOF":        "true",
			"Content":    "",
		}, nil
	}

	br := bufio.NewReaderSize(fd, modeltext.MaxInlineBytes)
	head, peekErr := br.Peek(min(int(fi.Size()), binaryCheckBytes))
	if peekErr != nil && peekErr != io.EOF && peekErr != bufio.ErrBufferFull {
		return nil, peekErr
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return nil, errors.New("binary file detected; pass Offset/Bytes for byte-pagination mode or use view for images")
	}

	const overheadReserve = 512
	limit := modeltext.MaxInlineBytes - overheadReserve

	var collected []string
	firstLineOverBuffer := false
	totalLines := 0
	estSerialized := 2 // 外层引号
	budgetTruncated := false
	totalLinesKnown := true

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clean, lineTrunc, hasLine, eof, readErr := readBoundedLine(br)
		if readErr != nil {
			return nil, readErr
		}
		if !hasLine {
			break
		}
		totalLines++

		if totalLines >= startLine && (req.EndLine == 0 || totalLines <= req.EndLine) && !budgetTruncated {
			// 按 JSON 转义后的真实体量 + 行号前缀/换行余量增量累计，杜绝短行或转义字符撑爆切片。
			lineCost := (modeltext.Size(clean) - 2) + 14
			if len(collected) > 0 && estSerialized+lineCost > limit {
				budgetTruncated = true
			} else {
				if len(collected) == 0 && lineTrunc {
					firstLineOverBuffer = true
				}
				collected = append(collected, clean)
				estSerialized += lineCost
				if lineTrunc {
					budgetTruncated = true
				}
			}
		}

		if eof {
			break
		}
		if (req.EndLine > 0 && totalLines >= req.EndLine) || budgetTruncated {
			if fi.Size() <= maxLineCountScanBytes {
				rem, err := countRemainingLines(ctx, br)
				if err != nil {
					return nil, err
				}
				totalLines += rem
			} else {
				totalLinesKnown = false
			}
			break
		}
	}

	if totalLines == 0 || startLine > totalLines {
		res := map[string]string{
			"ReadPath":   req.Path,
			"StartLine":  strconv.Itoa(startLine),
			"EndLine":    "0",
			"TotalLines": strconv.Itoa(totalLines),
			"EOF":        "true",
			"Content":    "",
		}
		if totalLines > 0 && startLine > totalLines {
			res["Note"] = fmt.Sprintf("StartLine %d is beyond EOF (total %d lines).", startLine, totalLines)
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

	singleLineTruncated := false
	formatted := formatCollected(collected)
	if len(collected) > 1 && modeltext.Size(formatted) > limit {
		budgetTruncated = true
		// 标准库二分查找满足 <= limit 的最大行数（O(log N)）。
		overIdx := sort.Search(len(collected)-1, func(i int) bool {
			return modeltext.Size(formatCollected(collected[:i+2])) > limit
		})
		collected = collected[:overIdx+1]
		formatted = formatCollected(collected)
	}
	if len(collected) == 1 && (firstLineOverBuffer || modeltext.Size(formatted) > limit) {
		singleLineTruncated = true
		budgetTruncated = true
		prefix := fmt.Sprintf("%d | ", startLine)
		const truncSuffix = "… [line truncated]"
		raw := []byte(collected[0])
		overIdx := sort.Search(len(raw)+1, func(n int) bool {
			trimmed := modeltext.TrimPartialRune(raw[:n])
			return modeltext.Size(prefix+string(trimmed)+truncSuffix) > limit
		})
		keep := max(overIdx-1, 0)
		trimmed := modeltext.TrimPartialRune(raw[:keep])
		formatted = prefix + string(trimmed) + truncSuffix
	}

	actualEnd := startLine + len(collected) - 1
	eof := totalLinesKnown && actualEnd >= totalLines && !singleLineTruncated
	res := map[string]string{
		"ReadPath":  req.Path,
		"StartLine": strconv.Itoa(startLine),
		"EndLine":   strconv.Itoa(actualEnd),
		"EOF":       strconv.FormatBool(eof),
		"Content":   formatted,
	}
	if totalLinesKnown {
		res["TotalLines"] = strconv.Itoa(totalLines)
	}
	if !totalLinesKnown || actualEnd < totalLines {
		res["NextLine"] = strconv.Itoa(actualEnd + 1)
	}
	if budgetTruncated {
		if singleLineTruncated {
			res["Note"] = fmt.Sprintf(
				"Line %d exceeded the %d-byte inline budget and was truncated; use Offset/Bytes byte-pagination mode if you need raw bytes.",
				startLine, modeltext.MaxInlineBytes)
		} else if totalLinesKnown {
			res["Note"] = fmt.Sprintf(
				"Result capped at the %d-byte inline budget (lines %d-%d of %d); pass StartLine=%d to continue reading.",
				modeltext.MaxInlineBytes, startLine, actualEnd, totalLines, actualEnd+1)
		} else {
			res["Note"] = fmt.Sprintf(
				"Result capped at the %d-byte inline budget (lines %d-%d); pass StartLine=%d to continue reading.",
				modeltext.MaxInlineBytes, startLine, actualEnd, actualEnd+1)
		}
	}
	return res, nil
}

// EditFile：编辑指定文件中的内容，支持替换指定的旧内容为新内容。默认仅允许唯一匹配时替换（多处匹配会报错），设置replace_all为true则全量替换。
func EditFile(ctx context.Context, req struct {
	Path       string `json:"Path" jsonschema:"description=Path of the file to edit."`
	Old        string `json:"Old" jsonschema:"description=The old content to be replaced."`
	New        string `json:"New" jsonschema:"description=The new content to replace it with."`
	ReplaceAll bool   `json:"ReplaceAll" jsonschema:"description=Replace every match in the file. Defaults to false which only allows a unique match (multiple matches return an error); set true to replace all occurrences."`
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
		"Diff": text,
	}, nil
}

const (
	binaryCheckBytes   = 8192
	maxGrepLineBytes   = 16384    // 防止压缩后的超长单行（如 minified JS）撑爆单条结果预算
	maxGrepFileBytes   = 32 << 20 // 单文件 32MB 硬上限（与 view 工具对齐），防止大日志 OOM
	maxGrepScanToken   = 1 << 20  // Scanner 单行最大 1MB 缓冲
	maxGrepScanMatches = 10000    // 远超 64KB 预算可容纳条数后的全盘扫描安全止损上限
)

var errGrepScanCap = errors.New("grep scan cap reached")

type matchInfo struct {
	Path         string `json:"Path"`
	StartlineNum int    `json:"StartLineNum"`
	EndlineNum   int    `json:"EndLineNum"`
	MatchContent string `json:"MatchContent"`
}

// searchInFileRequest 是 Grep 工具的请求；正则约束（RE2 语法等）见工具的 WithDescription。
type searchInFileRequest struct {
	Path    string `json:"Path" jsonschema:"description=Path of the file or directory to search in."`
	Regex   string `json:"Regex" jsonschema:"description=The regular expression to search for."`
	Glob    string `json:"Glob" jsonschema:"description=Optional glob pattern to filter files when searching a directory (e.g. '*.go', 'src/**/*.ts')."`
	Context int    `json:"Context" jsonschema:"description=Optional number of context lines to include before and after each match. Defaults to 0."`
}

func truncateGrepLine(l string) string {
	if len(l) <= maxGrepLineBytes {
		return l
	}
	trimmed := modeltext.TrimPartialRune([]byte(l[:maxGrepLineBytes]))
	if len(trimmed) == 0 {
		trimmed = []byte(l[:maxGrepLineBytes])
	}
	return string(trimmed) + "… [line truncated]"
}

// grepFileMatches 用标准库 bufio.Scanner 逐行流式匹配并在线合并重叠/紧邻上下文窗口，
// 内存恒定 O(Context)，无需整文件读入内存或构建偏移索引。
func grepFileMatches(ctx context.Context, filePath string, re *regexp.Regexp, ctxLines int, isDir bool) ([]matchInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := os.Open(filePath)
	if err != nil {
		if isDir {
			return nil, nil
		}
		return nil, err
	}
	defer fd.Close()

	fi, err := fd.Stat()
	if err != nil {
		if isDir {
			return nil, nil
		}
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		if isDir {
			return nil, nil
		}
		return nil, errors.New("path is not a regular file")
	}
	if fi.Size() == 0 {
		return nil, nil
	}
	if fi.Size() > maxGrepFileBytes {
		if isDir {
			return nil, nil
		}
		return nil, fmt.Errorf("file too large for Grep (%d bytes, max %d); use ReadFile with Offset/Bytes", fi.Size(), maxGrepFileBytes)
	}

	br := bufio.NewReaderSize(fd, binaryCheckBytes)
	head, peekErr := br.Peek(min(int(fi.Size()), binaryCheckBytes))
	if peekErr != nil && peekErr != io.EOF && peekErr != bufio.ErrBufferFull {
		if isDir {
			return nil, nil
		}
		return nil, peekErr
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return nil, nil
	}

	scanner := bufio.NewScanner(br)
	scanner.Buffer(make([]byte, 0, 64<<10), maxGrepScanToken)

	var res []matchInfo
	lineNo := 0

	if ctxLines == 0 {
		for scanner.Scan() {
			lineNo++
			if re.Match(scanner.Bytes()) {
				res = append(res, matchInfo{
					Path:         filePath,
					StartlineNum: lineNo,
					EndlineNum:   lineNo,
					MatchContent: truncateGrepLine(scanner.Text()),
				})
			}
		}
	} else {
		before := make([]string, 0, ctxLines)
		inWindow := false
		winStart := 0
		winEnd := 0
		var winLines []string

		flushWindow := func() {
			res = append(res, matchInfo{
				Path:         filePath,
				StartlineNum: winStart,
				EndlineNum:   winStart + len(winLines) - 1,
				MatchContent: strings.Join(winLines, "\n"),
			})
			winLines = nil
			inWindow = false
		}

		for scanner.Scan() {
			lineNo++
			matched := re.Match(scanner.Bytes())
			text := truncateGrepLine(scanner.Text())

			if matched {
				if !inWindow {
					winStart = lineNo - len(before)
					winLines = append(winLines, before...)
					before = before[:0]
					inWindow = true
				} else if len(before) > 0 {
					winLines = append(winLines, before...)
					before = before[:0]
				}
				winLines = append(winLines, text)
				winEnd = lineNo + ctxLines
				continue
			}

			if !inWindow {
				if len(before) == ctxLines {
					copy(before, before[1:])
					before[ctxLines-1] = text
				} else {
					before = append(before, text)
				}
				continue
			}

			if lineNo <= winEnd {
				winLines = append(winLines, text)
				continue
			}
			// 已超出当前窗口后文：继续缓存至多 ctxLines 行以支持紧邻/重叠窗口合并；满额仍无命中则定稿输出。
			if len(before) < ctxLines {
				before = append(before, text)
				continue
			}
			flushWindow()
			copy(before, before[1:])
			before[ctxLines-1] = text
		}
		if inWindow {
			flushWindow()
		}
	}

	if err := scanner.Err(); err != nil {
		if isDir && errors.Is(err, bufio.ErrTooLong) {
			return res, nil
		}
		return nil, err
	}
	return res, nil
}

func SearchInFile(ctx context.Context, req searchInFileRequest) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	if req.Regex == "" {
		return nil, errors.New("`Regex` cannot be empty")
	}
	if req.Context < 0 {
		return nil, errors.New("`Context` must >= 0")
	}
	re_p, err := regexp.Compile(req.Regex) //不用MustCompile：失败时Panic，Compile返回error
	if err != nil {
		return nil, errors.New("invalid regex pattern")
	}
	effGlob, err := normalizeGlobPattern(req.Glob)
	if err != nil {
		return nil, err
	}

	fi, err := os.Stat(req.Path)
	if err != nil {
		return nil, err
	}

	var allMatches []matchInfo
	scanCapped := false

	if !fi.IsDir() {
		if effGlob != "" {
			pat := effGlob
			target := filepath.Base(req.Path)
			if strings.Contains(effGlob, "/") {
				if !strings.HasPrefix(pat, "**/") {
					pat = "**/" + pat
				}
				target = strings.TrimPrefix(filepath.ToSlash(req.Path), "/")
			}
			matched, err := doublestar.Match(pat, target)
			if err != nil {
				return nil, fmt.Errorf("invalid glob pattern: %w", err)
			}
			if !matched {
				return map[string]string{}, nil
			}
		}
		allMatches, err = grepFileMatches(ctx, req.Path, re_p, req.Context, false)
		if err != nil {
			return nil, err
		}
	} else {
		if effGlob != "" && !strings.Contains(effGlob, "/") && effGlob != "**" {
			effGlob = "**/" + effGlob
		}
		var mu sync.Mutex
		var scanned atomic.Int64

		walkCfg := fastwalk.Config{Follow: false}
		err = fastwalk.Walk(&walkCfg, req.Path, func(filePath string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				if filePath == req.Path {
					return walkErr
				}
				if d != nil && d.IsDir() {
					return fastwalk.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if filePath != req.Path && skipDirs[d.Name()] {
					return fastwalk.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if effGlob != "" {
				rel, relErr := filepath.Rel(req.Path, filePath)
				if relErr != nil {
					return nil
				}
				matched, matchErr := doublestar.Match(effGlob, filepath.ToSlash(rel))
				if matchErr != nil {
					return fmt.Errorf("invalid glob pattern: %w", matchErr)
				}
				if !matched {
					return nil
				}
			}
			if scanned.Load() >= maxGrepScanMatches {
				return errGrepScanCap
			}
			fileMatches, grepErr := grepFileMatches(ctx, filePath, re_p, req.Context, true)
			if grepErr != nil {
				return grepErr
			}
			if len(fileMatches) == 0 {
				return nil
			}
			mu.Lock()
			allMatches = append(allMatches, fileMatches...)
			totalNow := scanned.Add(int64(len(fileMatches)))
			mu.Unlock()
			if totalNow >= maxGrepScanMatches {
				return errGrepScanCap
			}
			return nil
		})
		if errors.Is(err, errGrepScanCap) {
			scanCapped = true
		} else if err != nil {
			return nil, err
		}
		// fastwalk 并发遍历目录，按文件路径做稳定排序以保证结果顺序确定性（同文件内行序保持不变）。
		slices.SortStableFunc(allMatches, func(a, b matchInfo) int {
			return cmp.Compare(a.Path, b.Path)
		})
	}

	// 匹配列表按 inline 预算设防：防止宽松正则把大量文件（序列化后放大数倍）塞进模型上下文，超限即截断并告知总数。
	m := map[string]string{}
	index := 0
	total := 0
	truncated := scanCapped
	const overheadReserve = 512

	for _, info := range allMatches {
		infoBytes, err := json.Marshal(info)
		if err != nil {
			return nil, err
		}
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
		m["Truncated"] = "true"
		totalStr := strconv.Itoa(len(allMatches))
		if scanCapped {
			totalStr += "+"
		}
		m["TotalMatches"] = totalStr
		m["Note"] = fmt.Sprintf(
			"Result truncated at the %d-byte inline budget after %d matches (%s matches in total). "+
				"Narrow the regex/Glob or read specific files with ReadFile instead.",
			modeltext.MaxInlineBytes, index, totalStr)
	}
	return m, nil
}

func DeleteFile(ctx context.Context, req struct {
	Path string `json:"Path" jsonschema:"description=Path of the file or directory to delete."`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	err := os.RemoveAll(req.Path)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Deleted": req.Path,
	}, nil
}

func FileInfo(ctx context.Context, req struct {
	Path string `json:"Path" jsonschema:"description=Path of the file or directory to inspect."`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`Path` cannot be empty")
	}
	info, err := os.Stat(req.Path)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Name":     info.Name(),
		"Size":     strconv.FormatInt(info.Size(), 10),
		"IsDir":    strconv.FormatBool(info.IsDir()),
		"Mode":     info.Mode().String(),
		"ModeTime": info.ModTime().String(),
	}, nil
}

func Diff(ctx context.Context, req struct {
	PathA string `json:"PathA" jsonschema:"description=Path of the first file to compare."`
	PathB string `json:"PathB" jsonschema:"description=Path of the second file to compare."`
}) (map[string]string, error) {
	if req.PathA == "" || req.PathB == "" {
		return nil, errors.New("`PathA` and `PathB` cannot be empty")
	}
	if req.PathA == req.PathB {
		return map[string]string{
			"Message": "The two paths are the same, no differences.",
		}, nil
	}
	fileA_bytes, err := os.ReadFile(req.PathA)
	if err != nil {
		return nil, err
	}
	fileB_bytes, err := os.ReadFile(req.PathB)
	if err != nil {
		return nil, err
	}

	diff := difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(fileA_bytes)),
		B:        difflib.SplitLines(string(fileB_bytes)),
		FromFile: filepath.Base(req.PathA),
		ToFile:   filepath.Base(req.PathB),
		Context:  3,
	}
	text, err := difflib.GetUnifiedDiffString(diff)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Diff": text,
	}, nil
}

// 获取文件操作工具集合（WriteFile/ReadFile/EditFile/Grep/DeleteFile/FileStat/Diff）。
const (
	writeFileToolName  string = "WriteFile"
	readFileToolName   string = "ReadFile"
	editFileToolName   string = "EditFile"
	grepToolName       string = "Grep"
	deleteFileToolName string = "DeleteFile"
	fileStatToolName   string = "FileStat"
	diffToolName       string = "Diff"
)

func GetFileOperationsTools() []tool.Tool {
	wftool := function.NewFunctionTool(
		WriteFile,
		function.WithName(writeFileToolName),
		function.WithDescription("Write content to the specified file. The file is created if it does not exist and overwritten if it does."),
	)
	rftool := function.NewFunctionTool(
		ReadFile,
		function.WithName(readFileToolName),
		function.WithDescription("Read content from the specified file. Supports two modes: (1) line-range mode (default, or with 1-based inclusive StartLine/EndLine), returning line-numbered Content and NextLine; (2) byte-pagination mode (with Offset/Bytes, e.g. for reading large command output tails), returning raw Content and NextOffset. Both modes enforce the 64KB inline JSON budget."),
	)
	eftool := function.NewFunctionTool(
		EditFile,
		function.WithName(editFileToolName),
		function.WithDescription("Edit the specified file by replacing old content with new content. By default only a unique match may be replaced (multiple matches return an error); set replace_all to true to replace every occurrence."),
	)
	sftool := function.NewFunctionTool(
		SearchInFile,
		function.WithName(grepToolName),
		function.WithDescription("Search a file or recursively search a directory (skipping .git, node_modules, symlinks, and binary files) line by line with a regular expression, returning full matching lines and optional Context lines (overlapping windows merged). Supports optional Glob filtering (e.g. '*.go', 'src/**/*.ts'). Uses Go RE2 syntax (lookahead, lookbehind, and backreferences are not supported; `^` and `$` match line boundaries). The result is capped at the inline budget: when truncated, `Truncated` is true and `TotalMatches` reports the total count."),
	)
	dftool := function.NewFunctionTool(
		DeleteFile,
		function.WithName(deleteFileToolName),
		function.WithDescription("Delete the specified file or directory. Directories are removed recursively, so use this with caution."),
	)
	fitool := function.NewFunctionTool(
		FileInfo,
		function.WithName(fileStatToolName),
		function.WithDescription("Get information about the specified file or directory, including name, size, whether it is a directory, permission mode and modification time."),
	)
	difftool := function.NewFunctionTool(
		Diff,
		function.WithName(diffToolName),
		function.WithDescription("Compare two files and return the differences in unified diff format."),
	)
	return []tool.Tool{wftool, rftool, eftool, sftool, dftool, fitool, difftool}
}
