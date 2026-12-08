package tui

// ── 调色板与消息样式（对齐 crush 的 Charmtone 主题）──────────
//
// 消息区视觉语言参考 crush：用户消息 primary 左竖线、助手纯左缩进、思考块
// 弱化竖线、工具行折叠三角 + info 工具名、错误红底徽章。
// 颜色取值来自 charmbracelet/x/exp/charmtone（与 crush 默认主题一致）。

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	cPrimary       = lipgloss.Color("#6B50FF") // Charple：用户左线、品牌色
	cInfo          = lipgloss.Color("#00A4FF") // Malibu：工具名、链接、标题
	cSuccess       = lipgloss.Color("#00FFB2") // Julep：成功状态
	cSuccessSubtle = lipgloss.Color("#12C78F") // Guac：链接文本、成功正文
	cError         = lipgloss.Color("#EB4268") // Sriracha：错误 tag
	cWarning       = lipgloss.Color("#F5EF34") // Mustard：警告
	cFgBase        = lipgloss.Color("#ECEBF0") // Sash：正文主色
	cFgSubtle      = lipgloss.Color("#BFBCC8") // Smoke：markdown 正文、错误标题
	cFgMuted       = lipgloss.Color("#858392") // Squid：弱化文本、参数、提示
	cFgMostSubtle  = lipgloss.Color("#605F6B") // Oyster：思考块左线
	cCodeBg        = lipgloss.Color("#333333") // 行内代码底色（纯中性灰）
	cCodeBlockBg   = lipgloss.Color("#262626") // 代码块底色（纯中性灰）
	cOnPrimary     = lipgloss.Color("#FFFAF1") // Butter：tag 徽章前景

	// 兼容旧引用：边框沿用 demo 的 "62"（输入框/帮助浮层），次文本对齐 Squid。
	cBorder = lipgloss.Color("62")
	cSub    = cFgMuted

	// 工具块体区竖线：参数区暗灰（输入=既定上下文）、结果区淡绿
	// （饱和度低于 success 主色，错误结果的红色内容仍可辨识）。
	cToolLineIn  = cFgMostSubtle
	cToolLineOut = cSuccessSubtle

	// diff 行条纹底色（crush 同款）：add/del 整行成条纹，行号列深一档，ctx 行透明。
	cDiffAddBg    = lipgloss.Color("#303a30")
	cDiffAddGutBg = lipgloss.Color("#293229")
	cDiffDelBg    = lipgloss.Color("#3a3030")
	cDiffDelGutBg = lipgloss.Color("#332929")
)

const (
	// maxLayoutWidth 整屏主内容列（视口/输入框/横幅/底栏/代码块/diff/表格）的最大列宽：
	// 全屏宽终端下适度收窄两侧留白，兼顾大屏信息密度与居中呼吸感。
	maxLayoutWidth = 180

	// maxProseWidth 纯文字段落（思考块、告警/报错/摘要、不含表格/代码块的正文）
	// 的最大可读列宽（crush 同款行长上限，避免超宽屏单行文字过长影响扫读）。
	maxProseWidth = 120
)

// layoutWidth 容器与宽内容块（代码/diff/表格/工具输出）的可用列宽。
func layoutWidth(w int) int {
	if w > maxLayoutWidth {
		return maxLayoutWidth
	}
	return w
}

// proseWidth 纯文字块的可读列宽（在可用宽度 w 内不超过 maxProseWidth）。
func proseWidth(w int) int {
	if w > maxProseWidth {
		return maxProseWidth
	}
	return w
}

// ── 消息块样式 ─────────────────────────────────────────

// msgIndent 助手侧消息块的统一左缩进（crush AssistantBlurred：PaddingLeft(2)，
// 无边框无前缀符号）。
var msgIndent = lipgloss.NewStyle().PaddingLeft(2)

// userBar 用户消息：primary 色左竖线 + 1 列缩进（crush UserBlurred）。
var userBar = lipgloss.NewStyle().
	PaddingLeft(1).
	BorderLeft(true).
	BorderStyle(lipgloss.NormalBorder()).
	BorderForeground(cPrimary)

