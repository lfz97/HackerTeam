package tui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	todoWriteToolName = "todo_write"
	todoBarMaxVisible = 8 // 与引擎保留上限一致，防长清单挤扁视口
	todoProgressBarW  = 8 // 头部紧凑进度条宽度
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

// todoTracker 在全量重放消息日志期间追踪最新的待办清单。
type todoTracker struct {
	items []todoItem
}

func (tr *todoTracker) onSlash(text string) {
	if strings.TrimSpace(text) == "/new" {
		tr.items = nil
	}
}

// onUser 在用户提交新 prompt 时收起已全部完成的旧清单，未完成则延续显示。
func (tr *todoTracker) onUser() {
	if len(tr.items) > 0 && allTodosCompleted(tr.items) {
		tr.items = nil
	}
}

// onToolResult 解析成功的 todo_write 调用并更新当前清单。
func (tr *todoTracker) onToolResult(name, args, result string) {
	if name != todoWriteToolName {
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

// parseTodoWriteArgs 解码 todo_write 入参；流式分片拼接可能产生连续 JSON 对象，循环读取并取最后一个合法对象。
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

type todoLineStyle struct {
	icon      string
	iconColor color.Color
	bodyColor color.Color
	bold      bool
	strike    bool
}

var todoLineStyles = map[string]todoLineStyle{
	todoStatusInProgress: {icon: "◉", iconColor: cInfo, bodyColor: cFgBase, bold: true},
	todoStatusPending:    {icon: "○", iconColor: cFgMuted, bodyColor: cFgSubtle},
	todoStatusCompleted:  {icon: "✓", iconColor: cSuccessSubtle, bodyColor: cFgMuted, strike: true},
}

// renderTodoBar 将待办清单渲染为左竖线对齐、带紧凑进度头的限高限宽文本。
func renderTodoBar(items []todoItem, w int) string {
	if len(items) == 0 {
		return ""
	}
	selected, hiddenPending, totalCompleted := selectTodoIndices(items)

	framed := w <= 0 || w > todoBarFrameW
	innerW := w
	if framed && w > 0 {
		innerW = w - todoBarFrameW
	}

	itemLines := make([]string, 0, min(len(items), todoBarMaxVisible))
	for i, it := range items {
		if !selected[i] {
			continue
		}
		if line, ok := formatTodoItemLine(it, innerW); ok {
			itemLines = append(itemLines, line)
		}
	}
	if len(itemLines) == 0 {
		return ""
	}

	allDone := allTodosCompleted(items)
	header := renderTodoHeader(len(items), totalCompleted, hiddenPending, allDone, innerW)
	body := strings.Join(append([]string{header}, itemLines...), "\n")
	if !framed {
		return body
	}
	return todoBarBox(allDone).Render(body)
}

func renderTodoHeader(total, completed, hiddenPending int, allDone bool, innerW int) string {
	titlePlain := "Tasks"
	titleStyled := boldText(cFgSubtle, titlePlain)
	countColor := cFgMuted
	if allDone {
		titlePlain = "✓ Tasks"
		titleStyled = colorText(cSuccessSubtle, "✓") + " " + boldText(cSuccessSubtle, "Tasks")
		countColor = cSuccessSubtle
	}

	countPlain := fmt.Sprintf("%d/%d", completed, total)
	if hiddenPending > 0 {
		countPlain += fmt.Sprintf(" · +%d more", hiddenPending)
	}
	countStyled := colorText(countColor, countPlain)

	fullW := ansi.StringWidth(titlePlain) + 2 + todoProgressBarW + 2 + ansi.StringWidth(countPlain)
	if innerW <= 0 || fullW <= innerW {
		bar := renderTodoProgressBar(completed, total, todoProgressBarW)
		return titleStyled + "  " + bar + "  " + countStyled
	}
	compactW := ansi.StringWidth(titlePlain) + 2 + ansi.StringWidth(countPlain)
	if compactW <= innerW {
		return titleStyled + "  " + countStyled
	}
	return colorText(countColor, ansi.Truncate(titlePlain+"  "+countPlain, innerW, "…"))
}

func renderTodoProgressBar(completed, total, barW int) string {
	filled := 0
	if total > 0 {
		filled = (completed * barW) / total
		if completed > 0 && filled == 0 {
			filled = 1
		}
		if completed < total && filled >= barW {
			filled = barW - 1
		}
	}
	var sb strings.Builder
	if filled > 0 {
		sb.WriteString(colorText(cSuccessSubtle, strings.Repeat("━", filled)))
	}
	if rem := barW - filled; rem > 0 {
		sb.WriteString(colorText(cFgMostSubtle, strings.Repeat("─", rem)))
	}
	return sb.String()
}

// selectTodoIndices 超出上限时优先保留进行中、最近完成及待办条目并保持原序。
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

func formatTodoItemLine(it todoItem, innerW int) (string, bool) {
	st, ok := todoLineStyles[it.Status]
	if !ok {
		return "", false
	}
	label := compactLine(it.Content)
	if it.Status == todoStatusInProgress {
		if active := compactLine(it.ActiveForm); active != "" {
			label = active
		}
	}
	prefix := st.icon + " "
	prefixW := ansi.StringWidth(prefix)
	if innerW > 0 {
		if innerW <= prefixW {
			text := ansi.Truncate(prefix+label, innerW, "…")
			return todoStyledLine("", nil, text, st.bodyColor, st.bold, st.strike), true
		}
		label = ansi.Truncate(label, innerW-prefixW, "…")
	}
	return todoStyledLine(st.icon, st.iconColor, label, st.bodyColor, st.bold, st.strike), true
}
