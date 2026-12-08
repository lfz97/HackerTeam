package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	slashBoxWidth  = 100
	slashBoxHeight = 20

	slashMinTextWidth = 10 // 窄屏兜底宽，防负宽 panic
	slashTitle        = "Commands  (↑/↓ select · enter complete · esc dismiss)"
)

// slashPopup 管理斜杠命令补全浮层的状态与渲染。
type slashPopup struct {
	items   []slashCmd
	index   int
	visible bool
	vp      viewport.Model
}

func newSlashPopup() *slashPopup { return &slashPopup{vp: NewPrettyViewport(0, 1)} }

// View 渲染自动跟随选中项的斜杠命令列表。
func (s *slashPopup) View(termWidth, termHeight int) string {
	boxW := min(slashBoxWidth, termWidth)
	boxH := min(slashBoxHeight, termHeight)
	textW, textH := overlayTextSize(boxW, boxH)
	textW = max(textW, slashMinTextWidth)

	contentH := len(s.items) + titleHeight
	vpH := min(contentH, textH)

	// vp 高度不可超过文本区，lipgloss Height 为最小高度不会自动截断
	s.vp.SetWidth(textW)
	s.vp.SetHeight(vpH)
	s.vp.SetContent(slashTitle + strings.Repeat("\n", titleHeight) + s.renderItems())
	s.vp.EnsureVisible(s.index+titleHeight, 0, 0)
	return s.vp.View()
}

// renderItems 渲染两列对齐的斜杠命令与描述。
func (s *slashPopup) renderItems() string {
	descCol := 0
	for _, v := range s.items {
		descCol = max(descCol, lipgloss.Width(v.cmd)+2)
	}

	var b strings.Builder
	for i, v := range s.items {
		prefix := "  "
		if i == s.index {
			prefix = "▶ "
		}
		gap := max(1, descCol-lipgloss.Width(v.cmd))
		line := v.cmd + strings.Repeat(" ", gap) + v.desc
		if i == s.index {
			// 先套用样式再拼接前缀，避免样式序列跨行
			line = prefix + lipgloss.NewStyle().Foreground(lipgloss.Color("62")).Bold(true).Render(line)
		} else {
			line = prefix + line
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func (s *slashPopup) isVisible() bool { return s.visible }

// slashPopupKeyHandler 处理命令补全浮层的导航、补全与打字重过滤。
func (t *TUI) slashPopupKeyHandler(m tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	input := m.String()

	switch input {
	case "esc", "ctrl+c":
		t.slashPopup.switchVisibility(false)
		return t, nil
	case "down":
		t.slashPopup.moveDown()
		return t, nil
	case "up":
		t.slashPopup.moveUp()
		return t, nil
	case "enter":
		sel, ok := t.slashPopup.selectedCmd()
		if !ok {
			return t, nil
		}
		// 整段替换半截命令并追加空格等待参数
		t.ta.SetValue(sel + " ")
		t.slashPopup.switchVisibility(false)
		t.recalcComponentSize()
		return t, nil
	default:
		var cmd tea.Cmd
		t.ta, cmd = t.ta.Update(m)
		// 键入字符后立即重过滤，保持列表与输入同步
		t.refilterSlashItems()
		t.recalcComponentSize()
		return t, cmd
	}
}

func (s *slashPopup) switchVisibility(visible bool) { s.visible = visible }

// setItems 替换候选列表并重置选中索引。
func (s *slashPopup) setItems(items []slashCmd) {
	s.items = s.items[:0]
	s.items = append(s.items, items...)
	s.index = 0
}

// moveUp 向上循环移动选中项（空列表早退防除零 panic）。
func (s *slashPopup) moveUp() {
	if len(s.items) == 0 {
		return
	}
	s.index = (s.index - 1 + len(s.items)) % len(s.items)
}

// moveDown 向下循环移动选中项（空列表早退防除零 panic）。
func (s *slashPopup) moveDown() {
	if len(s.items) == 0 {
		return
	}
	s.index = (s.index + 1) % len(s.items)
}

// selectedCmd 返回当前选中的命令文本。
func (s *slashPopup) selectedCmd() (string, bool) {
	if s.index < 0 || s.index >= len(s.items) {
		return "", false
	}
	return s.items[s.index].cmd, true
}
