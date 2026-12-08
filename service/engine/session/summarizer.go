package session

import (
	"HackerTeam/service/engine/config"
	"HackerTeam/service/engine/models"
	"context"
	"embed"
	"fmt"
	"regexp"
	"strings"

	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/tiktoken"
	"trpc.group/trpc-go/trpc-agent-go/session/summary"
)

//go:embed prompt/*
var promptFiles embed.FS

var reThink = regexp.MustCompile(`<think>[\s\S]*?<\/think>`)

const (
	// CheckTokenThresholdPercent 自动摘要触发阈值，配合 pre-LLM 0.75 护栏及当轮跳过机制留出上下文余量。
	CheckTokenThresholdPercent float64 = 0.70
	maxSummaryWords            int     = 5000
)

func mustReadPrompt(name string) string {
	b, err := promptFiles.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("read embedded summarizer prompt %s: %v", name, err))
	}
	return string(b)
}

// summarySink 解耦摘要通知与 TUI 渲染。
type summarySink interface {
	AppendSummary(text string)
}

// NewSummarizer 构造摘要器，sink 用于摘要生成后投递展示（可传 nil，跳过投递）。
func NewSummarizer(m config.Model, sink summarySink) summary.SessionSummarizer {
	return NewSummarizerWithThreshold(m, sink, CheckTokenThresholdPercent)
}

// NewSummarizerWithThreshold 用调用方给定的阈值百分比替代包级默认（相对 m.ContextWindow）。
func NewSummarizerWithThreshold(m config.Model, sink summarySink, thresholdPercent float64) summary.SessionSummarizer {
	// 使用 tiktoken 精确估算 token，替代默认估算器
	counter, _ := tiktoken.New(m.Model)
	summary.SetTokenCounter(counter)

	return summary.NewSummarizer(
		newSummarizerModel(m),
		summarizerOptions(sink, thresholdPercent)...,
	)
}

func newSummarizerModel(m config.Model) model.Model {
	switch m.APIType {
	case "openai":
		return models.Openai(m)
	case "anthropic":
		return models.Anthropic(m)
	default:
		return nil
	}
}

func summarizerOptions(sink summarySink, thresholdPercent float64) []summary.Option {
	opts := []summary.Option{
		// 勿与其他 threshold 条件混用：框架检查为 AND 逻辑，叠加会导致条件更苛刻
		summary.WithContextThreshold(
			summary.WithContextThresholdRatio(thresholdPercent),
		),
		summary.WithMaxSummaryWords(maxSummaryWords),
		summary.WithSystemPrompt(mustReadPrompt("prompt/system.md")),
		summary.WithPrompt(mustReadPrompt("prompt/user.md")),
		summary.WithSkipRecentContext(func(_ context.Context, events []event.Event) int { // 保留最后一轮完整对话
			skip := 0
			for i := len(events) - 1; i >= 0; i-- {
				skip++
				if events[i].Author == "user" {
					return skip
				}
			}
			return 0
		}),
		summary.WithToolResultFormatter(func(msg model.Message) string { // 截断超长 tool result，避免稀释摘要质量
			content := strings.TrimSpace(msg.Content)
			runes := []rune(content)
			if len(runes) > 1000 {
				head := string(runes[:500])
				tail := string(runes[len(runes)-500:])
				content = head + "\n...[output truncated]...\n" + tail
			}
			return fmt.Sprintf("[%s returned: %s]", msg.ToolName, content)
		}),
	}
	if sink != nil { // 后台 agent 等无展示端场景传 nil 时跳过投递
		opts = append(opts, summary.WithPostSummaryHook(func(s *summary.PostSummaryHookContext) error {
			sink.AppendSummary(reThink.ReplaceAllString(s.Summary, ""))
			return nil
		}))
	}
	return opts
}
