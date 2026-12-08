package engine

import (
	"HackerTeam/service/engine/config"
	"context"
	"errors"
	"fmt"

	"HackerTeam/service/engine/tools/toolsets"
	ag "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun/inprocess"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/skill"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/taskrun"
)

// newRunner 装配 Operator/Worker 工厂、ManagedRunner 与后台 taskrun 服务。
func (e *Engine) newRunner() error {
	Runner := runner.NewRunnerWithAgentFactory(
		(*e).Agentname,
		string(operatorName),
		func(ctx context.Context, ro ag.RunOptions) (ag.Agent, error) {
			if err := e.reload(); err != nil {
				return nil, err
			}
			return e.initOperator()
		},
		// Worker 工厂仅原子读取 reload 发布的实例，避免并发 spawn 重复重载配置
		runner.WithAgentFactory(string(workerName), func(ctx context.Context, ro ag.RunOptions) (ag.Agent, error) {
			worker := (*e).worker.Load()
			if worker == nil {
				return nil, fmt.Errorf("worker is not initialized")
			}
			return worker, nil
		}),
		runner.WithSessionService((*e).SessionService_p),
		runner.WithMemoryService((*e).SqliteMemoryService),
	)
	// 自构造的 runner 必然实现 ManagedRunner，断言失败视为框架契约回归
	mr, ok := Runner.(runner.ManagedRunner)
	if !ok {
		return errors.New("runner does not implement ManagedRunner (framework contract regression)")
	}
	(*e).AgentRunner_p = &Agentrunner{
		Runner: mr,
		Stream: e.config.snapshot().Model.Stream,
	}

	// taskService 直接持有 runner，必须在 runner 创建之后构造
	service, err := inprocess.NewService(Runner)
	if err != nil {
		return fmt.Errorf("failed to initialize task run service: %w", err)
	}
	// 使用 Background ctx，防止单轮 turn 结束误杀后台在跑的 Worker
	service.Start(context.Background())
	tools := taskrun.NewTools(
		service,
		taskrun.WithDefaultAgentName(string(workerName)),
		taskrun.WithSessionService((*e).SessionService_p),
	)
	(*e).taskService = service
	(*e).taskTools = &tools
	return nil
}

// reload 在每次 Operator 运行前重载配置、对齐 MCP 工具集，并重建技能索引与 Worker 实例。
func (e *Engine) reload() error {
	e.LoadConfig()
	e.refreshMCPFromConfig()

	repo, err := e.skillRepository()
	if err != nil {
		return fmt.Errorf("failed to index skills: %w", err)
	}
	(*e).skillsRepo = repo

	worker, err := e.initWorker()
	if err != nil {
		return fmt.Errorf("failed to build worker: %w", err)
	}
	(*e).worker.Store(worker)
	return nil
}

func (e *Engine) skillRepository() (*skill.FSRepository, error) {
	return skill.NewFSRepository((*e).SkillsFolderPath)
}

// loadMCPFromConfig 根据配置生成启用的惰性 MCP ToolSet 列表，并为未命名项分配默认名。
func (e *Engine) loadMCPFromConfig() []tool.ToolSet {
	cfg := e.config.snapshot()
	latestmcps := []tool.ToolSet{}
	idx := 0
	for _, mcpConfig := range cfg.HttpMcp {
		if mcpConfig.Enabled == true {
			if mcpConfig.Name == "" {
				mcpConfig.Name = fmt.Sprintf("mcp_%d", idx)
			}
			latestmcps = append(latestmcps, toolsets.HttpMCP(mcpConfig))
			idx++
		}
	}
	for _, stdinMcpConfig := range cfg.StdinMcp {
		if stdinMcpConfig.Enabled == true {
			if stdinMcpConfig.Name == "" {
				stdinMcpConfig.Name = fmt.Sprintf("mcp_%d", idx)
			}
			latestmcps = append(latestmcps, toolsets.StdinMCP(stdinMcpConfig))
			idx++
		}
	}
	return latestmcps
}

// diffMCPtoolsets 按名称增量对齐 MCP 工具集：同名复用，移除或改名时关闭旧实例。
func (e *Engine) diffMCPtoolsets(latestmcps []tool.ToolSet) {

	common := []tool.ToolSet{}
	new := []tool.ToolSet{}
	for _, latestItem := range latestmcps {
		for _, runningItem := range (*e).mcpToolsets {
			if runningItem.Name() == latestItem.Name() {
				common = append(common, runningItem)
			}
		}
	}

	// common 为空时必须整批关闭，否则 else 分支无法匹配任何旧实例导致泄漏
	if len(common) == 0 {
		for _, ts := range (*e).mcpToolsets {
			ts.Close()
		}
		(*e).mcpToolsets = latestmcps
	} else {
		for _, running := range (*e).mcpToolsets {
			for i := 0; i < len(common); i++ {
				if common[i].Name() == running.Name() {
					break
				}
				if i == len(common)-1 {
					running.Close()
				}
			}
		}
		for _, latest := range latestmcps {
			for i := 0; i < len(common); i++ {
				if common[i].Name() == latest.Name() {
					break
				}
				if i == len(common)-1 {
					new = append(new, latest)
				}
			}
		}
		new = append(new, common...)
		(*e).mcpToolsets = new
	}
}

func (e *Engine) refreshMCPFromConfig() {
	// loadMCPFromConfig 返回的均为未连接惰性实例，未启用项直接丢弃即可，无需 Close
	e.diffMCPtoolsets(e.loadMCPFromConfig())
}

// LoadConfig 热重载配置文件；失败时仅发出告警并沿用上一代配置，不阻断当前会话。
func (e *Engine) LoadConfig() {
	c, err := config.LoadConfig((*e).HackerTeamConfigPath)
	if err != nil {
		(*e).setNotice(NoticeWarning, fmt.Sprintf("config reload failed, using previous config: %v", err))
		return
	}
	(*e).config.replace(c)
}
