package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	configBoxWidth  = 72
	configBoxHeight = 16
	configMinTextW  = 30 // 窄屏兜底宽，防负宽 panic
	configTitle     = "First Startup · Model Config"
	configHint      = "←/→ apitype · tab/↑/↓ switch · enter save & start · esc quit"

	configLabelW    = 9
	configFieldW    = 2
	configValueW    = 42
	configInternalW = 512 // 设大内部宽度以禁用 textinput 横滚，显示截断交由 viewValue 控制
	configCharLimit = 512
)

// configFieldSpecs 定义模型配置表单的字段顺序与选项。
var configFieldSpecs = []struct {
	key         string
	label       string
	placeholder string
	choices     []string
}{
	{"model", "Model", "deepseek-reasoner", nil},
	{"baseurl", "Base URL", "https://api.deepseek.com", nil},
	{"apikey", "API Key", "sk-...", nil},
	{"apitype", "API Type", "", []string{"openai", "anthropic"}},
}

// configField 表示单个表单配置项（文本输入框或二选一选项）。
type configField struct {
	key         string
	label       string
	placeholder string
	input       textinput.Model
	choices     []string
	choiceIdx   int
}

func (f *configField) isChoice() bool { return len(f.choices) > 0 }

func (f *configField) moveChoice(delta int) {
	f.choiceIdx = (f.choiceIdx + delta + len(f.choices)) % len(f.choices)
}

func (f *configField) value() string {
	if f.isChoice() {
		return f.choices[f.choiceIdx]
	}
	return f.input.Value()
}

// configPage 管理首次启动模型配置表单的状态与渲染。
type configPage struct {
	fields  []*configField
	focus   int
	errText string
	visible bool
}

// newConfigPage 构造默认隐藏的常驻模型配置页。
func newConfigPage() *configPage {
	p := &configPage{visible: false}
	for _, spec := range configFieldSpecs {
		f := &configField{key: spec.key, label: spec.label, placeholder: spec.placeholder, choices: spec.choices}
		if !f.isChoice() {
			input := textinput.New()
			input.SetVirtualCursor(false) // 隐藏尾部光标，焦点由标签 ▶ 与配色标识
			input.Prompt = ""             // 清除默认 "> " 前缀以对齐表单列
			input.Placeholder = ""        // 占位文本交由 viewValue 统一截断渲染
			input.CharLimit = configCharLimit
			input.SetStyles(textinput.Styles{}) // 清除默认样式，由 viewValue 统一着色
			f.input = input
		}
		p.fields = append(p.fields, f)
	}
	return p
}

// open 打开配置页并灌入预填值，将焦点重置到首项。
func (p *configPage) open(prefill map[string]string) {
	p.errText = ""
	p.focus = 0
	for _, f := range p.fields {
		if f.isChoice() {
			f.choiceIdx = 0
			for i, c := range f.choices {
				if c == prefill[f.key] {
					f.choiceIdx = i
					break
				}
			}
			continue
		}
		f.input.Reset()
		f.input.SetValue(prefill[f.key])
		f.input.Blur()
	}
	if f := p.fields[0]; !f.isChoice() {
		f.input.Focus() // 丢弃 Focus cmd 以避免启用终端光标
	}
	p.visible = true
}

func (p *configPage) isVisible() bool { return p != nil && p.visible }

// moveFocus 切换配置页焦点项（丢弃 Focus cmd 以避免显示终端光标）。
func (p *configPage) moveFocus(delta int) {
	if len(p.fields) == 0 {
		return
	}
	if old := p.fields[p.focus]; !old.isChoice() {
		old.input.Blur()
	}
	p.focus = (p.focus + delta + len(p.fields)) % len(p.fields)
	if f := p.fields[p.focus]; !f.isChoice() {
		f.input.Focus()
	}
}

func (p *configPage) values() map[string]string {
	vals := make(map[string]string, len(p.fields))
	for _, f := range p.fields {
		vals[f.key] = f.value()
	}
	return vals
}

