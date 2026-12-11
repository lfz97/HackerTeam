package tui

import (
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/cursor"
	sp "charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

// TUI 实现 bubbletea.Model，负责终端事件循环与子组件调度。
type TUI struct {
	engine EngineView

	vp viewport.Model
	ta textarea.Model

	width  int
	height int

	leftPadding  int
	rightPadding int

	slashPopup *slashPopup
	bottom     *bottom
	resume     *resumeList
	cfgPage    *configPage

	expand       *expandState // 互斥锁保护（事件循环写，pull goroutine 读）
	spans        []blockSpan
	anchor       *scrollAnchor
	forceCompose atomic.Bool // 点击后绕过节流立即重组

	pull *pullState // 仅由串行 pullCmd goroutine 读写

	toolRender *toolRenderer

	viewText     string
	todoText     string
	running      bool
	fatalHandled bool
	waitingKey   bool
}

// NewTui 构造并初始化 TUI 及其子组件。
func NewTui(view EngineView) *TUI {
	return &TUI{
		leftPadding:  2,
		rightPadding: 2,
		vp:           NewPrettyViewport(0, 1),
		slashPopup:   newSlashPopup(),
		bottom: &bottom{
			spinner: NewSpinner(defaultDynamicSpinner, defaultStaticSpinner,
				60*time.Millisecond),
		},
		engine:     view,
		resume:     newResumeList(),
		cfgPage:    newConfigPage(),
		pull:       newPullState(),
		expand:     newExpandState(),
		toolRender: newToolRenderer(paramMappers),
	}
}

// Init 初始化输入框并启动 pull 状态轮询链。
func (t *TUI) Init() tea.Cmd {
	ta, tacmd := NewPrettyTextArea(0, 1, 0)
	t.ta = ta
	return tea.Batch(tacmd, t.pullCmd())
}

// Update 分发终端输入、窗口变化与后台帧消息。
func (t *TUI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m := msg.(type) {
	case frameMsg:
		return t.applyFrame(m)

	case cursor.BlinkMsg:
		t.ta, cmd = t.ta.Update(m)
		return t, cmd

	// 显式匹配 KeyPressMsg，避免 kitty 协议下按键 release 事件触发重复处理
	case tea.KeyPressMsg:
		return t.keyMsgHandler(m)

	case tea.PasteMsg:
		if t.cfgPage.isVisible() {
			// 配置页粘贴时清空预填值实现整字段覆盖（二选一项无输入框直接忽略）
			if f := t.cfgPage.fields[t.cfgPage.focus]; !f.isChoice() {
				f.input.Reset()
				f.input, cmd = f.input.Update(m)
			}
			return t, cmd
		}
		t.ta, cmd = t.ta.Update(m)
		t.recalcComponentSize()
		return t, cmd

	case tea.WindowSizeMsg:
		t.width = m.Width
		t.height = m.Height
		// 按新宽度重排视图
		t.applyViewText(t.viewText)
		t.recalcComponentSize()
		return t, nil

	case tea.MouseWheelMsg:
		t.vp, cmd = t.vp.Update(m)
		t.recalcComponentSize()
		return t, cmd

	case tea.MouseClickMsg:
		return t.mouseClickHandler(m)

	case sp.TickMsg:
		cmd := t.bottom.spinner.Update(m)
		t.recalcComponentSize()
		return t, cmd

	case pullSkipMsg: // 坏帧保活，仅续链
		return t, t.pullCmd()
	}
	return t, nil
}

// View 渲染整屏画面并配置鼠标与备用屏幕模式。
func (t *TUI) View() tea.View {
	v := tea.NewView(t.draw())
	v.MouseMode = tea.MouseModeCellMotion
	v.AltScreen = true
	return v
}

// Run 启动并阻塞运行 bubbletea 主循环。
func (t *TUI) Run() {
	if _, err := tea.NewProgram(t).Run(); err != nil {
		panic("Error running application: " + err.Error())
	}
}
