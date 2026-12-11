package localexec

import (
	"context"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// 工具名遵循 command_* snake_case 规范；因工具集名为空，框架直接暴露裸工具名。
const (
	runToolName       = "command_run"
	statusToolName    = "command_status"
	outputToolName    = "command_output"
	interveneToolName = "command_intervene"
	killToolName      = "command_kill"
)

// LocalExecToolSet 封装本地命令执行工具集（空名称使框架直接暴露裸工具名，不加前缀）。
type LocalExecToolSet struct {
	name string
	mgr  *Manager
}

func (l *LocalExecToolSet) Tools(context.Context) []tool.Tool {
	return getTools(l.mgr)
}

// Close 终止所有运行中的命令并等待收尾协程退出。
func (l *LocalExecToolSet) Close() error {
	return l.mgr.Close()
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
