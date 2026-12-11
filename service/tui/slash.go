package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// slashResult 表示斜杠命令的分发及后续输入提交结果。
type slashResult struct {
	cmd       tea.Cmd
	handled   bool
	prompt    string
	keepInput bool
}

// slashCmd 定义单条斜杠命令的匹配规则、说明与执行体。
type slashCmd struct {
	cmd       string
	desc      string
	takesArgs bool
	run       func(t *TUI, args string) slashResult
}

// slashRegistry 定义前端持有的斜杠命令注册表与执行逻辑。
var slashRegistry = []slashCmd{
	{"/new", "start a new session (clears screen)", false, func(t *TUI, _ string) slashResult {
		// 引擎侧原子完成清屏、/new 记录与会话重置，避免记录和通知被后续清屏覆盖
		if t.newConversation() {
			t.resetExpand()
		}
		return slashResult{handled: true}
	}},
	{"/clear", "clear the screen", false, func(t *TUI, _ string) slashResult {
		if t.clearRecords() { // running 时拒绝清屏，历史未清则不重置展开态
			t.resetExpand()
		}
		return slashResult{handled: true}
	}},
	{"/resume", "resume a previous session", false, func(t *TUI, _ string) slashResult {
		t.openResume()
		return slashResult{handled: true}
	}},
	{"/goal", "start a goal (usage: /goal <objective>)", true, func(t *TUI, args string) slashResult {
		if err := t.startGoal(args); err != nil {
			// handled=true 防止命令泄漏为普通输入，保留输入便于补全或重试
			return slashResult{handled: true, keepInput: true}
		}
		// StartGoal 须在 SubmitInput 前完成，随后交由通用提交路径执行
		return slashResult{handled: true, prompt: args}
	}},
	{"/exit", "exit HackerTeam", false, func(t *TUI, _ string) slashResult {
		return slashResult{cmd: tea.Quit, handled: true}
	}},
}

// dispatchSlash 匹配并执行斜杠命令；已识别命令恒返回 handled=true 以防泄漏为普通输入。
func (t *TUI) dispatchSlash(input string) slashResult {
	for _, sc := range slashRegistry {
		if input == sc.cmd {
			return sc.run(t, "")
		}
		if !sc.takesArgs || !strings.HasPrefix(input, sc.cmd) {
			continue
		}
		rest := input[len(sc.cmd):]
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		return sc.run(t, strings.TrimSpace(rest))
	}
	return slashResult{}
}
