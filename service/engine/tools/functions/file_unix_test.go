//go:build unix

package functionTools

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGrepAndGlobSkipFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.go"), []byte("package main\n// needle\n"), 0644); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(dir, "pipe.go")
	if err := syscall.Mkfifo(fifoPath, 0644); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}

	// Grep 与 Glob 遍历含命名管道的目录时应直接跳过非常规文件，绝不能阻塞挂死。
	grepRes, err := SearchInFile(context.Background(), searchInFileRequest{
		Path:  dir,
		Regex: "needle",
		Glob:  "*.go",
	})
	if err != nil {
		t.Fatalf("SearchInFile with FIFO: %v", err)
	}
	if _, ok := grepRes["0"]; !ok {
		t.Fatalf("expected match from ok.go, got %#v", grepRes)
	}

	globRes, err := Glob(context.Background(), globRequest{
		Pattern: "*.go",
		Root:    dir,
	})
	if err != nil {
		t.Fatalf("Glob with FIFO: %v", err)
	}
	if globRes["Matches"] == "" || filepath.Base(fifoPath) == globRes["Matches"] {
		t.Fatalf("unexpected Glob result: %#v", globRes)
	}
}
