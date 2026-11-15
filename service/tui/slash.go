package tui

// ── 斜杠命令注册表与分发 ─────────────────────────────────
//
// 命令语义与维护都在前端，引擎只暴露能力接口（见 engine.go 的 EngineView）
// ——不再有经 inputCh 的字符串 magic word。清单与分发共用 slashRegistry
// 同一条目：分成两份会出现「浮层能选到、分发不认」的静默错配。

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// slashResult 一条命令的执行结果。
// handled 表示输入已被识别为命令，不能再当普通 prompt 提交；prompt 非空时
// 由调用方在命令执行成功后把它作为本轮用户输入提交（例如 /goal 的 objective）。
type slashResult struct {
	cmd       tea.Cmd
	handled   bool
	prompt    string
	keepInput bool // 命令失败时保留输入框内容，便于用户补全或重试
}

// slashCmd 一条斜杠命令：命令文本 + 浮层里显示的描述 + 执行体。
// takesArgs=false 的命令仍然只做精确匹配，避免 "/new foo" 这类未定义输入
// 被误当成命令吞掉；takesArgs=true 时接受 "<cmd> <args>" 形式。
type slashCmd struct {
	cmd       string
	desc      string
	takesArgs bool
	run       func(t *TUI, args string) slashResult
}

// slashRegistry 前端自持的斜杠命令注册表。编译期常量，启动第一刻即非空——
// 不存在"引擎还没发布条目"的空窗，也不存在拉取失败的中间态。
// 顺序即浮层里的呈现顺序。
// NewConversation/ClearRecords 在 running 时拒绝并自行 setNotice；返回值
// 决定是否清空展开状态——拒绝时历史与展开态都必须保持原样。
var slashRegistry = []slashCmd{
	{"/new", "start a new session (clears screen)", false, func(t *TUI, _ string) slashResult {
		// 引擎只做原子换 session；清屏与展开态重置由 TUI 编排。
		if t.engine.NewConversation() {
			if t.engine.ClearRecords() { //running 时拒绝：历史没清，展开态也不能清
				t.resetExpand()
			}
		}
		return slashResult{handled: true}
	}},
	{"/clear", "clear the screen", false, func(t *TUI, _ string) slashResult {
		if t.engine.ClearRecords() { //running 时引擎拒绝：历史没清，展开态也不能清
			t.resetExpand()
		}
		return slashResult{handled: true}
	}},
	{"/resume", "resume a previous session", false, func(t *TUI, _ string) slashResult {
		t.openResume()
		return slashResult{handled: true}
	}},
	{"/goal", "start a goal (usage: /goal <objective>)", true, func(t *TUI, args string) slashResult {
		if err := t.engine.StartGoal(args); err != nil {
			// 引擎已 setNotice；命令仍然 handled，避免 /goal 文本泄漏成普通输入。
			// 保留输入，缺 objective 或 running 拒绝时用户可直接补全/重试。
			return slashResult{handled: true, keepInput: true}
		}
		// goal.Start 必须在 Runner.Run 之前完成；这里把 objective 交给调用方，
		// 由它走正常的 submitInput 路径，和普通用户输入共用同一套 busy 守卫。
		return slashResult{handled: true, prompt: args}
	}},
	{"/exit", "exit HackerTeam", false, func(t *TUI, _ string) slashResult {
		//Shutdown 刻意不加 isRunning 守卫：长任务运行中 /exit 是常态，
		//加了守卫会整段跳过清理，MCP stdio 子进程与 localexec PTY 作业活过进程。
		t.engine.Shutdown()
		return slashResult{cmd: tea.Quit, handled: true}
	}},
}

// dispatchSlash 分发一条斜杠命令（调用方已 TrimSpace）。
//
// 已识别的命令一律 handled=true，绝不与能力接口的返回值（执行成功与否）合并成一个
// 布尔：running 时 NewConversation/ClearRecords 返回 false，若把它当 handled=false
// 就会让命令文本泄漏进 submitInput 当普通 prompt 提交。拒绝语义由引擎侧 setNotice
// 表达，前端只管"这条输入是命令、不是对话"。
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
