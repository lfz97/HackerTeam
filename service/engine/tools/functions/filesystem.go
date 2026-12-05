package functionTools

import (
	"HackerTeam/service/engine/tools/modeltext"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// walkFiles 遍历 root（支持单文件或目录），跳过 .git 与 node_modules。
// pattern 非空时按 doublestar/v4 语法过滤相对路径；matchBaseOnly 为 true 且
// pattern 不含 '/'（例如 Grep 的 "*.go" 扩展名过滤）时补全 "**/" 前缀以覆盖子目录。
func walkFiles(root, pattern string, matchBaseOnly bool, fn func(path string) error) error {
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("path does not exist: %w", err)
		}
		return fmt.Errorf("failed to stat path: %w", err)
	}

	effPattern := strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	if effPattern != "" {
		if !doublestar.ValidatePattern(effPattern) {
			return fmt.Errorf("invalid glob pattern: %s", pattern)
		}
		if matchBaseOnly && !strings.Contains(effPattern, "/") && effPattern != "**" {
			effPattern = "**/" + effPattern
		}
	}

	if !info.IsDir() {
		if effPattern != "" {
			target := filepath.Base(root)
			if strings.Contains(strings.TrimPrefix(filepath.ToSlash(pattern), "./"), "/") {
				target = filepath.ToSlash(root)
			}
			matched, err := doublestar.Match(effPattern, target)
			if err != nil {
				return fmt.Errorf("invalid glob pattern: %w", err)
			}
			if !matched {
				return nil
			}
		}
		return fn(root)
	}

	return filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == root {
				return walkErr
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if effPattern != "" {
			matched, err := doublestar.Match(effPattern, filepath.ToSlash(rel))
			if err != nil {
				return fmt.Errorf("invalid glob pattern: %w", err)
			}
			if !matched {
				return nil
			}
		}
		return fn(path)
	})
}

// fileInfo 是 LS 返回的单条目录项信息
type fileInfo struct {
	Name     string      `json:"name"`
	Size     int64       `json:"size"`
	IsDir    bool        `json:"is_dir"`
	Mode     os.FileMode `json:"mode"`
	ModeTime string      `json:"mod_time"`
}

// 列出指定目录下的文件和子目录
func LS(ctx context.Context, req struct {
	Path string `json:"path" jsonschema:"description=要列出文件的目录路径。默认为当前目录。"`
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
		"files": string(jsonBytes),
	}, nil
}

// 创建目录
func Mkdir(ctx context.Context, req struct {
	Path    string `json:"path" jsonschema:"description=要创建的目录路径。"`
	Parents bool   `json:"parents" jsonschema:"description=是否自动创建父目录。默认为false。"`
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
		"created": req.Path,
	}, nil
}

// 复制文件或目录
func Copy(ctx context.Context, req struct {
	Src string `json:"src" jsonschema:"description=源文件或目录路径。"`
	Dst string `json:"dst" jsonschema:"description=目标文件或目录路径。"`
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
		"copied": fmt.Sprintf("%s → %s", req.Src, req.Dst),
	}, nil
}

// 移动或重命名文件或目录
func MV(ctx context.Context, req struct {
	OldPath string `json:"oldPath" jsonschema:"description=要移动或重命名的文件或目录的原路径。"`
	NewPath string `json:"newPath" jsonschema:"description=要移动或重命名的文件或目录的新路径。"`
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
			"old_path": req.OldPath,
			"new_path": req.NewPath,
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
		"moved": fmt.Sprintf("%s → %s", req.OldPath, req.NewPath),
	}, nil
}

type globRequest struct {
	Pattern string `json:"pattern" jsonschema:"description=标准 glob 匹配模式（支持 **、*、?、[abc]、{a,b}，如 '**/*.go'、'*.md'）。"`
	Root    string `json:"root" jsonschema:"description=要搜索的起始路径。默认为当前目录。"`
}

func Glob(ctx context.Context, req globRequest) (map[string]string, error) {
	if req.Pattern == "" {
		return nil, errors.New("`pattern` cannot be empty")
	}
	if req.Root == "" {
		req.Root = "."
	}

	matchedFiles := []string{}
	totalMatches := 0
	budget := 2 // "[]"
	truncated := false
	err := walkFiles(req.Root, req.Pattern, false, func(path string) error {
		totalMatches++
		if truncated {
			return nil
		}
		itemBytes, err := json.Marshal(path)
		if err != nil {
			return err
		}
		extra := len(itemBytes)
		if len(matchedFiles) > 0 {
			extra++
		}
		if modeltext.Size(strings.Repeat("x", budget+extra)) > modeltext.MaxInlineBytes-512 {
			truncated = true
			return nil
		}
		matchedFiles = append(matchedFiles, path)
		budget += extra
		return nil
	})
	if err != nil {
		return nil, err
	}

	jsonBytes, err := json.Marshal(matchedFiles)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal results: %w", err)
	}
	res := map[string]string{
		"matches": string(jsonBytes),
	}
	if truncated {
		res["truncated"] = "true"
		res["totalMatches"] = fmt.Sprintf("%d", totalMatches)
		res["note"] = fmt.Sprintf(
			"Result truncated at the %d-byte inline budget after %d files; %d matches in total. Narrow the glob pattern.",
			modeltext.MaxInlineBytes, len(matchedFiles), totalMatches)
	}
	return res, nil
}

// 获取文件系统相关工具集合
func GetFileSystemTools() []tool.Tool {
	lstool := function.NewFunctionTool(
		LS,
		function.WithName(lsToolName),
		function.WithDescription("列出指定目录下的文件和子目录"),
	)
	mkdirTool := function.NewFunctionTool(
		Mkdir,
		function.WithName(mkdirToolName),
		function.WithDescription("创建目录，支持递归创建父目录"),
	)
	copyTool := function.NewFunctionTool(
		Copy,
		function.WithName(cpToolName),
		function.WithDescription("复制文件或目录，支持跨设备复制"),
	)
	mvTool := function.NewFunctionTool(
		MV,
		function.WithName(mvToolName),
		function.WithDescription("移动或重命名文件或目录，支持跨设备移动"),
	)
	globTool := function.NewFunctionTool(
		Glob,
		function.WithName(globToolName),
		function.WithDescription("使用标准 glob 语法（支持 **、*、?、{a,b}）搜索文件，自动跳过 .git 和 node_modules 目录"),
	)
	return []tool.Tool{lstool, mkdirTool, copyTool, mvTool, globTool}
}
