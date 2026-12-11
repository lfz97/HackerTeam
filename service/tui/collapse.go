package tui

import (
	"fmt"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const tailThinkID = "tail:think"

// argSummaryMaxRunes 限制折叠工具行参数摘要的最大 rune 数。
const argSummaryMaxRunes = 60

// viewBlock 表示 composeView 产出的单个渲染块（id 非空表示可折叠）。
type viewBlock struct {
	id   string
	text string
}

// blockSpan 记录可折叠块在视图全文中的起始行号（0 起，仅当帧有效）。
type blockSpan struct {
	start int
	id    string
}

// scrollAnchor 记录点击切换折叠后的滚动锚点。
type scrollAnchor struct {
	id  string
	row int
	ver uint64 // 点击后的状态版本，仅允许不早于该版本的帧消费
}

// expandState 维护跨 goroutine 共享的思考/工具块展开状态（默认折叠）。
type expandState struct {
	mu  sync.Mutex
	m   map[string]bool
	ver uint64 // 状态版本号，用于过滤过期帧对锚点的消费
}

func newExpandState() *expandState { return &expandState{m: map[string]bool{}} }

func (e *expandState) expanded(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m[id]
}

// toggle 切换指定块的展开状态并递增版本号。
func (e *expandState) toggle(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := !e.m[id]
	e.m[id] = v
	e.ver++
	return v
}

func (e *expandState) version() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ver
}

// clearTail 清除流式尾段展开态；必须在 applyFrame 迁移检测中调用，严禁放入 composeView 重放路径（会误清当前展开）。
func (e *expandState) clearTail() {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.m, tailThinkID)
	e.ver++
}

func (e *expandState) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.m = map[string]bool{}
	e.ver++
}

// resetExpand 在历史重置后清空展开状态、锚点并触发强制重组。
func (t *TUI) resetExpand() {
	t.expand.reset()
	t.anchor = nil
	t.forceCompose.Store(true)
}

// thinkingBlock 根据展开状态渲染思考块；展开态仅对头部加缩进以避免正文双重缩进。
func (t *TUI) thinkingBlock(r string, id string, w int) string {
	if !t.expand.expanded(id) {
		return msgIndent.Render(thinkingCollapsedView(r))
	}
	return msgIndent.Render(thinkingExpandedHeader()) + "\n" + renderThinking(r, w)
}

func thinkingCollapsedView(r string) string {
	return colorText(cFgMostSubtle, "▸ ") + colorText(cFgMuted,
		fmt.Sprintf("Thinking · %d chars", len([]rune(strings.TrimSpace(r)))))
}

func thinkingExpandedHeader() string {
	return colorText(cFgMostSubtle, "▾ ") + colorText(cFgMuted, "Thinking")
}

// toolBlock 根据展开状态渲染工具调用块。
func (t *TUI) toolBlock(entry *wireToolCall, result string, id string, w int) string {
	if !t.expand.expanded(id) {
		return msgIndent.Render(t.toolRender.toolCollapsedView(entry.name, []byte(entry.args), result, w))
	}
	return msgIndent.Render(t.toolRender.toolView(entry.name, []byte(entry.args), result, w))
}

// toolCollapsedView 渲染单行折叠态工具摘要（不展示结果对错图标，避免纯文本误判）。
func (r *toolRenderer) toolCollapsedView(name string, args []byte, result string, w int) string {
	head := toolHeader(name, false, w-msgIndentW)
	budget := min(argSummaryMaxRunes, w-msgIndentW-2-ansi.StringWidth(head))
	if s := r.toolArgSummary(name, args, result, budget); s != "" {
		head += "  " + colorText(cFgMostSubtle, s)
	}
	return head
}

// toolArgSummary 按路径、任务摘要或首个参数生成不超过预算宽度的单行摘要。
func (r *toolRenderer) toolArgSummary(name string, args []byte, result string, budget int) string {
	if budget <= 0 {
		return ""
	}
	obj, ok := decodeJSONObject(args)
	if !ok {
		return ""
	}
	if p := argPath(obj); p != "" {
		return ansi.Truncate(compactLine(p), budget, "…")
	}
	if name == "start_task_run" {
		return ansi.Truncate(startTaskRunSummary(obj, result), budget, "…")
	}
	skip := codeArgFields[name] // 代码正文字段不进摘要
	for _, row := range r.argRows(name, args) {
		if row.key != skip {
			return ansi.Truncate(compactLine(row.val), budget, "…")
		}
	}
	return ""
}

