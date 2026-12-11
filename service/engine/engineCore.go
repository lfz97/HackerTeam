package engine

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"HackerTeam/service/engine/config"
	"HackerTeam/service/engine/observability"
	"HackerTeam/service/engine/taskrun"
	"github.com/google/uuid"
	"trpc.group/trpc-go/trpc-agent-go/agent/extension/goal"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/log"
	"trpc.group/trpc-go/trpc-agent-go/memory"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/skill"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// turnShutdownTimeout 是 Shutdown 等待在途 turn goroutine 退出的上限。
const turnShutdownTimeout = 2 * time.Second

type Agentrunner struct {
	// 使用 ManagedRunner 以支持按 requestID 取消在途运行
	Runner runner.ManagedRunner
}

type configStore struct {
	mu      sync.RWMutex
	current *config.Config
}

func (s *configStore) replace(c *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = c
}

// snapshot 返回当前配置快照；返回对象不得原地修改。
func (s *configStore) snapshot() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// Engine 管理引擎运行时资产、会话状态与 UI 可观察状态。
type Engine struct {
	config               configStore
	Agentname            string
	CWD                  string
	ExeDir               string
	ConfigFolderPath     string
	HackerTeamConfigPath string
	AgentRunner_p        *Agentrunner
	SessionService_p     session.Service
	SqliteMemoryService  memory.Service
	FrameworkLogFile_p   *os.File // 持有日志文件句柄防止被 GC 回收关闭

	EnvPrompt           string
	VulnConsensusPrompt string
	OutputDir           string

	SessionId string

	builtinTools []tool.Tool
	execToolSet  tool.ToolSet // Operator 与 Worker 共享的常驻 localexec 作业表，jobs 可跨轮续查
	mcpToolsets  []tool.ToolSet

	skillsRepo *skill.FSRepository

	// 由 reload 在主 goroutine 构造后原子发布，taskrun 工厂只读它以避免并发构建
	worker atomic.Pointer[llmagent.LLMAgent]

	tasks *taskrun.Manager

	SkillsFolderPath string

	// 进程级可观测服务，仅在 Init 装配启动；不进 flush 以免二次 Start 重复导出
	ob observability.ObserverService

	retry retryController

	// 启动态与配置页预填快照；二者须经 setBootState 在同一临界区内成对写入
	bootState          string
	firstStartupFields map[string]string

	mu           sync.Mutex // 保护可观察状态、turn 生命周期与 retry 状态的读写
	shutdownOnce sync.Once
	turnWG       sync.WaitGroup // 跟踪在途 turn goroutine，供 Shutdown 等待其退出
	shuttingDown bool           // 受 mu 保护；置位后拒绝新 turn 并保证 Wait 不再遇到 Add
	records      []string
	version      uint64
	runState     RunState
	notice       notice
	startup      []string
	startupOK    bool

	curRequestID string             // 当前 turn 的请求 ID（重试沿用），供 Interrupt 按需取消
	runCancel    context.CancelFunc // 当前 turn 的上下文取消函数，受 mu 保护

	view viewSteer // 自带互斥锁以避免在并发工具回调中竞争 e.mu
}

// GetEngineService 创建轻量 Engine 实例，需随后调用 Init 完成装配。
func GetEngineService(name string) *Engine {
	return &Engine{
		Agentname: name,
		notice:    notice{Kind: NoticeNone},
		bootState: BootBooting,
	}
}

// Init 同步完成环境检查、运行时装配、可观测启动与就绪状态发布。
func (e *Engine) Init() error {
	env, err := Check()
	if err != nil {
		return err
	}
	e.absorb(env)
	if err := e.flush(); err != nil {
		return err
	}
	cfg := e.config.snapshot()
	if cfg.Observability.Enabled {
		obs := cfg.Observability
		ob := observability.NewObservabilityService(observability.ServiceType(obs.Service), obs.Public, obs.Secret, obs.Host, obs.Insecure)
		if ob == nil {
			e.setNotice(NoticeWarning, fmt.Sprintf("observability service %q is not supported, tracing disabled", obs.Service))
		} else if err := ob.Start(); err != nil {
			// 观测后端启动失败仅告警降级，不阻断引擎就绪
			e.setNotice(NoticeWarning, fmt.Sprintf("observability start failed (%v): tracing disabled", err))
		} else {
			// 仅在 Start 成功后发布 ob，保证 Shutdown 的 nil 判定准确
			(*e).ob = ob
			e.setNotice(NoticeSuccess, "langfuse tracing enabled")
		}
	}
	if env.ConfigCreated {
		e.setBootState(BootConfigNeeded, templateModelFields(cfg.Model))
		return nil
	}
	// 会话 ID 与启动横幅必须在 BootReady 前写入，保证 TUI 见到 Ready 时横幅已就绪
	e.randomStartID()
	e.setStartupInfo((*e).startupInfoLines())
	e.setBootState(BootReady, nil)
	return nil
}

