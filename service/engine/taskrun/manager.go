package taskrun

import (
	"context"
	"fmt"

	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun/inprocess"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	taskruntask "trpc.group/trpc-go/trpc-agent-go/tool/taskrun"
)

// Manager 封装后台 taskrun 运行时服务、工具包装层、状态栏格式化与守卫钩子。
type Manager struct {
	service    *inprocess.Service
	controller taskrun.Controller
	sessions   session.Service
	tools      []tool.Tool
}

// New 创建并启动进程内 taskrun 服务，同时装配带包装的 taskrun 工具集。
// 必须在 runner 初始化之后调用（inprocess.Service 持有该 runner）。
func New(r runner.Runner, defaultAgentName string, sess session.Service) (*Manager, error) {
	service, err := inprocess.NewService(r)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize task run service: %w", err)
	}
	// 使用 Background ctx，避免单轮 turn 结束时误杀仍在后台运行的 Worker
	service.Start(context.Background())

	raw := taskruntask.NewTools(
		service,
		taskruntask.WithDefaultAgentName(defaultAgentName),
		taskruntask.WithSessionService(sess),
	)
	wrapped, err := WrapTools(raw.All(), service, sess)
	if err != nil {
		_ = service.Close()
		return nil, fmt.Errorf("failed to wrap task run tools: %w", err)
	}
	return &Manager{
		service:    service,
		controller: service,
		sessions:   sess,
		tools:      wrapped,
	}, nil
}

// NewWithController 基于外部 Controller 构造 Manager，供单元测试与拓扑断言复用。
func NewWithController(ctrl taskrun.Controller, defaultAgentName string, sess session.Service) (*Manager, error) {
	var opts []taskruntask.Option
	if defaultAgentName != "" {
		opts = append(opts, taskruntask.WithDefaultAgentName(defaultAgentName))
	}
	if sess != nil {
		opts = append(opts, taskruntask.WithSessionService(sess))
	}
	raw := taskruntask.NewTools(ctrl, opts...)
	wrapped, err := WrapTools(raw.All(), ctrl, sess)
	if err != nil {
		return nil, fmt.Errorf("failed to wrap task run tools: %w", err)
	}
	return &Manager{
		controller: ctrl,
		sessions:   sess,
		tools:      wrapped,
	}, nil
}

// Close 停止进程内后台任务服务并等待在跑 Worker 收尾。
func (m *Manager) Close() error {
	if m == nil || m.service == nil {
		return nil
	}
	return m.service.Close()
}

// Tools 返回包装后的 taskrun 工具切片副本，防止调用方 append 改写内部切片。
func (m *Manager) Tools() []tool.Tool {
	if m == nil || len(m.tools) == 0 {
		return nil
	}
	out := make([]tool.Tool, len(m.tools))
	copy(out, m.tools)
	return out
}

// List 查询符合过滤条件的后台任务运行快照。
func (m *Manager) List(ctx context.Context, filter taskrun.ListFilter) ([]taskrun.Run, error) {
	if m == nil || m.controller == nil {
		return nil, nil
	}
	return m.controller.List(ctx, filter)
}

// Get 查询单个后台任务的最新运行快照。
func (m *Manager) Get(ctx context.Context, runID string) (*taskrun.Run, error) {
	if m == nil || m.controller == nil {
		return nil, taskrun.ErrRunNotFound
	}
	return m.controller.Get(ctx, runID)
}

// Wait 阻塞等待指定后台任务进入终态。
func (m *Manager) Wait(ctx context.Context, runID string) (*taskrun.Run, error) {
	if m == nil || m.controller == nil {
		return nil, taskrun.ErrRunNotFound
	}
	return m.controller.Wait(ctx, runID)
}
