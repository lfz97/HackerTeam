package tui

import (
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// NewPrettyTextArea 创建带圆角边框的多行输入框并聚焦。
func NewPrettyTextArea(width int, height int, charLimit int) (textarea.Model, tea.Cmd) {
	ta := textarea.New()
	ta.SetWidth(width)
	ta.SetHeight(height)
	ta.CharLimit = charLimit
	ta.ShowLineNumbers = false
	ta.DynamicHeight = true
	ta.MinHeight = height
	ta.MaxHeight = height + 4

	// 改绑换行键，防止 textarea 默认吃掉 Enter（Enter 由 keyMsgHandler 拦截提交）
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j"))

	style := textarea.DefaultStyles(false)
	// 显式设置前景色，避免回退为终端默认暗灰
	style.Focused.Base = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(0, 1).
		Foreground(cFgBase)
	style.Focused.Text = lipgloss.NewStyle().Foreground(cFgBase)
	style.Focused.CursorLine = lipgloss.NewStyle()

	ta.SetStyles(style)

	cmd := ta.Focus()
	return ta, cmd
}

// NewPrettyViewport 创建指定宽高的视口组件。
func NewPrettyViewport(width int, height int) viewport.Model {
	vp := viewport.New()
	vp.SetHeight(height)
	vp.SetWidth(width)
	return vp
}

const titleHeight = 2

// overlayBoxStyle 定义所有居中浮层共用的边框与内边距样式。
var overlayBoxStyle = lipgloss.NewStyle().
	Border(lipgloss.RoundedBorder()).
	BorderForeground(lipgloss.Color("62")).
	Padding(1, 2)

// overlayTextSize 从 overlayBoxStyle 扣除边框与内边距，计算文本可用宽高。
func overlayTextSize(boxW, boxH int) (textW, textH int) {
	st := overlayBoxStyle.Width(boxW).Height(boxH)
	return boxW - st.GetHorizontalFrameSize(), boxH - st.GetVerticalFrameSize()
}

// recalcComponentSize 根据当前终端尺寸与动态栏高度重算各组件布局。
func (t *TUI) recalcComponentSize() {
	if t.width <= 0 || t.height <= 0 {
		return
	}
	componentWidth := t.componentWidth()
	t.ta.SetWidth(componentWidth)
	t.vp.SetWidth(componentWidth)
	t.bottom.UpdateGap(componentWidth - lipgloss.Width(t.bottom.spinnerView()) - lipgloss.Width(t.bottom.notice))

	bottomHeight := lipgloss.Height(t.bottom.View())
	todoHeight := 0
	if t.todoText != "" {
		todoHeight = lipgloss.Height(t.todoText)
	}
	maxHeight := t.height - lipgloss.Height(t.ta.View()) - bottomHeight - todoHeight
	if maxHeight < 1 {
		maxHeight = 1
	}
	// 内容未满一屏时按实际行数+1收缩，满屏后锁定在 maxHeight 滚动
	viewportHeight := min(maxHeight, max(1, t.vp.TotalLineCount()+1))
	// 必须在 SetHeight 前记录贴底状态，否则 todo 栏压矮视口后同一 YOffset 会失底
	wasBottom := t.vp.AtBottom()
	t.vp.SetHeight(viewportHeight)
	if wasBottom {
		t.vp.GotoBottom()
	}
}

// draw 组合主界面各区域及当前激活的居中浮层。
func (t *TUI) draw() string {
	// 首次启动配置页打开时隐藏主输入框与底栏
	if cfg := t.configPageView(); cfg != "" {
		back := ""
		if t.width > 0 && t.height > 0 {
			back = lipgloss.NewStyle().Width(t.width).Height(t.height).Render("")
		}
		return t.overlayCentered(configBoxWidth, configBoxHeight, back, cfg)
	}

	messageView := t.vp.View()
	textAreaView := t.ta.View()
	bottomView := t.bottom.View()
	leftPaddingView := lipgloss.NewStyle().Width(t.leftPadding).Height(t.height).Render("")
	rightPaddingView := lipgloss.NewStyle().Width(t.rightPadding).Height(t.height).Render("")

	blocks := []string{messageView}
	if t.todoText != "" {
		blocks = append(blocks, t.todoText)
	}
	blocks = append(blocks, textAreaView, bottomView)
	content := lipgloss.JoinVertical(lipgloss.Left, blocks...)

	content = lipgloss.JoinHorizontal(lipgloss.Left, leftPaddingView, content, rightPaddingView)
	if t.slashPopup.isVisible() {
		content = t.overlayCentered(slashBoxWidth, slashBoxHeight, content, t.slashPopup.View(t.width, t.height))
	}
	if t.resume.isVisible() {
		content = t.overlayCentered(resumeBoxWidth, resumeBoxHeight, content, t.resume.View(t.width, t.height))
	}
	return content
}

// overlayCentered 将浮层内容套用统一盒样式并居中叠加到背景层上。
func (t *TUI) overlayCentered(boxW, boxH int, back string, front string) string {
	boxW = min(boxW, t.width)
	// 盒高随内容收缩，不超过 boxH 与屏高
	boxH = min(lipgloss.Height(front)+overlayBoxStyle.GetVerticalFrameSize(), boxH, t.height)

	box := overlayBoxStyle.
		Width(boxW).
		Height(boxH).
		Render(front)
	x := max(0, (t.width-lipgloss.Width(box))/2)
	y := max(0, (t.height-lipgloss.Height(box))/2)

	content := lipgloss.NewCompositor(
		lipgloss.NewLayer(back),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	).Render()

	return content
}
