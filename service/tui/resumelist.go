package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	resumeBoxWidth  = 90
	resumeBoxHeight = 18

	resumeMinTextW = 20 // 窄屏兜底宽，防负宽 panic
	resumeTitle    = "Resume Session  (↑/↓ select · enter restore · esc cancel)"

	currentSuffix = "  · current"
	timeColMinGap = 2
)

// resumeList 管理 /resume 会话恢复弹框的状态与渲染。
type resumeList struct {
	items   []wireResumeItem
	index   int
	visible bool
	vp      viewport.Model
}

func newResumeList() *resumeList { return &resumeList{vp: NewPrettyViewport(0, 1)} }

func (r *resumeList) isVisible() bool { return r.visible }

// resumeKeyHandler 处理会话恢复弹框的导航、恢复与取消按键。
func (t *TUI) resumeKeyHandler(m tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	input := m.String()

	switch input {
	case "ctrl+c":
		return t, tea.Quit
	case "esc":
		t.resume.visible = false
		return t, nil
	case "down":
		t.resume.moveDown()
		return t, nil
	case "up":
		t.resume.moveUp()
		return t, nil
	case "enter":
		if id, ok := t.resume.selectedID(); ok && t.checkoutSession(id) {
			t.resume.visible = false
		}
		return t, nil
	}
	return t, nil
}

// setItems 替换候选列表并重置选中索引。
func (r *resumeList) setItems(items []wireResumeItem) {
	r.items = append([]wireResumeItem(nil), items...)
	r.index = 0
}

// moveUp 向上循环移动选中项（空列表早退防除零 panic）。
func (r *resumeList) moveUp() {
	if len(r.items) == 0 {
		return
	}
	r.index = (r.index - 1 + len(r.items)) % len(r.items)
}

// moveDown 向下循环移动选中项（空列表早退防除零 panic）。
func (r *resumeList) moveDown() {
	if len(r.items) == 0 {
		return
	}
	r.index = (r.index + 1) % len(r.items)
}

// selectedID 返回当前选中的会话 ID。
func (r *resumeList) selectedID() (string, bool) {
	if r.index < 0 || r.index >= len(r.items) {
		return "", false
	}
	return r.items[r.index].ID, true
}

// View 渲染自适应高度且选中项跟随滚动的会话列表。
func (r *resumeList) View(termWidth, termHeight int) string {
	boxW := min(resumeBoxWidth, termWidth)
	boxH := min(resumeBoxHeight, termHeight)
	textW, textH := overlayTextSize(boxW, boxH)
	textW = max(textW, resumeMinTextW)

	contentH := len(r.items) + titleHeight
	vpH := min(contentH, textH)
	r.vp.SetWidth(textW)
	r.vp.SetHeight(vpH)
	r.vp.SetContent(resumeTitle + strings.Repeat("\n", titleHeight) + r.renderItems(textW))
	r.vp.EnsureVisible(r.index+titleHeight, 0, 0)
	return r.vp.View()
}

// renderItems 格式化并渲染会话条目及选中高亮。
func (r *resumeList) renderItems(textW int) string {
	var b strings.Builder
	for i, it := range r.items {
		meta := it.UpdatedAt
		if it.Current {
			meta += currentSuffix
		}
		prefix := "  "
		if i == r.index {
			prefix = "▶ "
		}
		maxTitle := textW - lipgloss.Width(prefix) - lipgloss.Width(meta) - timeColMinGap
		maxTitle = max(maxTitle, 10)
		title, usedW := truncateByWidth(it.Title, maxTitle)
		gap := max(1, maxTitle-usedW)
		line := title + strings.Repeat(" ", gap) + meta
		if i == r.index {
			// 先套用样式再拼接前缀，避免样式序列跨行
			line = prefix + lipgloss.NewStyle().Foreground(lipgloss.Color("62")).Bold(true).Render(line)
		} else {
			line = prefix + line
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// truncateByWidth 按终端显示列宽截断字符串（CJK 按 2 列计）并返回截断后宽度。
func truncateByWidth(s string, maxW int) (string, int) {
	w := 0
	for i, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > maxW-1 {
			return s[:i] + "…", w + 1
		}
		w += rw
	}
	return s, w
}
