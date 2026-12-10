package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	functionTools "HackerTeam/service/engine/tools/functions"

	"github.com/mackerelio/go-osstat/memory"
	"github.com/rivo/uniseg"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	goalext "trpc.group/trpc-go/trpc-agent-go/agent/extension/goal"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	agentmemory "trpc.group/trpc-go/trpc-agent-go/memory"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const (
	memoryQuerySentences = 5
	memoryChannelResults = 5
)

// beforeModelStatus 在模型调用前将动态状态栏作为 system 消息追加到请求末尾。
func (e *Engine) beforeModelStatus(spec agentSpec) llmagent.Option {
	return llmagent.WithModelCallbacks(e.modelCallbacksForSpec(spec))
}

func (e *Engine) modelCallbacksForSpec(spec agentSpec) *model.Callbacks {
	modelCallbacks := model.NewCallbacks().RegisterBeforeModel(
		func(ctx context.Context, args *model.BeforeModelArgs) (*model.BeforeModelResult, error) {
			// 若上一轮终态回复被 AfterModelGuard 拦截，先在此阻塞到至少一个 Worker 结束再重建状态栏
			if spec.withFlight {
				if err := e.beforeTaskRunWait(ctx); err != nil {
					return nil, err
				}
			}

			var status string
			injectBaseStatus(ctx, &status)
			if spec.withTodo {
				injectTodoStatus(ctx, &status)
			}
			if spec.withMemory {
				injectMemoryStatus(ctx, args.Request.Messages, &status)
			}
			if spec.withFlight {
				(*e).injectFlightStatus(ctx, &status)
			}
			if spec.withGoal {
				injectGoalStatus(ctx, &status)
			}

			// 必须追加在消息末尾（并关闭 openai.WithOptimizeForCache 重排），避免动态状态破坏前缀缓存；不写入 session
			args.Request.Messages = append(args.Request.Messages, model.NewSystemMessage(status))
			// 唤醒引导放在状态栏之后，保证前文的 injectMemoryStatus 仍基于真实用户输入检索
			if spec.withFlight {
				e.appendTaskRunNudge(ctx, args.Request)
			}
			// 按配置裁剪请求视图图片（保留最新 N 张），防止跨轮累积超过 provider 的图片上限
			trimViewImages(args.Request.Messages, e.viewImageLimit())
			return nil, nil
		},
	)
	if spec.withFlight {
		// 在仍有在途 Worker 时拦截模型早产终态并保活循环，交由下一轮 BeforeModel 阻塞等待结果
		modelCallbacks.RegisterAfterModel(
			func(ctx context.Context, args *model.AfterModelArgs) (*model.AfterModelResult, error) {
				return e.afterTaskRunGuard(ctx, args)
			},
		)
	}
	return modelCallbacks
}

// injectBaseStatus 注入时间、工作目录与内存使用状态。
func injectBaseStatus(_ context.Context, status *string) {
	datenow := time.Now().Format("2006-01-02 15:04:05")
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "UNKNOWN"
	}
	var memTotalStr string
	var memNowStr string
	memoryInfo, err := memory.Get()
	if err == nil {
		memTotalStr = strconv.FormatUint(memoryInfo.Total/1024/1024, 10)
		memNowStr = strconv.FormatUint(memoryInfo.Used/1024/1024, 10)
	} else {
		memTotalStr = "UNKNOWN"
		memNowStr = "UNKNOWN"
	}
	*status += fmt.Sprintf(`[STATUS] TIMENOW: %s , CWD: %s , MEMORY USAGE: %s/%s MB`, datenow, cwd, memNowStr, memTotalStr)
}

// injectTodoStatus 从当前 session state 读取并追加 todo 清单状态。
func injectTodoStatus(ctx context.Context, status *string) {
	todoStatus := functionTools.TodoStatusBar(ctx)
	if todoStatus != "" {
		if *status != "" {
			*status += "\n"
		}
		*status += todoStatus
	}
}

// injectGoalStatus 追加当前 active goal 到状态栏（Goal 扩展自带 guidance 已关闭以保前缀缓存）。
func injectGoalStatus(ctx context.Context, status *string) {
	inv, ok := agent.InvocationFromContext(ctx)
	if !ok || inv == nil || inv.Session == nil {
		return
	}
	g, ok, err := goalext.GetGoal(inv.Session)
	if err != nil || !ok || g.Status != goalext.GoalStatusActive {
		return
	}
	appendStatusBlock(status, fmt.Sprintf("[GOAL] STATUS: %s | OBJECTIVE: %s", g.Status, g.Objective))
}

