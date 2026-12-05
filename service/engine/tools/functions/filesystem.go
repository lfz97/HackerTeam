package functionTools

import (
	"HackerTeam/service/engine/tools/modeltext"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/otiai10/copy"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

const (
	lsToolName    string = "LS"
	mkdirToolName string = "Mkdir"
	cpToolName    string = "CP"
	mvToolName    string = "MV"
	globToolName  string = "Glob"
)

// skipDirs 目录遍历默认跳过的依赖与版本库目录，Glob 与 Grep 共用。
var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
}

// skipDirsFS 在 fs.ReadDir 阶段剔除 skipDirs，供 doublestar.GlobWalk 在保留
// 路径前缀剪枝的同时跳过版本库与依赖目录。
type skipDirsFS struct {
	fs.FS
}

func (s skipDirsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if skipDirs[name] {
		return nil, nil
	}
	entries, err := fs.ReadDir(s.FS, name)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && skipDirs[e.Name()] {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func normalizeGlobPattern(pattern string) (string, error) {
	clean := strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	clean = strings.TrimPrefix(clean, "/")
	if clean != "" && !doublestar.ValidatePattern(clean) {
		return "", fmt.Errorf("invalid glob pattern: %s", pattern)
	}
	return clean, nil
}

// fileInfo 是 LS 返回的单条目录项信息
type fileInfo struct {
	Name     string      `json:"Name"`
	Size     int64       `json:"Size"`
	IsDir    bool        `json:"IsDir"`
	Mode     os.FileMode `json:"Mode"`
	ModeTime string      `json:"ModTime"`
}

// 列出指定目录下的文件和子目录
func LS(ctx context.Context, req struct {
	Path string `json:"Path" jsonschema:"description=Path of the directory to list. Defaults to the current directory."`
}) (map[string]string, error) {
	if req.Path == "" {
		req.Path = "."
	}
	files, err := os.ReadDir(req.Path)
	if err != nil {
		return nil, err
	}
	fileInfos := make([]fileInfo, 0, len(files))
	for _, file := range files {
		info, err := file.Info()
		if err != nil {
			return nil, err
		}
		f := fileInfo{
			Name:     info.Name(),
			Size:     info.Size(),
			IsDir:    info.IsDir(),
			Mode:     info.Mode(),
			ModeTime: info.ModTime().String(),
		}
		fileInfos = append(fileInfos, f)
	}
	jsonBytes, err := json.Marshal(fileInfos)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Files": string(jsonBytes),
	}, nil
}

// 创建目录
func Mkdir(ctx context.Context, req struct {
	Path    string `json:"Path" jsonschema:"description=Path of the directory to create."`
	Parents bool   `json:"Parents" jsonschema:"description=Create parent directories automatically. Defaults to false."`
}) (map[string]string, error) {
	if req.Path == "" {
		return nil, errors.New("`path` can't be empty!")
	}
	if req.Parents {
		err := os.MkdirAll(req.Path, 0755)
		if err != nil {
			return nil, err
		}
	} else {
		err := os.Mkdir(req.Path, 0755)
		if err != nil {
			return nil, err
		}
	}
	return map[string]string{
		"Created": req.Path,
	}, nil
}

// 复制文件或目录
func Copy(ctx context.Context, req struct {
	Src string `json:"Src" jsonschema:"description=Path of the source file or directory."`
	Dst string `json:"Dst" jsonschema:"description=Path of the destination file or directory."`
}) (map[string]string, error) {
	if req.Src == "" || req.Dst == "" {
		return nil, errors.New("`src` and `dst` can't be empty!")
	}
	if req.Src == req.Dst {
		return nil, errors.New("`src` and `dst` can't be the same!")
	}
	if _, err := os.Stat(req.Src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("source path does not exist: %w", err)
		}
		return nil, fmt.Errorf("failed to stat source: %w", err)
	}
	if err := copy.Copy(req.Src, req.Dst); err != nil {
		return nil, fmt.Errorf("failed to copy: %w", err)
	}
	return map[string]string{
		"Copied": fmt.Sprintf("%s → %s", req.Src, req.Dst),
	}, nil
}

// 移动或重命名文件或目录
func MV(ctx context.Context, req struct {
	OldPath string `json:"OldPath" jsonschema:"description=Original path of the file or directory to move or rename."`
	NewPath string `json:"NewPath" jsonschema:"description=New path of the file or directory."`
}) (map[string]string, error) {
	if req.OldPath == "" || req.NewPath == "" {
		return nil, errors.New("`oldPath` and `newPath` can't be empty!")
	}
	if req.OldPath == req.NewPath {
		return nil, errors.New("`oldPath` and `newPath` can't be the same!")
	}
	// 同设备直接重命名
	if err := os.Rename(req.OldPath, req.NewPath); err == nil {
		return map[string]string{
			"OldPath": req.OldPath,
			"NewPath": req.NewPath,
		}, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return nil, err
	}
	// 跨设备移动：先删目标（避免合并），复制源，再删源
	if err := os.RemoveAll(req.NewPath); err != nil {
		return nil, fmt.Errorf("failed to remove existing destination: %w", err)
	}
	if err := copy.Copy(req.OldPath, req.NewPath); err != nil {
		return nil, fmt.Errorf("failed to copy across devices: %w", err)
	}
	if err := os.RemoveAll(req.OldPath); err != nil {
		return nil, fmt.Errorf("source was moved but could not be removed: %w", err)
	}
	return map[string]string{
		"Moved": fmt.Sprintf("%s → %s", req.OldPath, req.NewPath),
	}, nil
}

