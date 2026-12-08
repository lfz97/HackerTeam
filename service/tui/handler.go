package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// keyMsgHandler 按终态等待、模态浮层、主输入框的优先级分发按键消息。
func (t *TUI) keyMsgHandler(m tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	input := m.String()

	if t.waitingKey {
		return t, tea.Quit
	}

	if t.cfgPage.isVisible() {
		return t.configPageKeyHandler(m)
	}
	if t.slashPopup.isVisible() {
		return t.slashPopupKeyHandler(m)
	}
	if t.resume.isVisible() {
		return t.resumeKeyHandler(m)
	}
	return t.mainKeyHandler(m, input)
}

// mainKeyHandler 处理主界面的退出、提交、中断及输入编辑。
func (t *TUI) mainKeyHandler(m tea.KeyPressMsg, input string) (tea.Model, tea.Cmd) {
	switch input {
	case "ctrl+c":
		return t, tea.Quit

	case "enter":
		text := strings.TrimSpace(t.ta.Value())
		if text == "" {
			return t, nil
		}

		res := t.dispatchSlash(text)
		if res.handled {
			// 若命令携带后续 prompt（如 /goal），提交失败时保留原文以免丢失
			if res.prompt != "" {
				if !t.submitInput(res.prompt) {
					t.ta.SetValue(res.prompt)
				} else {
					t.ta.Reset()
				}
			} else if !res.keepInput {
				t.ta.Reset()
			}
			t.vp.GotoBottom()
			t.recalcComponentSize()
			return t, res.cmd
		}
		// 引擎忙时 submitInput 返回 false，保留输入框内容
		if t.submitInput(text) {
			t.ta.Reset()
		}
		t.vp.GotoBottom()
		t.recalcComponentSize()
		return t, nil

	case "esc":
		if t.running {
			t.interrupt()
		}
		return t, nil

	default:
		var cmd tea.Cmd
		t.ta, cmd = t.ta.Update(m)
		t.refilterSlashItems()
		t.recalcComponentSize()
		return t, cmd
	}
}

// slashToken 提取正在键入的斜杠命令前缀，含空白则返回 false。
func slashToken(text string) (string, bool) {
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \t\n") {
		return "", false
	}
	return text, true
}

// refilterSlashItems 根据当前输入框内容重算斜杠补全浮层显隐与候选列表。
func (t *TUI) refilterSlashItems() {
	// 必须在 ta.Update 之后调用，否则会用旧输入值匹配
	tok, ok := slashToken(t.ta.Value())
	if !ok {
		t.slashPopup.switchVisibility(false)
		return
	}

	var matched []slashCmd
	for _, sc := range slashRegistry {
		if strings.HasPrefix(sc.cmd, tok) {
			matched = append(matched, sc)
		}
	}
	if len(matched) == 0 {
		t.slashPopup.switchVisibility(false)
		return
	}
	t.slashPopup.setItems(matched)
	t.slashPopup.switchVisibility(true)
}