// thinkingQuote 思考块：弱化左竖线 + 缩进（弃用底色变体：大面积底色洗在
// 黑底终端上会被读成色块）。Width 由调用方按文本宽度传入。
func thinkingQuote(w int) lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(cFgMuted).
		PaddingLeft(1).
		Width(w - 1). // 减去 border 一列
		BorderLeft(true).
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(cFgMostSubtle)
}

// errorTag 错误徽章：红底浅字（crush Messages.ErrorTag）。
var errorTag = lipgloss.NewStyle().Padding(0, 1).Background(cError).Foreground(cOnPrimary)

// ── 状态/生命周期消息（无装饰符号，语义由颜色承载——沿用项目规则）──
//
// 本组消息与正文/思考/工具块共享"compose 阶段排完版、viewport 零改写"契约
// （viewport SoftWrap=false 只横向裁切不换行）：宽度作参数传入，进 viewport
// 前自己折行。

// wrapStatusText 状态消息正文的清洗与折行：剥 ANSI、\r\n 归一、tab 展开
// 4 空格（宽度测量把 \t 计 0 列而终端展开到制表位，不清洗会"测量达标、
// 实际超宽"，同 cleanBlock 的坑），再按 limit 词级折行（超长无空格词回退
// 按列硬折，行宽不超 limit）。limit 兜底 10（同思考块/工具块的防负宽）。
func wrapStatusText(s string, limit int) string {
	s = ansi.Strip(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\t", tabSpaces)
	s = strings.TrimSpace(s)
	if limit < 10 {
		limit = 10
	}
	return ansi.Wrap(s, limit, "")
}

// colorLines 多行文本逐行上色：每行独立成对的 SGR/reset，行间不共享活跃
// 序列（SGR 跨行残留会串色，同 stripGlamourPad 注释的坑）。
func colorLines(c color.Color, s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = colorText(c, ln)
	}
	return strings.Join(lines, "\n")
}

// errorTagW ERROR 徽章占宽（含两侧 padding，现值 7）。
var errorTagW = lipgloss.Width(errorTag.Render("ERROR"))

// errText 错误消息：ERROR 徽章 + 弱化正文（按 w 词级折行）。
// 徽章只出首行，续行悬挂缩进对齐首行正文。
func errText(text string, w int) string {
	limit := w - errorTagW - 1 // 扣徽章与随后的空格
	if limit < 10 {
		limit = 10
	}
	indent := strings.Repeat(" ", errorTagW+1)
	var lines []string
	for i, ln := range strings.Split(wrapStatusText(text, limit), "\n") {
		if i == 0 {
			lines = append(lines, errorTag.Render("ERROR")+" "+colorText(cFgSubtle, ln))
		} else {
			lines = append(lines, indent+colorText(cFgSubtle, ln))
		}
	}
	return strings.Join(lines, "\n")
}

// successText 成功消息（淡绿正文，按 w 词级折行）。
func successText(text string, w int) string {
	return colorLines(cSuccessSubtle, wrapStatusText(text, w))
}

// warnText 警告消息（黄，按 w 词级折行）。
func warnText(text string, w int) string {
	return colorLines(cWarning, wrapStatusText(text, w))
}

// slashEcho 斜杠指令回显（弱化，弱到不抢对话内容的视觉权重）。
func slashEcho(text string) string {
	return colorText(cFgMuted, text)
}

// summaryText 摘要提示（淡绿，按 w 词级折行）。
func summaryText(text string, w int) string {
	return colorLines(cSuccessSubtle, wrapStatusText("summary generated:\n"+text, w))
}

// ── 工具块头部行（crush toolHeader：折叠三角 + info 工具名）──
// 参数行/结果行/内容块由 toolview.go 的 toolView 负责。

