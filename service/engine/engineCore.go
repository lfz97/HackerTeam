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

	"HackerTeam/service/engine/config"
	"HackerTeam/service/engine/observability"
	"github.com/google/uuid"
	"trpc.group/trpc-go/trpc-agent-go/agent/extension/goal"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun/inprocess"
	"trpc.group/trpc-go/trpc-agent-go/log"
	"trpc.group/trpc-go/trpc-agent-go/memory"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/skill"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/taskrun"
)

type Agentrunner struct {
	// ManagedRunner 而非基础 Runner：engine 的中断链路（Interrupt → Cancel）
	// 需要 requestID 级控制原语。runner 由 newRunner 自构造（具体类型必然
	// 实现全部能力接口），无需逗号断言与降级路径（对比 openclaw gateway 的
	// 外部注入场景）。
	Runner runner.ManagedRunner
	Stream bool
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

// snapshot 返回当前配置；replace 发布后的配置不得原地修改。
func (s *configStore) snapshot() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// Engine 封装核心状态变量（原 global 包级变量）。
// 对上层 UI 的可观察状态与 pull 契约见 uistate.go；重试控制器见 retry_controller.go。
type Engine struct {
	config               configStore     //yaml配置（replace 发布，snapshot 读取）
	Agentname            string          //Agent名称
	CWD                  string          //当前工作目录（os.Getwd()）
	ExeDir               string          //可执行文件所在目录，资产锚点
	ConfigFolderPath     string          //配置文件夹路径
	HackerTeamConfigPath string          //配置文件路径
	AgentRunner_p        *Agentrunner    //Runner，全局唯一
	SessionService_p     session.Service //会话服务，包含自动摘要功能
	SqliteMemoryService  memory.Service  // sqlite记忆服务
	FrameworkLogFile_p   *os.File        // 保存日志文件句柄，防止被 GC 回收

	EnvPrompt              string //环境上下文提示词（prompts/common/env.md，已替换占位符）
	CommandExecutionPrompt string //共享的命令执行提示词片段
	VulnConsensusPrompt    string //共享的漏洞定义与定级共识提示词
	OutputConsensusPrompt  string //共享的结果输出规范提示词
	OutputDir              string //本次运行的输出根目录，提示词里的 {{OUTPUTDIR}} 由它替换

	SessionId string
	RequestId string

	builtinTools []tool.Tool // 内置function工具清单（文件系统/文件操作/日期），启动时确定，跨轮常驻不刷新
	// execToolSet 是 Operator 与 Worker 共享的常驻 localexec 作业表，
	// 启动时确定、跨轮常驻，jobs 可跨轮续查。
	execToolSet tool.ToolSet
	mcpToolsets []tool.ToolSet // 配置文件声明的MCP工具集，增量对齐（同名复用），共享挂载给全部agent

	// skillsRepo 是合并后 Skills 目录的唯一索引：Operator 与 Worker 用同一份技能库，
	// 按任务自选技能，而不是靠预先把角色切碎。每次 reload 重建（技能文件可编辑）。
	skillsRepo *skill.FSRepository

	// worker 由 reload 在主 goroutine 上构造后原子发布；taskrun 的 worker 工厂只读它。
	// 这样 Worker 的构造不会与 reload 的字段写入并发。
	worker atomic.Pointer[llmagent.LLMAgent]

	// taskService/taskTools：agent 级后台任务的调度面。Operator 通过 taskrun 工具
	// 起 Worker；Worker 本身是一次性 child session，不持有跨轮记忆。
	taskService *inprocess.Service
	taskTools   *taskrun.Tools

	// SkillsFolderPath 合并后的技能目录：Operator 与 Worker 共用同一份索引。
	SkillsFolderPath string

	// ob 是可观测服务（Langfuse trace 上报），进程级一次性资产：只在 Init 里
	// 装配并 Start，刻意不进 flush 重建链（langfuse.Start 二次调用会双份导出）。
	// 成功才发布，失败/未启用为 nil。
	ob observability.ObserverService

	// retry：重试控制器。构造期不注入——每轮 turn 由 SubmitInput 重铸
	// （跨轮零残留），状态流转见 retry_controller.go
	retry retryController

	// 启动状态（BootXxx 常量，经 FirstStartupJSON 暴露给 TUI）：
	// booting → （首次启动）config → ready，或 booting → ready。
	// firstStartupFields 是 config 态下配置页的预填值快照。
	// 两个字的写入只经 setBootState（同一临界区成对写），别处裸写即数据竞争。
	bootState          string
	firstStartupFields map[string]string

	// ── 对上层 UI 暴露的可观察状态（pull 契约，方法见 uistate.go）──
	mu        sync.Mutex // 串行化引擎各 goroutine 的写入与 UI goroutine 的读取
	records   []string
	version   uint64
	runState  RunState
	todoText  string
	notice    notice
	startup   []string
	startupOK bool

	// ── turn 生命周期记账（e.mu 守护，成对读写在 engineState.go 的 helper）──
	// curRequestID 是当前 turn 的 requestID（请求粒度）：由 SubmitInput 铸造、
	// 错误重试沿用同一个。Interrupt 据此调 runner.Cancel 精确终止在途 run。
	// 取消意图与重试观察态在 retry（retry_controller.go），不在此处。
	curRequestID string

	// view 是 view 工具的图片投递记账（steer 队列的名额与去重，见 view.go）。
	// 自带互斥锁，不复用 e.mu：AfterTool 回调在工具并发执行路径上被调用。
	view viewSteer
}

// GetEngineService 创建引擎实例（轻量：只装配字段，不触盘）。
// 启动入口是 Init（boot.go 同步调用）：成功返回即完全就绪。
func GetEngineService(name string) *Engine {
	return &Engine{
		Agentname: name,
		notice:    notice{Kind: NoticeNone},
		bootState: BootBooting,
		// retry 不在此构造：每轮 turn 由 SubmitInput 重铸（跨轮零残留），
		// 见 engineState.go newTurnRetry。
	}
}

// Init 完成环境检查（bootstrap）与运行时装配。**成功返回即引擎完全就绪**：
// 会话 ID、启动横幅、boot 态一步到位，调用方无需 post-Init 收尾。
// 检查与装配的分工见 bootstrap.go / assemble.go。
// 首次启动（Check 创建了默认配置）不再驻留退出：引擎照常装配模板配置，
// 置 bootState=config，由 TUI 弹配置页收集模型配置后 ApplyFirstStartupConfig
// 收尾（会话 ID 与横幅由它以真实配置生成——config 态在此不生成，配置页是
// 模态的、无对话）。
// 错误处理分两类路径，不混用机制：启动路径由调用方（boot.go）同步处理——
// 错误直接上抛，main 打印退出（此时 TUI 未启动、终端未进 raw mode，
// 无需 fatal 态渲染，故此处不再 setFatal）；TUI 运行期的致命路径只剩
// ApplyFirstStartupConfig 的 flush 失败——setFatal 由 TUI 渲染终态；
// 热重载失败（reload/LoadConfig）是软失败，告警降级不置终态。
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
			// 软失败：观测后端不可用不阻断会话（对比启动/重装配的硬失败 error 链路）。
			// 配置层错误（host/key 缺失等）在这里零反馈会让人以为 tracing 开着。
			e.setNotice(NoticeWarning, fmt.Sprintf("observability start failed (%v): tracing disabled", err))
		} else {
			// 成功才发布 e.ob——Shutdown 的 nil 判定因此语义准确。
			// 注意 langfuse.Start 成功 ≠ 后端可达（启动路径无网络 I/O），
			// 首批导出失败只会进 HackerTeam.log（见 observability/langfuse.go
			// 的 otel.SetErrorHandler）。
			(*e).ob = ob
			e.setNotice(NoticeSuccess, "langfuse tracing enabled")
		}
	}
	if env.ConfigCreated {
		// 快照模板 model 块为配置页预填值并进入 config 态（成对写入见 setBootState）。
		e.setBootState(BootConfigNeeded, templateModelFields(cfg.Model))
		return nil
	}
	// 挪自原 agentLoop 首轮：就绪路径的会话 ID 与启动横幅在此一次完成。
	// 横幅先于 BootReady 写入——保证"观察到 Ready ⇒ 横幅已就绪"（TUI 的
	// startupOK gate 依赖此序，否则 ready 态可能空帧一轮）。
	e.randomStartID()
	e.setStartupInfo((*e).startupInfoLines())
	e.setBootState(BootReady, nil)
	return nil
}

