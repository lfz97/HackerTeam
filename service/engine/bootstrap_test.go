package engine

import (
	stdlog "log"
	"os"
	"path/filepath"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/log"
)

func TestRedirectFrameworkLogFallsBackToDiscard(t *testing.T) {
	oldDefault, oldContext, oldStd := log.Default, log.ContextDefault, stdlog.Writer()
	defer func() {
		log.Default, log.ContextDefault = oldDefault, oldContext
		stdlog.SetOutput(oldStd)
	}()

	// 用普通文件作父目录触发 ENOTDIR，避免 root 环境下只读目录权限测试失效
	tmp := t.TempDir()
	parent := filepath.Join(tmp, "notadir")
	if err := os.WriteFile(parent, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := &BootEnv{ConfigFolderPath: parent}
	env.redirectFrameworkLog()

	if env.LogFile != nil {
		t.Fatalf("LogFile 应保持 nil（打开失败时无句柄可持有），got %v", env.LogFile)
	}
	if len(env.Notices) != 1 || env.Notices[0].Kind != NoticeWarning {
		t.Fatalf("打开失败应推送 1 条 warning notice，got %+v", env.Notices)
	}
	if stdlog.Writer() == os.Stderr {
		t.Fatal("标准库 log 未被重定向（仍指向 os.Stderr）：静默放弃路径复活了")
	}
	if log.Default == nil || log.ContextDefault == nil {
		t.Fatal("框架 logger 被置空：丢弃路径也必须给出可用的 logger")
	}
}