// toolHeader 头部行：折叠三角 + 工具名。折叠/展开三角是点击提示；
// 刻意不显示 ✓/✗：框架把工具错误直接写成 Content，没有结构化错误位，
// 文本枚举必然误判，折叠行只呈现"可展开"这一确定信息。
// limit 为去缩进后的可用列数，超长名字按显示宽度截断：折叠行不折行，
// 溢出会让终端视觉换行、破坏行号命中。
func toolHeader(name string, expanded bool, limit int) string {
	arrow := "▸"
	if expanded {
		arrow = "▾"
	}
	prefix := colorText(cFgMostSubtle, arrow) + " "
	maxName := limit - 2 // 三角(1)+空格(1)
	if maxName < 1 {
		maxName = 1
	}
	return prefix + colorText(cInfo, ansi.Truncate(name, maxName, "…"))
}

// compactLine 多行文本压成单行：剥 ANSI 与回车（PTY \r\n、颜色码进视图会
// 串色）、换行转空格、tab 展开 4 空格（宽度测量坑，见 cleanBlock 注释）。
func compactLine(s string) string {
	s = ansi.Strip(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", tabSpaces)
	s = strings.ReplaceAll(s, "  ", " ")
	return strings.TrimSpace(s)
}

// ── bar 通知（单行、无首尾换行）──────────────────────────

// noticeNewConversation 新对话通知（info）。
func noticeNewConversation() string {
	return colorText(cInfo, "new conversation started")
}

// noticeCancelled 取消通知（黄）。
func noticeCancelled() string {
	return colorText(cWarning, "session cancelled")
}

// noticeCleared 清屏通知（info，同 new_conversation 的中性信息色）。
func noticeCleared() string {
	return colorText(cInfo, "history cleared")
}

// noticeSuccess 成功通知（淡绿）。
func noticeSuccess(text string) string {
	return colorText(cSuccessSubtle, text)
}

// noticeWarning 警告通知（黄）。
func noticeWarning(text string) string {
	return colorText(cWarning, text)
}

// noticeSub 兜底：弱化文本色。
func noticeSub(text string) string {
	return colorText(cFgMuted, text)
}

// ── todo 清单栏 ─────────────────────────────────────────

// todoLines 把 TodoBar 的多行纯文本逐行上色：
// [TODO] 头行与 (N done) 计数行弱化、◐ 进行中 info 色、☐ 待办正文色。
// ANSI 输出下方括号是字面量，无需转义。
func todoLines(text string) string {
	colorOf := func(line string) color.Color {
		if strings.HasPrefix(line, "◐ ") {
			return cInfo
		} else if strings.HasPrefix(line, "☐ ") {
			return cFgBase
		} else { // [TODO] 头行、计数行
			return cFgMuted
		}
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = colorText(colorOf(line), line)
	}
	return strings.Join(lines, "\n")
}

// colorText 前景色包装。
func colorText(c color.Color, text string) string {
	return lipgloss.NewStyle().Foreground(c).Render(text)
}

// ── diff 条纹（add/del 行底色）────────────────────────────

// diffKindBg add/del 行的条纹底色（行号列、内容列两档深度）；
// ctx/gap 返回 nil（无底色，保持透明）。
func diffKindBg(kind string) (gut, con color.Color) {
	switch kind {
	case "add":
		return cDiffAddGutBg, cDiffAddBg
	case "del":
		return cDiffDelGutBg, cDiffDelBg
	}
	return nil, nil
}

// diffCell 前景+底色单格；bg 为 nil 退化为纯前景（等价 colorText）。
// 嵌套 colorText 会被内层 reset 打断底色，条纹内的格子必须走这里。
func diffCell(fg, bg color.Color, text string) string {
	s := lipgloss.NewStyle().Foreground(fg)
	if bg != nil {
		s = s.Background(bg)
	}
	return s.Render(text)
}

// bgCell 纯底色格（条纹 gutter 与行尾补齐的空格）。
func bgCell(bg color.Color, text string) string {
	return lipgloss.NewStyle().Background(bg).Render(text)
}

// bgSGRSeq 底色起始序列：ansi.Hardwrap 折行不跨行重发活跃 SGR，
// 续行内容需手动前置。取 lipgloss 渲染 "X" 的前缀段（SGR 只含
// 数字/分号/字母 m，不会撞上 X）。
func bgSGRSeq(c color.Color) string {
	pre, _, _ := strings.Cut(lipgloss.NewStyle().Background(c).Render("X"), "X")
	return pre
}
