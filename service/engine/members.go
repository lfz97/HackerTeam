package engine

import (
	"errors"
	"strings"

	"HackerTeam/service/engine/config"
	"HackerTeam/service/engine/models"
	functionTools "HackerTeam/service/engine/tools/functions"

	goalext "trpc.group/trpc-go/trpc-agent-go/agent/extension/goal"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
	"trpc.group/trpc-go/trpc-agent-go/model/tiktoken"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

type agentName string

var (
	operatorName agentName = "Operator"
	workerName   agentName = "Worker"
)

// agentSpec 是一次 agent 装配里"有差异"的部分。
//
// Operator 与 Worker 共用同一套模型参数、内置工具、执行工具集、技能库和上下文
// 压缩策略——差别只有提示词、额外工具、是否安装 goal 扩展，以及是否向 TUI 推状态。
// 它们是同一份实现的两个实例，不是两套代码：给 Operator 加工具或改压缩参数，
// Worker 自动同步。
type agentSpec struct {
	name        agentName
	promptPath  string
	description string

	// extraTools 只给 Operator：记忆、todo、taskrun 调度面。
	// Worker 一个都不挂——它调不动别人，也不维护跨轮状态。
	extraTools []tool.Tool

	// 状态栏开关。Worker 是无记忆的一次性工人，只看时间和工作目录：
	// 不查记忆、不读 todo、不关心在途的兄弟任务。
	todoSink   todoTextSink
	withTodo   bool
	withMemory bool
	withFlight bool
	withGoal   bool // Goal 只属于 Operator：它是 engagement 的完成定义，Worker 不持有

	preloadMemory int  // >0 时预加载记忆（仅 Operator）
	summaryToUser bool // 摘要注入 user message，避免与 system prompt 里的 SOP 争优先级

	// withView 只给 Operator 且 model.vision 开启时：注册 view 工具，并把图片
	// 作为一条排队 user 消息送回同一轮 run。Worker 没有可延续的用户对话，
	// 图片消息对它没有归宿。
	withView bool
}

// buildAgent 装配 Operator 与 Worker 的唯一入口。
func (e *Engine) buildAgent(spec agentSpec, modelConfig config.Model) (*llmagent.LLMAgent, error) {
	prompt := e.assemblePrompt(spec.promptPath)

	tools := make([]tool.Tool, 0, len((*e).builtinTools)+len(spec.extraTools))
	tools = append(tools, (*e).builtinTools...)
	tools = append(tools, spec.extraTools...)

	// 执行工具集与 MCP 工具集是共享实例：同一份作业表、同一批 MCP 子进程。
	toolsets := make([]tool.ToolSet, 0, 1+len((*e).mcpToolsets))
	if (*e).execToolSet != nil {
		toolsets = append(toolsets, (*e).execToolSet)
	}
	toolsets = append(toolsets, (*e).mcpToolsets...)

	// tiktoken 计数器：compaction 阈值与工具结果预算判定共用；失败为 nil，fail-open
	var tokenCounter model.TokenCounter
	if c, err := tiktoken.New(modelConfig.Model); err == nil && c != nil {
		tokenCounter = c
	}

	opts := []llmagent.Option{
		llmagent.WithGenerationConfig(model.GenerationConfig{
			MaxTokens:       &modelConfig.MaxTokens, // 最大生成 token 数，来自配置 maxtokens 字段
			ReasoningEffort: modelConfig.ReasoningEffortPtr(),
			Stream:          modelConfig.Stream,
		}),
		llmagent.WithTools(tools),
		llmagent.WithToolSets(toolsets),         // 共享 localexec + 配置文件声明的 MCP 工具集
		llmagent.WithRefreshToolSetsOnRun(true), // 每次run刷新MCP工具列表
		llmagent.WithAddSessionSummary(true),    // 启用上下文压缩注入
		llmagent.WithSyncSummaryIntraRun(true),  // 在同一次对话中同步更新摘要
		llmagent.WithDescription(spec.description),
		llmagent.WithGlobalInstruction(prompt),
	}
	opts = append(opts, contextCompactionOptions(modelConfig.ContextWindow, tokenCounter)...)
	if spec.summaryToUser {
		opts = append(opts, llmagent.WithSessionSummaryInjectionMode(llmagent.SessionSummaryInjectionUser))
	}
	if spec.preloadMemory > 0 {
		opts = append(opts, llmagent.WithPreloadMemory(spec.preloadMemory))
	}
	if (*e).skillsRepo != nil {
		opts = append(opts,
			llmagent.WithSkills((*e).skillsRepo),
			// 只注入知识，不给执行能力：命令统一走 localexec 作业表，
			// 否则 skill 自带的执行器会绕开作业表，长任务就查不到了。
			llmagent.WithSkillToolProfile(llmagent.SkillToolProfileKnowledgeOnly),
			// 技能正文随 tool result 返回而不是塞进 system prompt：system 段保持稳定，前缀缓存不被打断
			llmagent.WithSkillsLoadedContentInToolResults(true),
		)
	}
	if spec.withGoal {
		// Goal 的静态说明已经写进 operator.md；关闭扩展的 guidance 注入，
		// 避免每次 BeforeModel 在 system 前部插一条动态消息破坏前缀缓存。
		opts = append(opts, llmagent.WithExtensions(
			goalext.New(
				goalext.WithGuidance(false),
				goalext.WithMaxRetries(3),
			),
		))
	}
	opts = append(opts, (*e).beforeModelStatus(spec))
	if spec.withView {
		// view 由模型正常调用：工具本身只校验+压缩、立刻返回结构化结果，图片再经
		// AfterTool 回调排进同一轮 steer 队列（见 view.go）。tool 轮的生命周期、
		// session 落盘与重试边界全部归框架所有。
		opts = append(opts, llmagent.WithToolCallbacks(
			tool.NewCallbacks().RegisterAfterTool(viewSteerAfterTool(e.enqueueViewImage)),
		))
	}
	return setAgent(spec.name, modelConfig, opts)
}

// initOperator 装配主 agent：与用户对话、自己执行、按需派 Worker。
func (e *Engine) initOperator() (*llmagent.LLMAgent, error) {
	modelConfig := e.config.snapshot().Model
	extra := make([]tool.Tool, 0, 16)
	if (*e).SqliteMemoryService != nil {
		extra = append(extra, (*e).SqliteMemoryService.Tools()...) // 记忆工具：写入全靠 Operator 手动调用
	}
	extra = append(extra, functionTools.GetTodoTools()...) // 框架内置 todo_write：计划只由 Operator 持有
	if (*e).taskTools != nil {
		extra = append(extra, (*e).taskTools.All()...) // start/list/get/wait/cancel/read_task_run_transcript
	}
	// view_image 只给 Operator：图片作为当前对话的排队输入送回同一轮，Worker 没有可
	// 延续的用户对话，送进去的图片消息没有归宿。
	if modelConfig.Vision {
		extra = append(extra, functionTools.GetViewImageTools()...)
	}
	return e.buildAgent(agentSpec{
		name:          operatorName,
		promptPath:    "prompts/agents/operator.md",
		description:   "Operator — owns the engagement and its outcomes: works hands-on, dispatches self-contained sub-questions to stateless Workers, and verifies what they return. Talks to the user.",
		extraTools:    extra,
		todoSink:      e,
		withTodo:      true,
		withMemory:    true,
		withFlight:    true,
		withGoal:      true,
		withView:      modelConfig.Vision,
		preloadMemory: 10,
	}, modelConfig)
}

// initWorker 装配一次性助手：同一套工具、同一份技能库、同一个模型，
// 但没有记忆、没有 todo、没有调度权——它只把手里那一件事做完并交回证据。
func (e *Engine) initWorker() (*llmagent.LLMAgent, error) {
	return e.buildAgent(agentSpec{
		name:          workerName,
		promptPath:    "prompts/agents/worker.md",
		description:   "Worker — stateless execution assistant. Give it one self-contained task; it executes with the shared tools and returns a report path plus a verdict. No memory, no delegation, no follow-up questions.",
		summaryToUser: true,
	}, e.config.snapshot().Model)
}

// setAgent 根据 APIType 创建对应模型的 agent（无状态，包级函数）。
func setAgent(name agentName, m config.Model, opts []llmagent.Option) (*llmagent.LLMAgent, error) {
	switch m.APIType {
	case "openai":
		// view 的图片要经 user 消息送给模型。模型名含 deepseek 时框架走 DeepSeek
		// 变体，该变体默认按纯文本发送 user 消息（图片块会被换成一句 Omitted 提示），
		// 多模态开启时必须覆盖回默认行为。只给 agent 主模型开：摘要请求保持纯文本，
		// 长会话里的历史图片不会把压缩请求撑大。
		var extra []openai.Option
		if m.Vision {
			extra = append(extra, openai.WithTextOnlyMessageContent(false))
		}
		opts = append(opts, llmagent.WithModel(models.Openai(m, extra...)))
	case "anthropic":
		opts = append(opts, llmagent.WithModel(models.Anthropic(m)))
	default:
		return nil, errors.New("unsupported API type, check the Model.APIType field in your config")
	}
	return llmagent.New(string(name), opts...), nil
}

// 组装各个agent的提示词
func (e *Engine) assemblePrompt(path string) string {
	prompt_b, _ := PromptFiles.ReadFile(path)
	prompt := string(prompt_b)
	prompt = strings.ReplaceAll(prompt, "{{ENV}}", (*e).EnvPrompt)
	prompt = strings.ReplaceAll(prompt, "{{COMMAND_EXECUTION}}", (*e).CommandExecutionPrompt)
	prompt = strings.ReplaceAll(prompt, "{{VULN_CONSENSUS}}", (*e).VulnConsensusPrompt)
	prompt = strings.ReplaceAll(prompt, "{{OUTPUT_CONSENSUS}}", (*e).OutputConsensusPrompt)
	// {{OUTPUTDIR}} 之前在 env.md 里替换，agent 提示词（报告路径、结果目录）拿到的
	// 一直是字面量；这里补上，两处统一到同一个本次运行的输出根目录。
	prompt = strings.ReplaceAll(prompt, "{{OUTPUTDIR}}", (*e).OutputDir)
	//todo_write 工具使用说明：自定义"路由台账"文案（functions/todo.go customTodoToolPrompt），
	//替代框架默认的串行执行纪律版本
	prompt = strings.ReplaceAll(prompt, "{{TODO_PROMPT}}", functionTools.GetTodoToolPrompt())
	return prompt
}

const (
	// contextCompactionThresholdRatio 触发 pre-LLM 同步摘要保护（maybeCompactContextBeforeLLM）
	// 的窗口比例；设为 0.75，略高于摘要器阈值 0.70 作为第二道同步兜底线。
	contextCompactionThresholdRatio = 0.75
)

// compactionTokenThresholds 按模型 ContextWindow 缩放 Pass 1 / Pass 2 工具结果预算：
//   - ≥500K（1M 档）：Pass 1=32768, Pass 2=24576——常规 <64KB 代码/日志/扫描输出（约 10K–22K tokens）
//     零 Pass 1 KV 前缀缓存击穿，仅极端高密度大文本触发 Pass 2 首尾截断。
//   - 128K–500K 档：Pass 1=24576, Pass 2=16384——放行常用 8K–16K 输出同时控住单轮突发风险。
//   - ≤64K / 未知窗口：回落 8192/8192 安全基线。
func compactionTokenThresholds(contextWindow int) (pass1MaxTokens, pass2MaxTokens int) {
	switch {
	case contextWindow >= 500000:
		return 32768, 24576
	case contextWindow >= 128000:
		return 24576, 16384
	default:
		return 8192, 8192
	}
}

func contextCompactionOptions(contextWindow int, counter model.TokenCounter) []llmagent.Option {
	pass1MaxTokens, pass2MaxTokens := compactionTokenThresholds(contextWindow)
	return []llmagent.Option{
		// 保留 EnableContextCompaction(true)：除 Pass 2 首尾保护外，llmflow 依赖该开关开启
		// pre-LLM 同步摘要兜底（maybeCompactContextBeforeLLM），关闭它会导致大任务先破窗再摘要。
		llmagent.WithEnableContextCompaction(true),
		llmagent.WithContextCompactionThresholdRatio(contextCompactionThresholdRatio),
		llmagent.WithContextCompactionToolResultMaxTokens(pass1MaxTokens),
		llmagent.WithContextCompactionOversizedToolResultMaxTokens(pass2MaxTokens),
		// 关闭按需召回工具（session_load / session_search）：消融实验显示工具任务常规 0 调用，
		// 而在单轮突发触发 Pass 2 时，recovery 提示反而诱发重复 session_load 放大环路。
		llmagent.WithEnableOnDemandSession(false),
		llmagent.WithContextCompactionTokenCounter(counter),
	}
}