// injectMemoryStatus 基于当前轮用户输入与推理尾部检索相关记忆并追加到状态栏。
func injectMemoryStatus(ctx context.Context, messages []model.Message, status *string) {
	inv, ok := agent.InvocationFromContext(ctx)
	if !ok || inv == nil || inv.MemoryService == nil || inv.Session == nil {
		return
	}
	userQuery, reasoningQuery := buildMemoryQueries(messages)
	if userQuery == "" {
		return
	}
	userKey := agentmemory.UserKey{AppName: inv.Session.AppName, UserID: inv.Session.UserID}
	search := func(query string) ([]*agentmemory.Entry, error) {
		return inv.MemoryService.SearchMemories(ctx, userKey, query,
			agentmemory.WithSearchOptions(agentmemory.SearchOptions{
				Query:               query,
				MaxResults:          memoryChannelResults,
				SimilarityThreshold: 0.03,
			}))
	}

	userEntries, err := search(userQuery)
	if err != nil {
		log.Printf("[MEMORY] turn=%s user search failed: %v", inv.InvocationID, err)
		return
	}
	var reasoningEntries []*agentmemory.Entry
	if reasoningQuery != "" {
		reasoningEntries, err = search(reasoningQuery)
		if err != nil {
			log.Printf("[MEMORY] turn=%s reasoning search failed: %v", inv.InvocationID, err)
			return
		}
	}

	block, logLine := renderMemoryEntries(userEntries, reasoningEntries, reasoningQuery != "")
	log.Printf("[MEMORY] turn=%s user_query=%q reasoning_query=%q %s",
		inv.InvocationID, userQuery, reasoningQuery, logLine)
	appendStatusBlock(status, block)
}

// buildMemoryQueries 提取当前轮最后一条真实用户输入及随后的推理尾部句子。
func buildMemoryQueries(messages []model.Message) (string, string) {
	var reasoningParts []string
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		switch msg.Role {
		case model.RoleUser:
			content := strings.TrimSpace(msg.Content)
			if content == "" {
				continue
			}
			// 跳过引擎注入的看图标记消息，避免污染记忆检索查询
			if IsViewMarker(content) {
				continue
			}
			slices.Reverse(reasoningParts)
			reasoning := strings.Join(reasoningParts, " ")
			return content, tailSentences(reasoning, memoryQuerySentences)
		case model.RoleAssistant:
			if reasoning := strings.TrimSpace(msg.ReasoningContent); reasoning != "" {
				reasoningParts = append(reasoningParts, reasoning)
			}
		}
	}
	return "", ""
}

func tailSentences(s string, maxSentences int) string {
	rest := strings.TrimSpace(s)
	if rest == "" || maxSentences <= 0 {
		return ""
	}
	var sentences []string
	state := -1
	for rest != "" {
		var seg string
		seg, rest, state = uniseg.FirstSentenceInString(rest, state)
		if seg == "" {
			break
		}
		if sentence := strings.TrimSpace(seg); sentence != "" {
			sentences = append(sentences, sentence)
		}
	}
	if len(sentences) > maxSentences {
		sentences = sentences[len(sentences)-maxSentences:]
	}
	return strings.Join(sentences, " ")
}

// renderMemoryEntries 去重并分渠道归一化渲染检索命中的记忆条目。
func renderMemoryEntries(userEntries, reasoningEntries []*agentmemory.Entry, includeReasoning bool) (string, string) {
	seen := make(map[string]bool)
	userEntries = prepareMemoryEntries(userEntries, seen)
	reasoningEntries = prepareMemoryEntries(reasoningEntries, seen)

	var sb strings.Builder
	sb.WriteString("[MEMORY]")
	appendMemoryChannel(&sb, "USER", userEntries)
	logLine := fmt.Sprintf("user=%d %s", len(userEntries), memoryEntryTags(userEntries))
	if includeReasoning {
		appendMemoryChannel(&sb, "REASONING", reasoningEntries)
		logLine += fmt.Sprintf(" reasoning=%d %s", len(reasoningEntries), memoryEntryTags(reasoningEntries))
	}
	return sb.String(), strings.TrimSpace(logLine)
}

func prepareMemoryEntries(entries []*agentmemory.Entry, seen map[string]bool) []*agentmemory.Entry {
	prepared := make([]*agentmemory.Entry, 0, memoryChannelResults)
	for _, entry := range entries {
		if entry == nil || entry.Memory == nil || strings.TrimSpace(entry.Memory.Memory) == "" || seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		prepared = append(prepared, entry)
		if len(prepared) == memoryChannelResults {
			break
		}
	}
	return prepared
}

func appendMemoryChannel(sb *strings.Builder, label string, entries []*agentmemory.Entry) {
	sb.WriteString("\n[" + label + "]")
	if len(entries) == 0 {
		sb.WriteString(" 0 hits")
		return
	}
	maxScore := 0.0
	for _, entry := range entries {
		if entry.Score > maxScore {
			maxScore = entry.Score
		}
	}
	for _, entry := range entries {
		percentage := 0
		if maxScore > 0 {
			percentage = int(entry.Score/maxScore*100 + 0.5)
		}
		sb.WriteString(fmt.Sprintf("\n- possibly relevant (%d%%): %s", percentage, entryText(entry)))
	}
}

func memoryEntryTags(entries []*agentmemory.Entry) string {
	tags := make([]string, 0, len(entries))
	for _, entry := range entries {
		tags = append(tags, fmt.Sprintf("%s:%.2f", entry.ID, entry.Score))
	}
	return strings.Join(tags, " ")
}

func appendStatusBlock(status *string, block string) {
	if block == "" {
		return
	}
	if *status != "" {
		*status += "\n"
	}
	*status += block
}

func entryText(e *agentmemory.Entry) string {
	if e == nil || e.Memory == nil {
		return ""
	}
	return strings.Join(strings.Fields(e.Memory.Memory), " ")
}
