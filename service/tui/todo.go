package tui

// TodoBar 状态提取与渲染：从消息记录（records）顺路读取最近一次成功的 todo_write 调用，
// 免除引擎侧 todoTextSink 推送通道与字符串 diff 匹配盲区。已完成条目保留删除线标记，
// 全部完成后持续显示到用户手动提交下一条 prompt 或 /new 时收起。

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	todoWriteToolName = "todo_write"
	todoBarMaxVisible = 8 // 与引擎 TodoStatusBar 保留上限一致，防长清单挤扁视口
)

const (
	todoStatusPending    = "pending"
	todoStatusInProgress = "in_progress"
	todoStatusCompleted  = "completed"
)

type todoItem struct {
	Content    string `json:"content"`
	ActiveForm string `json:"activeForm"`
	Status     string `json:"status"`
}

// todoTracker 在 composeView 全量扫描 records 期间追踪当前有效清单。
type todoTracker struct {
	items []todoItem
}

func (tr *todoTracker) onSlash(text string) {
	if strings.TrimSpace(text) == "/new" {
		tr.items = nil
	}
}

// onUser 在用户手动发送一条新 prompt 时触发：若上一轮清单已全部 completed，自动收起；
// 若仍有待办/进行中条目，说明同一计划跨轮延续，保留展示与后端 session state 对齐。
func (tr *todoTracker) onUser() {
	if len(tr.items) > 0 && allTodosCompleted(tr.items) {
		tr.items = nil
	}
}

// onToolResult 在 todo_write 工具结果落地时更新清单；校验失败/报错的调用直接跳过。
func (tr *todoTracker) onToolResult(name, args, result string) {
	if canonicalToolName(name) != todoWriteToolName {
		return
	}
	if !isTodoWriteSuccess(result) {
		return
	}
	items, ok := parseTodoWriteArgs(args)
	if !ok {
		return
	}
	if len(items) == 0 {
		tr.items = nil
		return
	}
	tr.items = items
}

func isTodoWriteSuccess(result string) bool {
	obj := resultObjectOf(result)
	if obj == nil {
		return false
	}
	if errVal, hasErr := obj["error"]; hasErr && errVal != nil {
		return false
	}
	msg, ok := obj["message"].(string)
	return ok && strings.TrimSpace(msg) != ""
}

// parseTodoWriteArgs 解码 todo_write 工具入参 JSON。
// Stream 模式下 bufferToolCalls 可能将增量分片与定稿 ToolCalls 连续拼接（{...}{...}），
// 因此循环读取流中全部 JSON 对象并取最后一个合法对象。
func parseTodoWriteArgs(raw string) ([]todoItem, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	var latest []todoItem
	found := false
	for {
		var payload struct {
			Todos []todoItem `json:"todos"`
		}
		if err := dec.Decode(&payload); err != nil {
			if err == io.EOF {
				break
			}
			return nil, false
		}
		if payload.Todos == nil || !validTodoItems(payload.Todos) {
			return nil, false
		}
		latest = payload.Todos
		found = true
	}
	if !found {
		return nil, false
	}
	return latest, true
}

func validTodoItems(items []todoItem) bool {
	for _, it := range items {
		if strings.TrimSpace(it.Content) == "" {
			return false
		}
		switch it.Status {
		case todoStatusPending, todoStatusInProgress, todoStatusCompleted:
		default:
			return false
		}
	}
	return true
}

func allTodosCompleted(items []todoItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.Status != todoStatusCompleted {
			return false
		}
	}
	return true
}

// renderTodoBar 把结构化清单渲染成 TodoBar 多行样式文本（w<=0 不裁剪宽度）。
func renderTodoBar(items []todoItem, w int) string {
	if len(items) == 0 {
		return ""
	}
	selected, hiddenPending, totalCompleted := selectTodoIndices(items)
	lines := []string{colorText(cFgMuted, clampTodoLine("[TODO]", w))}

	for i, it := range items {
		if !selected[i] {
			continue
		}
		switch it.Status {
		case todoStatusInProgress:
			label := compactLine(it.ActiveForm)
			if label == "" {
				label = compactLine(it.Content)
			}
			lines = append(lines, colorText(cInfo, clampTodoLine("◐ "+label, w)))
		case todoStatusPending:
			label := compactLine(it.Content)
			lines = append(lines, colorText(cFgBase, clampTodoLine("☐ "+label, w)))
		case todoStatusCompleted:
			lines = append(lines, formatCompletedTodo(it.Content, w))
		}
	}

	var counts []string
	if hiddenPending > 0 {
		counts = append(counts, fmt.Sprintf("%d more", hiddenPending))
	}
	if totalCompleted > 0 {
		counts = append(counts, fmt.Sprintf("%d done", totalCompleted))
	}
	if len(counts) > 0 {
		lines = append(lines, colorText(cFgMuted, clampTodoLine("("+strings.Join(counts, " · ")+")", w)))
	}
	if len(lines) == 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// selectTodoIndices 在总条数超出 todoBarMaxVisible 时优先保住进行中项、最近完成的
// 划线项与即将执行的待办项，并按原始清单顺序输出。
func selectTodoIndices(items []todoItem) (selected []bool, hiddenPending, totalCompleted int) {
	n := len(items)
	selected = make([]bool, n)
	var inProgressIdx, pendingIdx, completedIdx []int
	for i, it := range items {
		switch it.Status {
		case todoStatusInProgress:
			inProgressIdx = append(inProgressIdx, i)
		case todoStatusPending:
			pendingIdx = append(pendingIdx, i)
		case todoStatusCompleted:
			completedIdx = append(completedIdx, i)
		}
	}
	totalCompleted = len(completedIdx)

	if n <= todoBarMaxVisible {
		for i := range selected {
			selected[i] = true
		}
		return selected, 0, totalCompleted
	}

	rem := todoBarMaxVisible
	for _, idx := range inProgressIdx {
		if rem == 0 {
			break
		}
		selected[idx] = true
		rem--
	}

	completedQuota := 0
	if len(completedIdx) > 0 {
		if len(pendingIdx) == 0 && len(inProgressIdx) == 0 {
			completedQuota = min(len(completedIdx), rem)
		} else {
			minCompleted := min(len(completedIdx), min(2, rem))
			completedQuota = min(len(completedIdx), max(minCompleted, rem-len(pendingIdx)))
		}
	}
	pendingQuota := min(len(pendingIdx), rem-completedQuota)

	for i := len(completedIdx) - completedQuota; i < len(completedIdx); i++ {
		selected[completedIdx[i]] = true
	}
	for i := 0; i < pendingQuota; i++ {
		selected[pendingIdx[i]] = true
	}
	hiddenPending = len(pendingIdx) - pendingQuota
	return selected, hiddenPending, totalCompleted
}

func clampTodoLine(s string, w int) string {
	s = compactLine(s)
	if w > 0 {
		return ansi.Truncate(s, w, "…")
	}
	return s
}

func formatCompletedTodo(label string, w int) string {
	line := compactLine(label)
	if w > 0 {
		if w <= 2 {
			return strikeText(cFgMuted, ansi.Truncate("✓ "+line, w, "…"))
		}
		line = ansi.Truncate(line, w-2, "…")
	}
	return todoCompletedLine("✓ " + line)
}