// flush 释放旧运行时资产并按最新配置重建提示词、会话/记忆服务、工具集与 Runner。
func (e *Engine) flush() error {
	e.releaseRuntime()
	if err := e.assembleConfig(); err != nil {
		return err
	}
	e.buildPrompts()
	e.SessionService_p = e.buildSessionService()
	if err := e.buildMemoryService(); err != nil {
		return err
	}
	e.buildBuiltinAssets()
	e.refreshMCPFromConfig()
	return e.newRunner()
}

// closeRuntime 按依赖逆序关闭当前运行时资产，但不置空字段。
// 退出路径使用：框架的 flow goroutine 可能晚于事件通道退出并继续执行回调，
// 回调会无锁读取 tasks/AgentRunner_p，此处置 nil 会与其形成数据竞争。
func (e *Engine) closeRuntime() {
	// 按 tasks → runner → MCP → localexec 逆序释放，确保在跑 Worker 先退出再关闭工具资源
	if e.tasks != nil {
		e.tasks.Close()
	}
	if e.AgentRunner_p != nil && (*e.AgentRunner_p).Runner != nil {
		(*e.AgentRunner_p).Runner.Close()
	}
	for _, ts := range e.mcpToolsets {
		ts.Close()
	}
	if e.execToolSet != nil {
		e.execToolSet.Close()
	}
	if e.SessionService_p != nil {
		_ = e.SessionService_p.Close()
	}
	if e.SqliteMemoryService != nil {
		_ = e.SqliteMemoryService.Close()
	}
}

// releaseRuntime 按依赖逆序释放并清空当前运行时资产（仅用于空闲期的重装）。
func (e *Engine) releaseRuntime() {
	e.closeRuntime()
	e.worker.Store(nil)
	e.AgentRunner_p = nil
	e.mcpToolsets = nil
	e.execToolSet = nil
	e.builtinTools = nil
	e.SessionService_p = nil
	e.SqliteMemoryService = nil
}

// ApplyFirstStartupConfig 校验并写入首启模型配置，然后重新装配引擎至就绪态。
func (e *Engine) ApplyFirstStartupConfig(vals map[string]string) error {
	e.mu.Lock()
	state := e.bootState
	e.mu.Unlock()
	if state != BootConfigNeeded {
		return fmt.Errorf("engine is not waiting for first startup config")
	}
	if err := validateModelForm(vals); err != nil {
		return err
	}
	if err := config.UpdateModelFields(e.HackerTeamConfigPath, normalizeModelForm(vals)); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}
	if err := e.flush(); err != nil {
		// 置终态后直接返回而不阻塞，避免冻住 TUI 事件循环
		e.setFatal(err.Error())
		return err
	}
	// 与 Init 一致，先写会话 ID 与横幅再推进至 BootReady
	e.randomStartID()
	e.setStartupInfo(e.startupInfoLines())
	e.setBootState(BootReady, nil)
	return nil
}

// modelFormKeys 定义首启配置表单允许提交的字段白名单。
var modelFormKeys = []string{"model", "baseurl", "apikey", "apitype"}

// validateModelForm 校验首启模型配置必填项与 apitype 枚举。
func validateModelForm(vals map[string]string) error {
	for _, k := range modelFormKeys {
		if strings.TrimSpace(vals[k]) == "" {
			return fmt.Errorf("model config field %q is required", k)
		}
	}
	return config.ValidateAPIType(vals["apitype"])
}

func normalizeModelForm(vals map[string]string) map[string]string {
	out := make(map[string]string, len(vals))
	for _, k := range modelFormKeys {
		out[k] = strings.TrimSpace(vals[k])
	}
	out["apitype"] = strings.ToLower(out["apitype"])
	return out
}

// absorb 接收启动检查生成的路径、日志句柄与非致命提示。
func (e *Engine) absorb(env *BootEnv) {
	e.CWD = env.CWD
	e.ExeDir = env.ExeDir
	e.ConfigFolderPath = env.ConfigFolderPath
	e.HackerTeamConfigPath = env.HackerTeamConfigPath
	e.FrameworkLogFile_p = env.LogFile
	e.SkillsFolderPath = env.SkillsFolderPath
	for _, n := range env.Notices {
		e.setNotice(n.Kind, n.Text)
	}
}

