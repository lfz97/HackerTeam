package functionTools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/resultformat"
	"trpc.group/trpc-go/trpc-agent-go/tool/todo"
)

const todoWriteToolName string = "todo_write"

// GetTodoTools 返回经包装的 todo_write 工具，按 invocation branch 隔离维护跨轮任务清单。
func GetTodoTools() []tool.Tool {
	return []tool.Tool{todoTool{Tool: todo.New()}}
}

// todoTool 包装框架内置 todo 工具，裁剪返回内容以避免与状态栏重复占用 token。
type todoTool struct {
	*todo.Tool
}

// ResultFormatter 实现框架鸭子接口，仅返回 message 字段供 TUI 渲染与模型提示。
func (t todoTool) ResultFormatter() resultformat.Formatter {
	return resultformat.FormatterFunc[todo.Output](
		func(_ context.Context, out todo.Output) (string, error) {
			b, err := json.Marshal(struct {
				Message string `json:"message"`
			}{Message: out.Message})
			if err != nil {
				return "", fmt.Errorf("todo_write: format result: %w", err)
			}
			return string(b), nil
		},
	)
}

// customTodoToolPrompt 覆盖框架默认文案以适配路由台账语义，且须与 todo.validateTodos 运行时约束一致。
const customTodoToolPrompt = `## Task ledger (todo_write)

todo_write is the routing ledger for the engagement, not a queue you must grind through yourself.

Each item records one piece of work with its route:
- content:    the question or deliverable plus its route — yourself, a script, or a Worker dispatch (include async run ids once dispatched).
- activeForm: present-continuous form, e.g. "Verifying captcha bypass".
- status:     pending | in_progress | completed.

Rules (enforced by the tool — violating calls fail):
- At most ONE item in_progress: your own critical path. Dispatched runs are recorded in item text and tracked via list_task_runs, not as extra in_progress items.
- content and activeForm non-empty; content unique across the list.
- Each call replaces the entire list — send the full updated list every time.
- Mark a task completed immediately when it is done; keep it pending until then.

Re-route as facts change: an item planned as self-work that turns out to be a pre-writable, self-contained discriminator becomes a dispatch; an item blocked on a Worker becomes yours again when it comes back partial, blocked, or unfinished.`

// GetTodoToolPrompt 返回供 Operator 系统提示词注入的 todo_write 使用说明。
func GetTodoToolPrompt() string {
	return customTodoToolPrompt
}

// todoStatusBarMaxPending 限制状态栏展示的待办条数，防止尾部消息过长。
const todoStatusBarMaxPending = 8

// TodoStatusBar 返回当前会话分支下 todo 清单的紧凑状态摘要，无清单时返回空串。
func TodoStatusBar(ctx context.Context) string {
	inv, ok := agent.InvocationFromContext(ctx)
	if !ok || inv == nil || inv.Session == nil {
		return ""
	}
	items, err := todo.GetTodos(inv.Session, inv.Branch)
	if err != nil || len(items) == 0 {
		return ""
	}
	return renderTodoStatusBar(items)
}

// renderTodoStatusBar 将 todo 清单渲染为多行紧凑摘要，供状态栏注入使用。
func renderTodoStatusBar(items []todo.Item) string {
	var inProgressText string
	var pendingTexts []string
	pending, completed := 0, 0
	for _, it := range items {
		switch it.Status {
		case todo.StatusInProgress:
			inProgressText = strings.TrimSpace(it.ActiveForm)
		case todo.StatusPending:
			pending++
			if len(pendingTexts) < todoStatusBarMaxPending {
				pendingTexts = append(pendingTexts, strings.TrimSpace(it.Content))
			}
		case todo.StatusCompleted:
			completed++
		}
	}
	lines := []string{"[TODO]"}
	if inProgressText != "" {
		lines = append(lines, "◐ "+inProgressText)
	}
	for _, text := range pendingTexts {
		lines = append(lines, "☐ "+text)
	}
	var counts []string
	if hidden := pending - len(pendingTexts); hidden > 0 {
		counts = append(counts, fmt.Sprintf("%d more", hidden))
	}
	if completed > 0 {
		counts = append(counts, fmt.Sprintf("%d done", completed))
	}
	if len(counts) > 0 {
		lines = append(lines, "("+strings.Join(counts, " · ")+")")
	}
	if len(lines) == 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}
