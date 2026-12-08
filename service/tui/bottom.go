package tui

import (
	"strings"
)

// bottom 表示底部单行栏（spinner + gap + notice）。
type bottom struct {
	spinner *spinner
	gap     int
	notice  string
}

func (b *bottom) UpdateGap(gap int) {
	b.gap = gap
}

// SetNotice 更新通知文本（须在事件循环内调用）。
func (b *bottom) SetNotice(notice string) {
	b.notice = notice
}

func (b *bottom) spinnerView() string {
	return b.spinner.View()
}

func (b *bottom) View() string {
	// 启动早期或窄屏下 gap 可能为负，strings.Repeat 负数会 panic
	gap := max(0, b.gap)
	return b.spinner.View() + strings.Repeat(" ", gap) + b.notice
}