// Shutdown 幂等：先取消并等待在途 turn 退出，再关闭运行时、可观测服务与日志文件句柄。
func (e *Engine) Shutdown() {
	e.shutdownOnce.Do(func() {
		// 置位后拒绝新 turn，保证后续 Wait 不会再遇到 WaitGroup.Add
		e.mu.Lock()
		e.shuttingDown = true
		e.mu.Unlock()

		// 先取消在途 turn 并等其 goroutine 退出，再关闭其读取的运行时资产
		e.Interrupt()
		if !e.waitTurn(turnShutdownTimeout) {
			log.Default.Warnf("shutdown: in-flight turn did not stop within %s", turnShutdownTimeout)
		}

		// 只关不清：回调可能晚于 turn 退出继续读 tasks/AgentRunner_p，置 nil 会竞争
		e.closeRuntime()
		// 最后停止 ob，等待在跑 Worker 的 span 结束以完整 flush 尾批数据
		if (*e).ob != nil {
			if err := (*e).ob.Stop(); err != nil {
				log.Default.Warnf("observability shutdown: %v", err)
			}
			(*e).ob = nil
		}
		if (*e).FrameworkLogFile_p != nil {
			_ = (*e).FrameworkLogFile_p.Close()
			(*e).FrameworkLogFile_p = nil
		}
	})
}

// waitTurn 等待在途 turn goroutine 全部退出，超过 d 返回 false。
func (e *Engine) waitTurn(d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		e.turnWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// NewConversation 在空闲时清空消息记录、重置会话与请求 ID，并留下 /new 记录与通知。
func (e *Engine) NewConversation() bool {
	if e.isRunning() {
		e.setNotice(NoticeWarning, "agent is running, try /new later")
		return false
	}
	e.clearRecords()
	(*e).appendTyped(RecSlash, "/new")
	e.randomStartID()
	(*e).setNotice(NoticeNewConversation, "")
	return true
}

// StartGoal 将目标写入当前会话的 active goal，运行中拒绝。
func (e *Engine) StartGoal(objective string) error {
	objective = strings.TrimSpace(objective)
	if objective == "" {
		e.setNotice(NoticeWarning, "usage: /goal <objective>")
		return fmt.Errorf("goal objective is required")
	}
	if e.isRunning() {
		e.setNotice(NoticeWarning, "agent is running, try /goal later")
		return fmt.Errorf("agent is running")
	}
	cfg := e.config.snapshot()
	if cfg == nil || e.SessionService_p == nil {
		e.setNotice(NoticeWarning, "session service is not ready")
		return fmt.Errorf("session service is not ready")
	}

	key := session.Key{
		AppName:   e.Agentname,
		UserID:    cfg.User.UserID,
		SessionID: e.SessionId,
	}
	if _, err := goal.Start(context.Background(), e.SessionService_p, key, objective); err != nil {
		e.setNotice(NoticeWarning, "failed to start goal: "+err.Error())
		return err
	}
	e.setNotice(NoticeSuccess, "goal started")
	return nil
}

// ClearRecords 清空当前消息记录，运行中拒绝。
func (e *Engine) ClearRecords() bool {
	if e.isRunning() {
		e.setNotice(NoticeWarning, "agent is running, try again later")
		return false
	}
	e.clearRecords()
	e.setNotice(NoticeClear, "")
	return true
}

// randomStartID 生成新的会话 ID。
func (e *Engine) randomStartID() {
	(*e).SessionId = uuid.New().String()
}

// startupInfoLines 构造启动横幅展示信息行。
func (e *Engine) startupInfoLines() []string {
	cfg := e.config.snapshot().Model
	cwd := (*e).CWD
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(cwd, home) {
		cwd = "~" + cwd[len(home):]
	}
	sid := (*e).SessionId
	if len(sid) > 8 {
		sid = sid[:8]
	}
	// 仅统计含 SKILL.md 的目录，排除仅有 .template 占位的目录
	skills := 0
	if entries, err := os.ReadDir((*e).SkillsFolderPath); err == nil {
		for _, en := range entries {
			if !en.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join((*e).SkillsFolderPath, en.Name(), "SKILL.md")); err == nil {
				skills++
			}
		}
	}
	host, err := url.Parse(cfg.BaseURL)
	if err != nil {
		host = &url.URL{Host: ""}
	}
	toolCount := len((*e).builtinTools)
	if (*e).execToolSet != nil {
		toolCount += len((*e).execToolSet.Tools(context.Background()))
	}
	return []string{
		fmt.Sprintf("model        %s %d", cfg.Model, cfg.ContextWindow),
		fmt.Sprintf("endpoint     %s", host.Host),
		fmt.Sprintf("cwd          %s", cwd),
		fmt.Sprintf("tools        %d · skills %d · mcp %d",
			toolCount,
			skills,
			len((*e).mcpToolsets)),
		fmt.Sprintf("session      %s", sid),
	}
}