// flush 释放上一轮装配的运行时资产后重跑 ⑥–⑩ + newRunner。
// 幂等：不改变语义状态，重复调用只是把资产按当前配置再重建一遍，结果收敛。
// 首次启动配置提交后整条装配路径重跑。session service 的摘要模型配置
// 由动态摘要器在每次摘要时现取（见 assemble.go），reload 热重载不依赖本函数重建。
// 仅可在无回合进行中时调用（首次启动的配置页是模态的，天然满足；
// 装配错误由调用方决定呈现方式）。
func (e *Engine) flush() error {
	e.releaseRuntime()
	if err := e.assembleConfig(); err != nil {
		return err
	}
	e.buildPrompts(e.Agentname)
	e.SessionService_p = e.buildSessionService()
	if err := e.buildMemoryService(); err != nil {
		return err
	}
	e.buildBuiltinAssets()
	e.refreshMCPFromConfig()
	return e.newRunner()
}

// releaseRuntime 关闭当前运行时资产（nil 安全：首次调用无事可放）。
// 顺序同 Shutdown：先停 taskService（取消并等待在跑 Worker），再放 runner；
// MCP/localexec 随后。session service 接口自带 Close（内存/SQLite 实现均满足）。
func (e *Engine) releaseRuntime() {
	if e.taskService != nil {
		e.taskService.Close()
		e.taskService = nil
	}
	e.taskTools = nil
	if e.AgentRunner_p != nil {
		(*e.AgentRunner_p).Runner.Close()
		e.AgentRunner_p = nil
	}
	for _, ts := range e.mcpToolsets {
		ts.Close()
	}
	e.mcpToolsets = nil
	if e.execToolSet != nil {
		e.execToolSet.Close() //localexec：kill 残留运行命令并清空注册表（首启 flush 时无作业）
		e.execToolSet = nil
	}
	if e.SessionService_p != nil {
		_ = e.SessionService_p.Close()
		e.SessionService_p = nil
	}
}

