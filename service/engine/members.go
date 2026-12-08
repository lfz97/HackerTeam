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

// agentSpec 描述 Operator 与 Worker 装配时的差异化字段。
type agentSpec struct {
	name        agentName
	promptPath  string
	description string

	extraTools []tool.Tool // 仅授予 Operator 的状态与调度工具

	withTodo   bool
	withMemory bool
	withFlight bool
	withGoal   bool // 仅 Operator 持有会话级 Goal

	preloadMemory int
	summaryToUser bool // 摘要注入 user 消息，避免与 system prompt 中的 SOP 冲突

	withView bool // 仅 Operator 且开启 vision 时注册，Worker 无延续对话可接收图片 steer 消息
}

// buildAgent 按 spec 与模型配置装配 LLMAgent 实例。
func (e *Engine) buildAgent(spec agentSpec, modelConfig config.Model) (*llmagent.LLMAgent, error) {
	prompt := e.assemblePrompt(spec.promptPath)

	tools := make([]tool.Tool, 0, len((*e).builtinTools)+len(spec.extraTools))
	tools = append(tools, (*e).builtinTools...)
	tools = append(tools, spec.extraTools...)

	toolsets := make([]tool.ToolSet, 0, 1+len((*e).mcpToolsets))
	if (*e).execToolSet != nil {
		toolsets = append(toolsets, (*e).execToolSet)
	}
	toolsets = append(toolsets, (*e).mcpToolsets...)

	// tiktoken 初始化失败时保持 nil（fail-open）
	var tokenCounter model.TokenCounter
	if c, err := tiktoken.New(modelConfig.Model); err == nil && c != nil {
		tokenCounter = c
	}

	opts := []llmagent.Option{
		llmagent.WithGenerationConfig(model.GenerationConfig{
			MaxTokens:       &modelConfig.MaxTokens,
			ReasoningEffort: modelConfig.ReasoningEffortPtr(),
			Stream:          modelConfig.Stream,
		}),
		llmagent.WithTools(tools),
		llmagent.WithToolSets(toolsets),
		llmagent.WithRefreshToolSetsOnRun(true),
		llmagent.WithAddSessionSummary(true),
		llmagent.WithSyncSummaryIntraRun(true),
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
			// 仅注入知识，禁用 skill 自带执行器以统一走 localexec 作业表
			llmagent.WithSkillToolProfile(llmagent.SkillToolProfileKnowledgeOnly),
			// 技能正文随 tool result 返回，保持 system 段稳定以命中前缀缓存
			llmagent.WithSkillsLoadedContentInToolResults(true),
		)
	}
	if spec.withGoal {
		// 关闭 Goal 动态 guidance 注入，避免在 system 前部插入消息破坏前缀缓存
		opts = append(opts, llmagent.WithExtensions(
			goalext.New(
				goalext.WithGuidance(false),
				goalext.WithMaxRetries(3),
			),
		))
	}
	opts = append(opts, (*e).beforeModelStatus(spec))
	if spec.withView {
		// view_image 工具仅返回元数据，实际图片由 AfterTool 回调排入当前 run 的 steer 队列
		opts = append(opts, llmagent.WithToolCallbacks(
			tool.NewCallbacks().RegisterAfterTool(viewSteerAfterTool(e.enqueueViewImage)),
		))
	}
	return setAgent(spec.name, modelConfig, opts)
}

// initOperator 装配主 Agent（Operator）。
func (e *Engine) initOperator() (*llmagent.LLMAgent, error) {
	modelConfig := e.config.snapshot().Model
	extra := make([]tool.Tool, 0, 16)
	if (*e).SqliteMemoryService != nil {
		extra = append(extra, (*e).SqliteMemoryService.Tools()...)
	}
	extra = append(extra, functionTools.GetTodoTools()...)
	if (*e).taskTools != nil {
		extra = append(extra, (*e).taskTools.All()...)
	}
	if modelConfig.Vision {
		extra = append(extra, functionTools.GetViewImageTools()...)
	}
	return e.buildAgent(agentSpec{
		name:          operatorName,
		promptPath:    "prompts/agents/operator.md",
		description:   "Operator — owns the engagement and its outcomes: works hands-on, dispatches self-contained sub-questions to stateless Workers, and verifies what they return. Talks to the user.",
		extraTools:    extra,
		withTodo:      true,
		withMemory:    true,
		withFlight:    true,
		withGoal:      true,
		withView:      modelConfig.Vision,
		preloadMemory: 10,
	}, modelConfig)
}

// initWorker 装配无状态一次性执行 Agent（Worker）。
func (e *Engine) initWorker() (*llmagent.LLMAgent, error) {
	return e.buildAgent(agentSpec{
		name:          workerName,
		promptPath:    "prompts/agents/worker.md",
		description:   "Worker — stateless execution assistant. Give it one self-contained task; it executes with the shared tools and returns a report path plus a verdict. No memory, no delegation, no follow-up questions.",
		summaryToUser: true,
	}, e.config.snapshot().Model)
}

// setAgent 根据 APIType 创建对应底层模型的 LLMAgent。
func setAgent(name agentName, m config.Model, opts []llmagent.Option) (*llmagent.LLMAgent, error) {
	switch m.APIType {
	case "openai":
		// DeepSeek 变体默认按纯文本发 user 消息会丢弃图片块，开启 Vision 时须显式覆盖为多模态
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

// assemblePrompt 读取并替换 Agent 提示词模板中的公共片段与占位符。
func (e *Engine) assemblePrompt(path string) string {
	prompt_b, _ := PromptFiles.ReadFile(path)
	prompt := string(prompt_b)
	prompt = strings.ReplaceAll(prompt, "{{ENV}}", (*e).EnvPrompt)
	prompt = strings.ReplaceAll(prompt, "{{COMMAND_EXECUTION}}", (*e).CommandExecutionPrompt)
	prompt = strings.ReplaceAll(prompt, "{{VULN_CONSENSUS}}", (*e).VulnConsensusPrompt)
	prompt = strings.ReplaceAll(prompt, "{{OUTPUT_CONSENSUS}}", (*e).OutputConsensusPrompt)
	prompt = strings.ReplaceAll(prompt, "{{OUTPUTDIR}}", (*e).OutputDir)
	prompt = strings.ReplaceAll(prompt, "{{TODO_PROMPT}}", functionTools.GetTodoToolPrompt())
	return prompt
}

const (
	// contextCompactionThresholdRatio 为 pre-LLM 同步摘要兜底阈值（略高于异步摘要器 0.70）。
	contextCompactionThresholdRatio = 0.75
)

// compactionTokenThresholds 按模型上下文窗口缩放 Pass 1 与 Pass 2 工具结果 token 预算。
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
		// EnableContextCompaction 同时控制 pre-LLM 同步摘要兜底（maybeCompactContextBeforeLLM），不可关闭
		llmagent.WithEnableContextCompaction(true),
		llmagent.WithContextCompactionThresholdRatio(contextCompactionThresholdRatio),
		llmagent.WithContextCompactionToolResultMaxTokens(pass1MaxTokens),
		llmagent.WithContextCompactionOversizedToolResultMaxTokens(pass2MaxTokens),
		// 禁用按需召回工具（session_load/session_search），避免 Pass 2 截断提示诱发重复召回环路
		llmagent.WithEnableOnDemandSession(false),
		llmagent.WithContextCompactionTokenCounter(counter),
	}
}
