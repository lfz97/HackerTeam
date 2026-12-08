package localexec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"HackerTeam/service/engine/tools/modeltext"
)

const (
	inlineMaxBytes = modeltext.MaxInlineBytes
	previewBytes   = 2 << 10
	spillDirName   = "tool-outputs"
	spillMaxAge    = 24 * time.Hour
	// 须与 engine 的 outputDir / toolOutputDir 常量保持一致
	engineOutputDirName = "output"
	spillExt            = ".output" // GC 只认此后缀
	spillTimeLayout     = "20060102-150405"
)

// gcOnce 保证进程内仅自动 GC 一次，避免每次落盘扫描目录。
var gcOnce sync.Once

var spillSeq atomic.Uint64

// spillDir 返回并确保落盘目录存在。
func spillDir() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to resolve executable path: %w", err)
	}
	dir := filepath.Join(filepath.Dir(exePath), engineOutputDirName, spillDirName)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("failed to create spill directory %s: %w", dir, err)
	}
	return dir, nil
}

// spill 将超限输出原子写入 <id>.<时间戳>.<seq>.output（防同 id 覆盖并供 GC 判定新旧），首次调用触发 GC。
func spill(id string, data []byte) (string, error) {
	gcOnce.Do(func() { _, _ = gcSpillDir(spillMaxAge) })

	dir, err := spillDir()
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s.%s.%d%s", id, time.Now().Format(spillTimeLayout), spillSeq.Add(1), spillExt)
	path := filepath.Join(dir, name)
	// 原子写入避免读到半成品，残留 .tmp 由 GC 回收
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return "", fmt.Errorf("failed to write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", fmt.Errorf("failed to replace %s: %w", path, err)
	}
	return path, nil
}

// preview 返回对齐 UTF-8 rune 边界的头部预览。
func preview(data []byte) []byte {
	if len(data) <= previewBytes {
		return data
	}
	return modeltext.TrimPartialRune(data[:previewBytes])
}

// gcSpillDir 按文件名时间戳清理过期落盘文件（不依赖 mtime，无法解析的文件跳过以防误删）。
func gcSpillDir(maxAge time.Duration) (int, error) {
	dir, err := spillDir()
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("failed to read %s: %w", dir, err)
	}
	cutoff := time.Now().Add(-maxAge)
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		// 同步回收原子写崩溃残留的 .tmp 文件
		stem := strings.TrimSuffix(e.Name(), ".tmp")
		if filepath.Ext(stem) != spillExt {
			continue
		}
		created, ok := spillCreatedAt(stem)
		if !ok || created.After(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			n++
		}
	}
	return n, nil
}

// spillCreatedAt 从落盘文件名倒数第二段解析创建时间，不假设 id 格式。
func spillCreatedAt(stem string) (time.Time, bool) {
	parts := strings.Split(strings.TrimSuffix(stem, spillExt), ".")
	if len(parts) < 3 {
		return time.Time{}, false
	}
	ts, err := time.ParseInLocation(spillTimeLayout, parts[len(parts)-2], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}