// ApplyFirstStartupConfig 接收 TUI 配置页提交的模型配置（yaml 字段名 → 值）：
// 校验 → UpdateModelFields 读-改-写 HackerTeam.yaml → flush 整体重跑装配。仅 config 态可调用；
// 成功后引擎进入 ready，TUI 侧横幅与本页关闭由返回值驱动。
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
		// 写回成功但装配失败：引擎已不可用，置终态交给 TUI 任意键退出。
		// 只 setFatal 不驻留：本方法在 TUI 事件循环 goroutine 上调用，驻留会冻死渲染。
		e.setFatal(FatalError, err.Error(), true)
		return err
	}
	// 就绪尾段与 Init 的非首启路径一致：会话 ID 与横幅先于 BootReady 写入
	// （观察到 Ready ⇒ 横幅已就绪）。配置页是模态的、无对话，此前不生成。
	e.randomStartID()
	e.setStartupInfo(e.startupInfoLines())
	e.setBootState(BootReady, nil) // 成对写：清空预填值 + 推进状态，同一临界区（裸写 firstStartupFields 是数据竞争）
	return nil
}

// modelFormKeys 配置页可提交的字段白名单（yaml 字段名）。
var modelFormKeys = []string{"model", "baseurl", "apikey", "apitype"}

// validateModelForm 必填与枚举校验；白名单外的键忽略（前向兼容）。
func validateModelForm(vals map[string]string) error {
	for _, k := range modelFormKeys {
		if strings.TrimSpace(vals[k]) == "" {
			return fmt.Errorf("model config field %q is required", k)
		}
	}
	switch strings.ToLower(strings.TrimSpace(vals["apitype"])) {
	case "openai", "anthropic":
	default:
		return fmt.Errorf("apitype must be openai or anthropic, got %q", vals["apitype"])
	}
	return nil
}

// normalizeModelForm 裁剪空白并统一 apitype 小写。
func normalizeModelForm(vals map[string]string) map[string]string {
	out := make(map[string]string, len(vals))
	for _, k := range modelFormKeys {
		out[k] = strings.TrimSpace(vals[k])
	}
	out["apitype"] = strings.ToLower(out["apitype"])
	return out
}

// Run 已删除：原职责全部并入 Init（就绪尾段，见其注释）。
// 启动入口收敛为 boot.go 的同步 e.Init()——Init 成功返回即完全就绪。