// startTaskRunSummary 提取 start_task_run 的 agent 名称与任务首行作为摘要。
func startTaskRunSummary(obj map[string]any, result string) string {
	agent := stringField(obj, "agent_name")
	if agent == "" {
		// 省略 agent_name 时从结果中读取实际解析的 agent 名
		if ro := resultObjectOf(result); ro != nil {
			agent = stringField(ro, "agent_name")
		}
	}
	head := briefHeadline(stringField(obj, "task"))
	switch {
	case agent != "" && head != "":
		return agent + " · " + head
	case agent != "":
		return agent
	default:
		return head
	}
}

// briefHeadline 从任务简报中提取一行摘要：优先 QUESTION 字段，
// 其次首个既非 task_id 也非 CLASS 的非空行。
func briefHeadline(brief string) string {
	var fallback string
	for _, line := range strings.Split(brief, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "task_id:") {
			continue
		}
		if value, ok := briefField(line, "QUESTION"); ok {
			if value != "" {
				return compactLine(value)
			}
			continue
		}
		if _, ok := briefField(line, "CLASS"); ok {
			continue
		}
		if fallback == "" {
			fallback = compactLine(line)
		}
	}
	return fallback
}

// briefField 识别 "FIELD — value" / "FIELD: value" 形式的简报字段。
func briefField(line, field string) (string, bool) {
	if len(line) < len(field) || !strings.EqualFold(line[:len(field)], field) {
		return "", false
	}
	rest := line[len(field):]
	if rest == "" {
		return "", true
	}
	value := strings.TrimLeft(rest, ": \t-—–")
	if value == rest {
		return "", false // 字段名后必须跟分隔符，避免匹配到同前缀的普通单词
	}
	return strings.TrimSpace(value), true
}

func stringField(obj map[string]any, key string) string {
	s, _ := obj[key].(string)
	return strings.TrimSpace(s)
}

// flushTailBlocks 将流式尾段刷入块列表并绑定指定块 ID。
func (t *TUI) flushTailBlocks(blocks []viewBlock, tailReasoning, tailContent *strings.Builder, w int, id string) []viewBlock {
	if tailReasoning.Len() > 0 {
		blocks = append(blocks, viewBlock{id: id, text: t.thinkingBlock(tailReasoning.String(), id, w)})
		tailReasoning.Reset()
	}
	if tailContent.Len() > 0 {
		blocks = append(blocks, viewBlock{text: renderBody(tailContent.String(), w)})
		tailContent.Reset()
	}
	return blocks
}

// composeBlocks 拼接渲染块为视图全文，并记录可折叠块的起始行索引。
func composeBlocks(blocks []viewBlock) (string, []blockSpan) {
	var sb strings.Builder
	var spans []blockSpan
	cur := 0
	for i, b := range blocks {
		if i > 0 {
			sb.WriteString("\n\n")
			cur++
		}
		if b.id != "" {
			spans = append(spans, blockSpan{start: cur, id: b.id})
		}
		sb.WriteString(b.text)
		cur += strings.Count(b.text, "\n") + 1
	}
	return sb.String(), spans
}

// headerIDAt 根据内容行号匹配可折叠块首行 ID（仅首行响应点击）。
func headerIDAt(spans []blockSpan, line int) (string, bool) {
	for _, s := range spans {
		if s.id != "" && s.start == line {
			return s.id, true
		}
	}
	return "", false
}

// spanByID 按块 ID 查找其在当前帧中的位置。
func spanByID(spans []blockSpan, id string) (blockSpan, bool) {
	for _, s := range spans {
		if s.id == id {
			return s, true
		}
	}
	return blockSpan{}, false
}

// mouseClickHandler 处理左键点击，切换可折叠块展开态并设置滚动锚点。
func (t *TUI) mouseClickHandler(m tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if m.Button != tea.MouseLeft || t.slashPopup.isVisible() || t.resume.isVisible() {
		return t, nil
	}
	// 过滤视口外（todo/输入框/底栏）点击，防止上滚回看时误命中屏幕外块头并拽走视口
	if m.Y >= t.vp.Height() {
		return t, nil
	}
	line := m.Y + t.vp.YOffset()
	id, ok := headerIDAt(t.spans, line)
	if !ok {
		return t, nil
	}
	t.expand.toggle(id)
	t.anchor = &scrollAnchor{id: id, row: m.Y, ver: t.expand.version()}
	t.forceCompose.Store(true) // 绕过 100ms 节流以即时响应点击
	return t, nil
}
