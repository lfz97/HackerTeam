package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	xansi "github.com/charmbracelet/x/ansi"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// composeView 全量重放引擎消息日志并重组为视图全文与可折叠块索引。
func (t *TUI) composeView(st *pullState) (string, []blockSpan) {
	recs := t.fetchRecords()
	var blocks []viewBlock
	if st.bannerDone {
		blocks = append(blocks, viewBlock{text: strings.Trim(st.banner, "\n")})
	}
	w := st.width

	tailReasoning := &strings.Builder{}
	tailContent := &strings.Builder{}
	toolBuf := map[string]*wireToolCall{}
	var todos todoTracker
	for i, line := range recs {
		var rec wireRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}

		if rec.Type == "delta" {
			var m model.Message
			if rec.Msg == nil || json.Unmarshal(rec.Msg, &m) != nil {
				continue
			}
			if m.Role == "tool" {
				// delta 结果先到时直接消费缓冲，以记录序号作稳定 ID 避免后续定稿重复渲染
				if entry, result := takeToolResult(&m, toolBuf); entry != nil {
					todos.onToolResult(entry.name, entry.args, result)
					id := fmt.Sprintf("tool:%d", i)
					blocks = append(blocks, viewBlock{id: id, text: t.toolBlock(entry, result, id, w)})
				}
			} else {
				tailReasoning.WriteString(m.ReasoningContent)
				tailContent.WriteString(m.Content)
				bufferToolCalls(&m, toolBuf)
			}

		} else if rec.Type == "message" {
			var m model.Message
			if rec.Msg == nil || json.Unmarshal(rec.Msg, &m) != nil {
				continue
			}
			if m.Role == "tool" {
				if entry, result := takeToolResult(&m, toolBuf); entry != nil {
					todos.onToolResult(entry.name, entry.args, result)
					id := fmt.Sprintf("tool:%d", i)
					blocks = append(blocks, viewBlock{id: id, text: t.toolBlock(entry, result, id, w)})
				}
			} else {
				bufferToolCalls(&m, toolBuf)
				// 优先使用定稿思考内容，否则消费流式尾段；尾段展开态由 applyFrame 迁移清理
				thinkID := fmt.Sprintf("think:%d", i)
				if m.ReasoningContent != "" {
					blocks = append(blocks, viewBlock{id: thinkID,
						text: t.thinkingBlock(m.ReasoningContent, thinkID, w)})
				} else if tailReasoning.Len() > 0 {
					blocks = append(blocks, viewBlock{id: thinkID,
						text: t.thinkingBlock(tailReasoning.String(), thinkID, w)})
				}
				tailReasoning.Reset()
				if strings.TrimSpace(m.Content) != "" {
					blocks = append(blocks, viewBlock{text: renderBody(m.Content, w)})
				}
				tailContent.Reset()
			}

		} else if view := boundaryViews[rec.Type]; view != nil {
			switch rec.Type {
			case "slash":
				todos.onSlash(rec.Text)
			case "user":
				todos.onUser()
			}
			// 边界记录前先刷出流式尾段并绑定当前记录序号作为稳定块 ID
			blocks = t.flushTailBlocks(blocks, tailReasoning, tailContent, w, fmt.Sprintf("think:%d", i))
			blocks = append(blocks, viewBlock{text: view(rec.Text, w)})
		}
	}
	blocks = t.flushTailBlocks(blocks, tailReasoning, tailContent, w, tailThinkID)
	if st.lastFatal != nil && st.lastFatal.Text != "" {
		blocks = append(blocks, viewBlock{text: renderFatal(st.lastFatal.Text, st.lastFatal.Style, w)})
	}
	st.todo = renderTodoBar(todos.items, w)
	return composeBlocks(blocks)
}

func slashView(text string, _ int) string { return slashEcho(text) }

func warnView(text string, w int) string { return msgIndent.Render(warnText(text, w-msgIndentW)) }

func errView(text string, w int) string { return msgIndent.Render(errText(text, w-msgIndentW)) }

func summaryView(text string, w int) string { return msgIndent.Render(summaryText(text, w-msgIndentW)) }

// boundaryViews 定义自描述边界记录的渲染分发表。
var boundaryViews = map[string]func(text string, w int) string{
	"user":    userBlock,
	"slash":   slashView,
	"warn":    warnView,
	"error":   errView,
	"summary": summaryView,
}