// absorb 把 bootstrap 检查产物（路径、日志句柄）拷入引擎字段，
// 并上屏启动期收集的非致命提示。运行时对象的装配在 Init 后续步骤完成。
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

// agentLoop 已删除：输入消费从"常驻循环读 channel"改为"SubmitInput 直通"。
// 它的串行化职责由 SubmitInput 的同步占坑（tryClaimRunning）承接，其余遗留
// 职责各自归位：用户记录在 SubmitInput，会话 ID 与横幅在 Init。

// ── 斜杠命令的后端能力接口（前端注册表见 service/tui/commands.go）──────

// Shutdown /exit 的引擎侧收尾：先停后台任务，再释放 runner、MCP 连接与 localexec 作业表。
// 置终态与退出由前端接管（tea.Quit）。
//
// 顺序有意义：taskService.Close 会取消并等待在跑的 Worker 退出，之后才能安全关闭
// 它们正在使用的 MCP 工具集与 localexec 作业表。
//
// 刻意不加 isRunning 守卫：长任务运行中 /exit 是常态，加了守卫会整段跳过清理，
// MCP stdio 子进程与 localexec 的 PTY 作业就会活过进程。localexec.Close() 非阻塞
// （拷作业 ID → Kill → 清注册表），不会挂住退出；关闭运行中的 runner 是紧随
// tea.Quit 的竞态，与上游同型、刻意接受。
func (e *Engine) Shutdown() {
	if (*e).taskService != nil {
		(*e).taskService.Close()
	}
	if (*e).AgentRunner_p != nil {
		(*(*e).AgentRunner_p).Runner.Close()
	}
	for _, ts := range (*e).mcpToolsets {
		ts.Close() //关闭MCP连接，释放stdio子进程
	}
	if (*e).execToolSet != nil {
		(*e).execToolSet.Close() //localexec：kill残留运行命令并清空注册表
	}
	// ob 最后停：在跑 Worker 的 span 要先 End，尾批 flush 才完整（Stop 自带
	// 5s 超时，Langfuse 不可达不会挂住 /exit；失败仅日志）。
	if (*e).ob != nil {
		if err := (*e).ob.Stop(); err != nil {
			log.Default.Warnf("observability shutdown: %v", err)
		}
	}
}

// NewConversation /new：重置 SessionId 与 RequestId 开新对话。running 时拒绝：
// SessionId 读写无锁，turn 进行中重置是 data race，这里显式兜底。
func (e *Engine) NewConversation() bool {
	if e.isRunning() {
		e.setNotice(NoticeWarning, "agent is running, try /new later")
		return false
	}
	(*e).appendTyped(RecSlash, "/new")
	e.randomStartID()
	(*e).setNotice(NoticeNewConversation, "")
	return true
}

// StartGoal /goal <objective>：把 objective 写入当前 session 的 active goal。
// 必须在 Runner.Run 之前调用；running 时拒绝，避免 goal.Start 与在途 invocation
// 各自持有不同 session 快照。objective 为空时由引擎给出 usage notice。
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

// ClearRecords /clear：丢弃全部消息记录（连命令本身也不留痕）。running 拒绝同 NewConversation。
func (e *Engine) ClearRecords() bool {
	if e.isRunning() {
		e.setNotice(NoticeWarning, "agent is running, try /clear later")
		return false
	}
	e.clearRecords()
	e.setNotice(NoticeClear, "")
	return true
}

// randomStartID 生成会话级 ID：SessionId 标识会话，RequestId 是请求级追踪标签的
// 初始种子——SubmitInput 每次提交都会重铸 RequestId（见 setCurRequestID），
// 这里成对生成保证 /new 后到首个请求前也有非空追踪号。
func (e *Engine) randomStartID() {
	(*e).SessionId = uuid.New().String()
	(*e).RequestId = uuid.New().String()
}

// startupInfoLines 拼出启动横幅的信息行（label 补齐到 13 列），宽度截断交给 TUI。
// 调用时机在 Init 就绪尾段（randomStartID 之后、BootReady 写入之前），
// 此时 bootstrap/newRunner 均已完成。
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
	// 统计 Skills 目录下的 skill 数量：一个 skill = 一个含 SKILL.md 的子目录。
	// 只数子目录会把 pentest-tools（仅 .template 占位）也算进去，那是虚数。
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
