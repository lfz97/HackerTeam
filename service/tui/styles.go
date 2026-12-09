package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	cPrimary       = lipgloss.Color("#6B50FF")
	cInfo          = lipgloss.Color("#00A4FF")
	cSuccess       = lipgloss.Color("#00FFB2")
	cSuccessSubtle = lipgloss.Color("#12C78F")
	cError         = lipgloss.Color("#EB4268")
	cWarning       = lipgloss.Color("#F5EF34")
	cFgBase        = lipgloss.Color("#ECEBF0")
	cFgSubtle      = lipgloss.Color("#BFBCC8")
	cFgMuted       = lipgloss.Color("#858392")
	cFgMostSubtle  = lipgloss.Color("#605F6B")
	cOnPrimary     = lipgloss.Color("#FFFAF1")

	cToolLineIn  = cFgMostSubtle
	cToolLineOut = cSuccessSubtle

	cDiffAddBg    = lipgloss.Color("#303a30")
	cDiffAddGutBg = lipgloss.Color("#293229")
	cDiffDelBg    = lipgloss.Color("#3a3030")
	cDiffDelGutBg = lipgloss.Color("#332929")
)

var msgIndent = lipgloss.NewStyle().PaddingLeft(2)

var userBar = lipgloss.NewStyle().
	PaddingLeft(1).
	BorderLeft(true).
	BorderStyle(lipgloss.NormalBorder()).
	BorderForeground(cPrimary)

// thinkingQuote 返回指定文本宽度的思考块引用样式。
func thinkingQuote(w int) lipgloss.Style {
	return lipgloss.NewStyle().
		Foreground(cFgMuted).
		PaddingLeft(1).
		Width(w - 1).
		BorderLeft(true).
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(cFgMostSubtle)
}

var errorTag = lipgloss.NewStyle().Padding(0, 1).Background(cError).Foreground(cOnPrimary)

// wrapStatusText 清洗 ANSI/控制字符、展开 tab（防止宽度测量计 0 列而终端超宽）并按列宽折行。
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

// colorLines 为每行独立包裹前景色与重置序列，避免 SGR 跨行残留导致串色。
func colorLines(c color.Color, s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = colorText(c, ln)
	}
	return strings.Join(lines, "\n")
}

var errorTagW = lipgloss.Width(errorTag.Render("ERROR"))

// errText 渲染带 ERROR 徽章及悬挂缩进的多行错误文本。
func errText(text string, w int) string {
	limit := w - errorTagW - 1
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

func warnText(text string, w int) string {
	return colorLines(cWarning, wrapStatusText(text, w))
}

func slashEcho(text string) string {
	return colorText(cFgMuted, text)
}

func summaryText(text string, w int) string {
	return colorLines(cSuccessSubtle, wrapStatusText("summary generated:\n"+text, w))
}

// toolHeader 渲染带折叠箭头的单行工具标题，超宽按显示列截断（不展示推测对错图标）。
func toolHeader(name string, expanded bool, limit int) string {
	arrow := "▸"
	if expanded {
		arrow = "▾"
	}
	prefix := colorText(cFgMostSubtle, arrow) + " "
	maxName := limit - 2
	if maxName < 1 {
		maxName = 1
	}
	return prefix + colorText(cInfo, ansi.Truncate(name, maxName, "…"))
}

// compactLine 清除 ANSI、回车与换行并展开 tab，将文本压缩为单行。
func compactLine(s string) string {
	s = ansi.Strip(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", tabSpaces)
	s = strings.ReplaceAll(s, "  ", " ")
	return strings.TrimSpace(s)
}

func noticeNewConversation() string {
	return colorText(cInfo, "new conversation started")
}

func noticeCancelled() string {
	return colorText(cWarning, "session cancelled")
}

func noticeCleared() string {
	return colorText(cInfo, "history cleared")
}

func noticeSuccess(text string) string {
	return colorText(cSuccessSubtle, text)
}

func noticeWarning(text string) string {
	return colorText(cWarning, text)
}

func noticeSub(text string) string {
	return colorText(cFgMuted, text)
}

const todoBarFrameW = 2 // 左竖线 1 列 + 左内边距 1 列

// todoBarBox 生成 TodoBar 容器样式（左竖线对齐输入框与消息流，全完成时切为绿色）。
func todoBarBox(allDone bool) lipgloss.Style {
	borderColor := cFgMostSubtle
	if allDone {
		borderColor = cSuccessSubtle
	}
	return lipgloss.NewStyle().
		PaddingLeft(1).
		BorderLeft(true).
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(borderColor)
}

// todoStyledLine 渲染带独立图标色与正文样式的单行文本。
func todoStyledLine(icon string, iconColor color.Color, body string, bodyColor color.Color, bold, strike bool) string {
	s := lipgloss.NewStyle().Foreground(bodyColor)
	if bold {
		s = s.Bold(true)
	}
	if strike {
		s = s.Strikethrough(true)
	}
	if icon == "" {
		return s.Render(body)
	}
	return colorText(iconColor, icon) + " " + s.Render(body)
}

func colorText(c color.Color, text string) string {
	return lipgloss.NewStyle().Foreground(c).Render(text)
}

func boldText(c color.Color, text string) string {
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render(text)
}

// diffKindBg 返回 add/del 行的行号列与内容列条纹底色。
func diffKindBg(kind string) (gut, con color.Color) {
	switch kind {
	case "add":
		return cDiffAddGutBg, cDiffAddBg
	case "del":
		return cDiffDelGutBg, cDiffDelBg
	}
	return nil, nil
}

// diffCell 渲染带前景色与可选底色的单元格（避免内层 reset 打断底色）。
func diffCell(fg, bg color.Color, text string) string {
	s := lipgloss.NewStyle().Foreground(fg)
	if bg != nil {
		s = s.Background(bg)
	}
	return s.Render(text)
}

func bgCell(bg color.Color, text string) string {
	return lipgloss.NewStyle().Background(bg).Render(text)
}

// bgSGRSeq 提取指定背景色的起始 SGR 序列，供硬折行续行手动补发底色。
func bgSGRSeq(c color.Color) string {
	pre, _, _ := strings.Cut(lipgloss.NewStyle().Background(c).Render("X"), "X")
	return pre
}
