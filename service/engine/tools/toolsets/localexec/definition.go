package localexec

import (
	"context"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// LocalExecToolSet 封装本地命令执行工具集（空名称使框架直接暴露裸工具名，不加前缀）。
type LocalExecToolSet struct {
	name string
	mgr  *Manager
}

func (l *LocalExecToolSet) Tools(context.Context) []tool.Tool {
	return getTools(l.mgr)
}

// Close 终止所有命令并清空任务注册表。
func (l *LocalExecToolSet) Close() error {
	// 先拷贝 ID 列表并释放读锁再逐个 Kill，避免与 Kill 内的 job 锁产生锁序死锁
	l.mgr.mu.RLock()
	ids := make([]string, 0, len(l.mgr.jobs))
	for id := range l.mgr.jobs {
		ids = append(ids, id)
	}
	l.mgr.mu.RUnlock()
	for _, id := range ids {
		l.mgr.Kill(id)
	}
	l.mgr.mu.Lock()
	defer l.mgr.mu.Unlock()
	l.mgr.jobs = map[string]*Job{}
	return nil
}

func (l *LocalExecToolSet) Name() string {
	return l.name
}

func LocalExec() tool.ToolSet {
	return &LocalExecToolSet{
		name: "",
		mgr:  &Manager{jobs: map[string]*Job{}},
	}
}
