package functionTools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/otiai10/copy"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

const (
	listDirToolName  string = "list_dir"
	makeDirToolName  string = "make_dir"
	copyPathToolName string = "copy_path"
	movePathToolName string = "move_path"
	globToolName     string = "glob"
)

type fileInfo struct {
	Name     string      `json:"name"`
	Size     int64       `json:"size"`
	IsDir    bool        `json:"is_dir"`
	Mode     os.FileMode `json:"mode"`
	ModeTime string      `json:"mod_time"`
}

// ListDir 列出指定目录下的文件和子目录。
func ListDir(ctx context.Context, req struct {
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

// MakeDir 创建目录，支持递归创建父目录。
func MakeDir(ctx context.Context, req struct {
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

// CopyPath 复制文件或目录。
func CopyPath(ctx context.Context, req struct {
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

// MovePath 移动或重命名文件或目录，支持跨设备降级复制删除。
func MovePath(ctx context.Context, req struct {
	OldPath string `json:"oldPath" jsonschema:"description=要移动或重命名的文件或目录的原路径。"`
	NewPath string `json:"newPath" jsonschema:"description=要移动或重命名的文件或目录的新路径。"`
}) (map[string]string, error) {
	if req.OldPath == "" || req.NewPath == "" {
		return nil, errors.New("`oldPath` and `newPath` can't be empty!")
	}
	if req.OldPath == req.NewPath {
		return nil, errors.New("`oldPath` and `newPath` can't be the same!")
	}
	if err := os.Rename(req.OldPath, req.NewPath); err == nil {
		return map[string]string{
			"old_path": req.OldPath,
			"new_path": req.NewPath,
		}, nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return nil, err
	}
	// 跨设备时先删除已存在目标避免目录合并，再复制并删除源路径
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

func Glob(ctx context.Context, req struct {
	Regex string `json:"regex" jsonschema:"description=要搜索的正则表达式。"`
	Root  string `json:"root" jsonschema:"description=要搜索的起始路径。默认为当前目录。"`
	Depth int    `json:"depth" jsonschema:"description=搜索深度，默认为0表示同目录，如果传入-1，则无深度限制。"`
}) (map[string]string, error) {
	if req.Depth < -1 {
		return nil, errors.New("`depth` must be -1 (for unlimited) or a non-negative integer")
	}
	if req.Root == "" {
		req.Root = "."
	}
	_, err := os.Stat(req.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("path does not exist: %w", err)
		}
		return nil, fmt.Errorf("failed to stat path: %w", err)
	}
	regex_p, err := regexp.Compile(req.Regex)
	if err != nil {
		return nil, fmt.Errorf("invalid regex pattern: %w", err)
	}
	mathesFiles := []string{}
	err = filepath.WalkDir(req.Root, func(path string, d os.DirEntry, err error) error {
		rel, err := filepath.Rel(req.Root, path)
		if err != nil {
			return err
		}
		if rel != "." {
			depth := len(strings.Split(rel, string(os.PathSeparator))) - 1
			if depth > req.Depth && req.Depth >= 0 {
				return filepath.SkipDir
			}
		}
		if !d.IsDir() {
			if regex_p.MatchString(d.Name()) {
				mathesFiles = append(mathesFiles, path)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk directory: %w", err)
	}
	jsonBytes, err := json.Marshal(mathesFiles)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal results: %w", err)
	}
	return map[string]string{
		"matches": string(jsonBytes),
	}, nil
}

// GetFileSystemTools 返回文件系统操作工具集合。
func GetFileSystemTools() []tool.Tool {
	listDirTool := function.NewFunctionTool(
		ListDir,
		function.WithName(listDirToolName),
		function.WithDescription("列出指定目录下的文件和子目录"),
	)
	makeDirTool := function.NewFunctionTool(
		MakeDir,
		function.WithName(makeDirToolName),
		function.WithDescription("创建目录，支持递归创建父目录"),
	)
	copyPathTool := function.NewFunctionTool(
		CopyPath,
		function.WithName(copyPathToolName),
		function.WithDescription("复制文件或目录，支持跨设备复制"),
	)
	movePathTool := function.NewFunctionTool(
		MovePath,
		function.WithName(movePathToolName),
		function.WithDescription("移动或重命名文件或目录，支持跨设备移动"),
	)
	globTool := function.NewFunctionTool(
		Glob,
		function.WithName(globToolName),
		function.WithDescription("按正则表达式搜索文件名，支持指定根目录和搜索深度"),
	)
	return []tool.Tool{listDirTool, makeDirTool, copyPathTool, movePathTool, globTool}
}