// bufferToolCalls 按 ID 或序号合并增量与完整工具调用分片。
func bufferToolCalls(m *model.Message, toolBuf map[string]*wireToolCall) {
	for i, tc := range m.ToolCalls {
		key := tc.ID
		if key == "" {
			key = fmt.Sprintf("#%d", i)
		}
		entry := toolBuf[key]
		if entry == nil {
			entry = &wireToolCall{}
			toolBuf[key] = entry
		}
		if tc.Function.Name != "" {
			entry.name = tc.Function.Name
		}
		entry.args += string(tc.Function.Arguments)
	}
}

// takeToolResult 按 ToolID 匹配并消费已缓冲的工具调用，无匹配返回 nil。
func takeToolResult(m *model.Message, toolBuf map[string]*wireToolCall) (*wireToolCall, string) {
	entry := toolBuf[m.ToolID]
	if entry == nil {
		return nil, ""
	}
	delete(toolBuf, m.ToolID)
	return entry, m.Content
}

// renderThinking 使用纯文本与弱化左竖线渲染思考块。
func renderThinking(r string, w int) string {
	gw := w - msgIndentW - thinkingFrameW
	if gw < 10 {
		gw = 10
	}
	return msgIndent.Render(thinkingQuote(gw).Render(r))
}

// userBlock 渲染带左侧主色竖线的用户消息 Markdown 块。
func userBlock(text string, w int) string {
	gw := w - userBarFrameW
	if gw < 10 {
		gw = 10
	}
	out, err := renderMarkdownUser(text, gw)
	if err != nil {
		out = text
	}
	out = stripGlamourPad(out)
	return userBar.Render(strings.TrimRight(out, "\n"))
}

const msgIndentW = 2

const thinkingFrameW = 2

const userBarFrameW = 2

// renderBody 使用 glamour 渲染助手 Markdown 正文并附加左缩进。
func renderBody(content string, w int) string {
	gw := w - msgIndentW
	if gw < 10 {
		gw = 10
	}
	out, err := renderMarkdownMain(content, gw)
	if err != nil {
		out = content
	}
	out = stripGlamourPad(out)
	return msgIndent.Render(strings.TrimRight(out, "\n"))
}

// stripGlamourPad 仅去除首尾换行；严禁剥离行尾空格以免误删闭合 SGR 导致规则线错位。
func stripGlamourPad(out string) string {
	return strings.Trim(out, "\n\r")
}

// renderNotice 根据通知类型渲染对应的单行状态文本。
func renderNotice(kind, text string) string {
	if kind == "new_conversation" {
		return noticeNewConversation()
	} else if kind == "cancelled" {
		return noticeCancelled()
	} else if kind == "cleared" {
		return noticeCleared()
	} else if kind == "success" {
		return noticeSuccess(text)
	} else if kind == "warning" {
		return noticeWarning(text)
	} else {
		return noticeSub(text)
	}
}

// hintSpinnerW 为底部 spinner 预留的固定显示宽度。
const hintSpinnerW = 12

// composeHint 按可用宽度分档降级生成底栏常驻提示，避免单行栏折行。
func composeHint(running bool, w int) string {
	avail := w - hintSpinnerW
	full := "type / for commands · click ▸ to expand"
	if running {
		full = "esc to interrupt · " + full
	}
	short := "/ commands · click ▸"
	if running {
		short = "esc interrupt · / · click ▸"
	}
	tiny := "/ · ▸"
	if running {
		tiny = "esc · / · ▸"
	}
	for _, h := range []string{full, short, tiny} {
		if xansi.StringWidth(h) <= avail {
			return noticeSub(h)
		}
	}
	return noticeSub("▸")
}

// renderFatal 按终态样式渲染全宽退出提示。
func renderFatal(text, style string, w int) string {
	if style == "success" {
		return successText(text, w)
	} else if style == "error" {
		return errText(text, w)
	} else {
		return wrapStatusText(text, w)
	}
}

// newGlamourRenderer 创建终端 Markdown 渲染器（宽度低于 40 时回落 80 以免样式劣化）。
func newGlamourRenderer(w int, preserveNL bool) (*glamour.TermRenderer, error) {
	if w < 40 {
		w = 80
	}
	opts := []glamour.TermRendererOption{
		glamour.WithStyles(markdownStyle()),
		glamour.WithWordWrap(w),
	}
	if preserveNL {
		opts = append(opts, glamour.WithPreservedNewLines())
	}
	return glamour.NewTermRenderer(opts...)
}

// renderMarkdownMain 渲染助手正文 Markdown。
func renderMarkdownMain(content string, w int) (string, error) {
	r, err := newGlamourRenderer(w, false)
	if err != nil {
		return "", err
	}
	return r.Render(content)
}