type globRequest struct {
	Pattern string `json:"Pattern" jsonschema:"description=Standard glob pattern to match file paths (supports **, *, ?, [abc], {a,b}, e.g. '**/*.go', '*.md')."`
	Root    string `json:"Root" jsonschema:"description=Directory path to start searching from. Defaults to the current directory."`
}

const maxGlobScanMatches = 50000

var errGlobScanCap = errors.New("glob scan cap reached")

func Glob(ctx context.Context, req globRequest) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Pattern == "" {
		return nil, errors.New("`Pattern` cannot be empty")
	}
	if req.Root == "" {
		req.Root = "."
	}
	cleanPattern, err := normalizeGlobPattern(req.Pattern)
	if err != nil {
		return nil, err
	}
	if cleanPattern == "" {
		return nil, errors.New("`Pattern` cannot be empty")
	}

	info, err := os.Stat(req.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("path does not exist: %w", err)
		}
		return nil, fmt.Errorf("failed to stat path: %w", err)
	}

	matchedFiles := []string{}
	totalMatches := 0
	scanCapped := false
	// Matches 是外层 map 里的 JSON 数组字符串：外层再经一次 json.Marshal 转义引号与反斜杠。
	// "\"[]\"" 占 4 字节，每项外层真实增量 = modeltext.Size(string(itemBytes)) - 2 (+1 逗号)。
	outerBudget := 4
	truncated := false
	const overheadReserve = 512

	collect := func(fullPath string) error {
		totalMatches++
		if truncated {
			if totalMatches >= maxGlobScanMatches {
				scanCapped = true
				return errGlobScanCap
			}
			return nil
		}
		itemBytes, err := json.Marshal(fullPath)
		if err != nil {
			return err
		}
		extra := modeltext.Size(string(itemBytes)) - 2
		if len(matchedFiles) > 0 {
			extra++ // comma
		}
		if outerBudget+extra > modeltext.MaxInlineBytes-overheadReserve {
			truncated = true
			return nil
		}
		matchedFiles = append(matchedFiles, fullPath)
		outerBudget += extra
		return nil
	}

	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return map[string]string{"Matches": "[]"}, nil
		}
		matched, err := doublestar.Match(cleanPattern, filepath.Base(req.Root))
		if err != nil {
			return nil, fmt.Errorf("invalid glob pattern: %w", err)
		}
		if matched {
			if err := collect(req.Root); err != nil && !errors.Is(err, errGlobScanCap) {
				return nil, err
			}
		}
	} else {
		fsys := skipDirsFS{FS: os.DirFS(req.Root)}
		err = doublestar.GlobWalk(fsys, cleanPattern, func(rel string, d fs.DirEntry) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// WithFilesOnly + WithNoFollow 下软链接/FIFO/socket 仍会进回调，只保留常规文件（或指向常规文件的软链接）。
			if !d.Type().IsRegular() {
				if d.Type()&fs.ModeSymlink == 0 {
					return nil
				}
				fi, statErr := os.Stat(filepath.Join(req.Root, filepath.FromSlash(rel)))
				if statErr != nil || !fi.Mode().IsRegular() {
					return nil
				}
			}
			return collect(filepath.Join(req.Root, filepath.FromSlash(rel)))
		}, doublestar.WithFilesOnly(), doublestar.WithNoFollow())
		if err != nil && !errors.Is(err, errGlobScanCap) {
			return nil, err
		}
	}

	jsonBytes, err := json.Marshal(matchedFiles)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal results: %w", err)
	}
	res := map[string]string{
		"Matches": string(jsonBytes),
	}
	if truncated {
		res["Truncated"] = "true"
		totalStr := fmt.Sprintf("%d", totalMatches)
		if scanCapped {
			totalStr += "+"
		}
		res["TotalMatches"] = totalStr
		res["Note"] = fmt.Sprintf(
			"Result truncated at the %d-byte inline budget after %d files (%s matches in total). Narrow the glob pattern.",
			modeltext.MaxInlineBytes, len(matchedFiles), totalStr)
	}
	return res, nil
}

// 获取文件系统相关工具集合
func GetFileSystemTools() []tool.Tool {
	lstool := function.NewFunctionTool(
		LS,
		function.WithName(lsToolName),
		function.WithDescription("List the files and subdirectories in the specified directory."),
	)
	mkdirTool := function.NewFunctionTool(
		Mkdir,
		function.WithName(mkdirToolName),
		function.WithDescription("Create a directory, optionally creating parent directories recursively."),
	)
	copyTool := function.NewFunctionTool(
		Copy,
		function.WithName(cpToolName),
		function.WithDescription("Copy a file or directory, including across devices."),
	)
	mvTool := function.NewFunctionTool(
		MV,
		function.WithName(mvToolName),
		function.WithDescription("Move or rename a file or directory, including across devices."),
	)
	globTool := function.NewFunctionTool(
		Glob,
		function.WithName(globToolName),
		function.WithDescription("Find files matching a standard glob pattern (doublestar syntax: *, **, ?, {a,b}), automatically skipping .git and node_modules."),
	)
	return []tool.Tool{lstool, mkdirTool, copyTool, mvTool, globTool}
}
