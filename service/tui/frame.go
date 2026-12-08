package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// applyFrame 将 pull 链产出的一帧状态同步到 TUI 模型。
func (t *TUI) applyFrame(m frameMsg) (tea.Model, tea.Cmd) {
	// pullCmd 必须无条件排在首位以维持拉取链不断
	cmds := []tea.Cmd{t.pullCmd()}

	if m.running != t.running {
		t.running = m.running
		if m.running {
			cmds = append(cmds, t.bottom.spinner.Start())
		} else {
			t.bottom.spinner.Stop()
		}
	}

	// 仅当流式思考尾段从本帧消失时清理展开态，严禁放入 compose 重放路径
	if _, was := spanByID(t.spans, tailThinkID); was {
		if _, still := spanByID(m.spans, tailThinkID); !still {
			t.expand.clearTail()
		}
	}
	t.todoText = m.todo
	t.bottom.SetNotice(m.notice)
	t.spans = m.spans
	t.applyViewText(m.view)
	t.recalcComponentSize()

	// 仅当帧版本不早于点击版本时消费滚动锚点，防止在飞旧帧销毁锚点并顶走视口
	if a := t.anchor; a != nil && m.expandVer >= a.ver {
		t.anchor = nil
		if s, ok := spanByID(m.spans, a.id); ok {
			t.vp.SetYOffset(s.start - a.row)
		}
	}

	if m.fatal != nil && !t.fatalHandled {
		// 终态错误渲染后等待任意键退出，保证用户能看到完整诊断信息
		t.fatalHandled = true
		t.waitingKey = true
	}

	if m.bootField != nil {
		t.cfgPage.open(m.bootField)
	}

	return t, tea.Batch(cmds...)
}

// applyViewText 将视图全文写入视口并在原本贴底时保持跟随。
func (t *TUI) applyViewText(text string) {
	t.viewText = text
	// 必须在 SetContent 前获取贴底状态，否则内容增长后同一偏移会被误判为离开底部
	wasBottom := t.vp.AtBottom()
	t.vp.SetContent(strings.TrimRight(text, "\n"))
	if wasBottom {
		t.vp.GotoBottom()
	}
}

func (t *TUI) componentWidth() int {
	return t.width - t.leftPadding - t.rightPadding
}