// renderMarkdownUser 渲染保留换行的用户输入 Markdown。
func renderMarkdownUser(text string, w int) (string, error) {
	r, err := newGlamourRenderer(w, true)
	if err != nil {
		return "", err
	}
	return r.Render(text)
}

const (
	crushMargin     = 2
	crushListIndent = 2
)

func hexOf(c string) *string { return &c }

func markdownStyle() ansi.StyleConfig {
	return ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{Color: hexOf("#ECEBF0")},
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{},
			Indent:         new(uint(crushMargin)),
			IndentToken:    new(string("│ ")),
		},
		List: ansi.StyleList{LevelIndent: crushListIndent},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix: "\n",
				Color:       hexOf("#00A4FF"),
				Bold:        new(bool(true)),
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "# ",
				Color:  hexOf("#6B50FF"),
				Bold:   new(bool(true)),
			},
		},
		H2: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "## "}},
		H3: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "### "}},
		H4: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "#### "}},
		H5: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Prefix: "##### "}},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "###### ",
				Color:  hexOf("#12C78F"),
				Bold:   new(bool(false)),
			},
		},
		Strikethrough: ansi.StylePrimitive{CrossedOut: new(bool(true))},
		Emph:          ansi.StylePrimitive{Italic: new(bool(true))},
		Strong:        ansi.StylePrimitive{Bold: new(bool(true))},
		HorizontalRule: ansi.StylePrimitive{
			Color:  hexOf("#3A3943"),
			Format: "\n--------\n",
		},
		Item:        ansi.StylePrimitive{BlockPrefix: "• "},
		Enumeration: ansi.StylePrimitive{BlockPrefix: ". "},
		Task: ansi.StyleTask{
			StylePrimitive: ansi.StylePrimitive{},
			Ticked:         "[✓] ",
			Unticked:       "[ ] ",
		},
		Link:     ansi.StylePrimitive{Color: hexOf("#00A4FF"), Underline: new(bool(true))},
		LinkText: ansi.StylePrimitive{Color: hexOf("#12C78F"), Bold: new(bool(true))},
		Image:    ansi.StylePrimitive{Color: hexOf("#FF60FF"), Underline: new(bool(true))},
		ImageText: ansi.StylePrimitive{
			Color:  hexOf("#858392"),
			Format: "Image: {{.text}} →",
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Color:           hexOf("#EB4268"),
				BackgroundColor: hexOf("#333333"), // 纯中性灰，避免黑底终端偏色
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{Color: hexOf("#3A3943")},
				Margin:         new(uint(crushMargin)),
			},
			Chroma: &ansi.Chroma{
				Text:            ansi.StylePrimitive{Color: hexOf("#BFBCC8")},
				Error:           ansi.StylePrimitive{Color: hexOf("#FFFAF1"), BackgroundColor: hexOf("#EB4268")},
				Comment:         ansi.StylePrimitive{Color: hexOf("#605F6B")},
				CommentPreproc:  ansi.StylePrimitive{Color: hexOf("#FF60FF")},
				Keyword:         ansi.StylePrimitive{Color: hexOf("#00A4FF")},
				KeywordReserved: ansi.StylePrimitive{Color: hexOf("#FF84FF")},
				KeywordType:     ansi.StylePrimitive{Color: hexOf("#4FBEFE")},
				Operator:        ansi.StylePrimitive{Color: hexOf("#BFBCC8")},
				Punctuation:     ansi.StylePrimitive{Color: hexOf("#E8FE96")},
				Name:            ansi.StylePrimitive{Color: hexOf("#BFBCC8")},
				NameBuiltin:     ansi.StylePrimitive{Color: hexOf("#FF60FF")},
				NameTag:         ansi.StylePrimitive{Color: hexOf("#FF60FF")},
				NameAttribute:   ansi.StylePrimitive{Color: hexOf("#4FBEFE")},
				NameClass:       ansi.StylePrimitive{Color: hexOf("#6B50FF"), Underline: new(bool(true)), Bold: new(bool(true))},
				NameDecorator:   ansi.StylePrimitive{Color: hexOf("#F5EF34")},
				NameFunction:    ansi.StylePrimitive{Color: hexOf("#12C78F")},
				LiteralNumber:   ansi.StylePrimitive{Color: hexOf("#00FFB2")},
				LiteralString:   ansi.StylePrimitive{Color: hexOf("#E8FE96")},
				Background:      ansi.StylePrimitive{BackgroundColor: hexOf("#262626")},
			},
		},
		Table: ansi.StyleTable{
			StyleBlock: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{}},
		},
		DefinitionDescription: ansi.StylePrimitive{BlockPrefix: "\n "},
	}
}