// View 渲染居中排版的配置表单内容。
func (p *configPage) View(termWidth, termHeight int) string {
	boxW := min(configBoxWidth, termWidth)
	st := overlayBoxStyle.Width(boxW)
	textW := max(boxW-st.GetHorizontalFrameSize(), configMinTextW)
	valueW := max(min(configValueW, textW-configFieldW-configLabelW-1), 10)

	lines := []string{configTitle, ""}
	for i, f := range p.fields {
		// 文本项固定大内部宽度以禁用横滚；二选一项 input 为零值不可调用方法
		if !f.isChoice() {
			f.input.SetWidth(configInternalW)
		}
		label := fmt.Sprintf("%-*s", configLabelW, f.label)
		if i == p.focus {
			label = lipgloss.NewStyle().Foreground(cPrimary).Bold(true).Render("▶ " + label)
		} else {
			label = lipgloss.NewStyle().Foreground(cFgMuted).Render(strings.Repeat(" ", configFieldW) + label)
		}
		lines = append(lines, label+" "+f.viewValue(i == p.focus, valueW))
	}
	if p.errText != "" {
		errLine, _ := truncateByWidth("✗ "+p.errText, textW)
		lines = append(lines, "", lipgloss.NewStyle().Foreground(cError).Render(errLine))
	}
	lines = append(lines, "", lipgloss.NewStyle().Foreground(cFgMuted).Render(configHint))

	maxW := 0
	for _, ln := range lines {
		maxW = max(maxW, lipgloss.Width(ln))
	}
	pad := strings.Repeat(" ", max(0, (textW-maxW)/2))
	var b strings.Builder
	for _, ln := range lines {
		b.WriteString(pad + ln + "\n")
	}
	return b.String()
}

// viewValue 渲染配置项的值区（文本按列宽截断后再着色，避免切断 ANSI 序列）。
func (f *configField) viewValue(focused bool, valueW int) string {
	if f.isChoice() {
		parts := make([]string, 0, len(f.choices))
		for i, c := range f.choices {
			if i == f.choiceIdx {
				style := lipgloss.NewStyle().Foreground(cSuccess)
				if focused {
					style = style.Bold(true)
				}
				parts = append(parts, style.Render("● "+c))
			} else {
				parts = append(parts, lipgloss.NewStyle().Foreground(cFgMuted).Render("○ "+c))
			}
		}
		return strings.Join(parts, "   ")
	}

	if strings.TrimSpace(f.input.Value()) == "" {
		if f.placeholder == "" {
			return ""
		}
		ph, _ := truncateByWidth(f.placeholder, valueW)
		return lipgloss.NewStyle().Foreground(cFgMostSubtle).Render(ph)
	}

	raw := strings.TrimRight(f.input.View(), " ")
	text, _ := truncateByWidth(raw, valueW)
	color := cFgSubtle
	if focused {
		color = cFgBase
	}
	return lipgloss.NewStyle().Foreground(color).Render(text)
}

// configPageKeyHandler 模态接管配置页的焦点导航、选项切换与保存提交。
func (t *TUI) configPageKeyHandler(m tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	input := m.String()
	page := t.cfgPage

	switch input {
	case "ctrl+c", "esc":
		// 退出前清理引擎资源
		t.engine.Shutdown()
		return t, tea.Quit
	case "tab", "down":
		page.moveFocus(1)
		return t, nil
	case "shift+tab", "up":
		page.moveFocus(-1)
		return t, nil
	case "enter":
		if err := t.submitFirstStartupConfig(page.values()); err != nil {
			page.errText = err.Error()
			return t, nil
		}
		page.visible = false
		t.vp.GotoBottom()
		t.recalcComponentSize()
		return t, nil
	default:
		f := page.fields[page.focus]
		if f.isChoice() {
			switch input {
			case "left":
				f.moveChoice(-1)
			case "right", " ":
				f.moveChoice(1)
			}
			return t, nil
		}
		var cmd tea.Cmd
		f.input, cmd = f.input.Update(m)
		return t, cmd
	}
}

func (t *TUI) configPageView() string {
	if t.cfgPage == nil || !t.cfgPage.isVisible() {
		return ""
	}
	return t.cfgPage.View(t.width, t.height)
}
