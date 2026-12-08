package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func todoUserRecord(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"user", text})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func todoSlashRecord(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"slash", text})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func todoToolCallRecord(t *testing.T, typ, callID, argsJSON string) string {
	t.Helper()
	return engineWireToolRecord(t, typ, model.Message{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID:       callID,
			Function: model.FunctionDefinitionParam{Name: todoWriteToolName, Arguments: []byte(argsJSON)},
		}},
	})
}

func todoToolResultRecord(t *testing.T, callID, content string) string {
	t.Helper()
	return engineWireToolRecord(t, "message", model.Message{
		Role:    "tool",
		ToolID:  callID,
		Content: content,
	})
}

func TestComposeViewTracksTodoWithStrikethroughAndCollapsesOnUserPrompt(t *testing.T) {
	okRes := `{"message":"Todos have been modified successfully."}`
	errRes := `Error: callable tool execution failed: at most one item may be in_progress`

	recs := []string{
		todoUserRecord(t, "帮我整理 todo"),
		todoToolCallRecord(t, "message", "c1", `{"todos":[{"content":"读取配置","activeForm":"正在读取配置","status":"in_progress"},{"content":"修复渲染","activeForm":"正在修复渲染","status":"pending"}]}`),
		todoToolResultRecord(t, "c1", okRes),
		// 第二次更新：第一条 completed，第二条 in_progress；同时模拟 stream delta+message 重复拼接
		todoToolCallRecord(t, "delta", "c2", `{"todos":[{"content":"读取配置","activeForm":"正在读取配置","status":"completed"},`),
		todoToolCallRecord(t, "delta", "c2", `{"content":"修复渲染","activeForm":"正在修复渲染","status":"in_progress"}]}`),
		todoToolCallRecord(t, "message", "c2", `{"todos":[{"content":"读取配置","activeForm":"正在读取配置","status":"completed"},{"content":"修复渲染","activeForm":"正在修复渲染","status":"in_progress"}]}`),
		todoToolResultRecord(t, "c2", okRes),
		// 第三次校验失败的调用不得覆盖有效清单
		todoToolCallRecord(t, "message", "c3", `{"todos":[{"content":"坏数据","activeForm":"坏数据","status":"in_progress"}]}`),
		todoToolResultRecord(t, "c3", errRes),
	}

	eng := &fakeView{records: recs}
	tu := NewTui(eng)
	frame, ok := tu.pullOnce(80)
	if !ok {
		t.Fatal("pullOnce failed")
	}
	if !strings.Contains(frame.todo, "\x1b[") || !strings.Contains(frame.todo, "9m") {
		t.Fatalf("expected SGR strikethrough sequence for completed item, got %q", frame.todo)
	}
	plain := ansi.Strip(frame.todo)
	for _, want := range []string{"[TODO]", "✓ 读取配置", "◐ 正在修复渲染", "(1 done)"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in todo bar:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "坏数据") {
		t.Fatalf("failed todo_write call leaked into todo bar:\n%s", plain)
	}

	// 全部 completed 后本轮仍保留展示全部划线项
	eng.records = append(eng.records,
		todoToolCallRecord(t, "message", "c4", `{"todos":[{"content":"读取配置","activeForm":"正在读取配置","status":"completed"},{"content":"修复渲染","activeForm":"正在修复渲染","status":"completed"}]}`),
		todoToolResultRecord(t, "c4", okRes),
	)
	tu.pull.width = 80
	_, _ = tu.composeView(tu.pull)
	plainDone := ansi.Strip(tu.pull.todo)
	for _, want := range []string{"✓ 读取配置", "✓ 修复渲染", "(2 done)"} {
		if !strings.Contains(plainDone, want) {
			t.Fatalf("all-done todo should stay visible until user prompt, missing %q:\n%s", want, plainDone)
		}
	}

	// 用户手动提交下一条 prompt 时收起 todo 栏
	eng.records = append(eng.records, todoUserRecord(t, "继续下一件事"))
	_, _ = tu.composeView(tu.pull)
	if tu.pull.todo != "" {
		t.Fatalf("all-done todo bar should collapse after manual user prompt, got %q", ansi.Strip(tu.pull.todo))
	}
}

func TestComposeViewKeepsIncompleteTodoAcrossFollowUpUserPromptAndClearsOnNew(t *testing.T) {
	okRes := `{"message":"ok"}`
	eng := &fakeView{records: []string{
		todoUserRecord(t, "第一句"),
		todoToolCallRecord(t, "message", "c1", `{"todos":[{"content":"已完成A","activeForm":"A","status":"completed"},{"content":"未完成B","activeForm":"正在B","status":"in_progress"}]}`),
		todoToolResultRecord(t, "c1", okRes),
		todoUserRecord(t, "补充一句"),
	}}
	tu := NewTui(eng)
	tu.pull.width = 80
	_, _ = tu.composeView(tu.pull)
	plain := ansi.Strip(tu.pull.todo)
	if !strings.Contains(plain, "✓ 已完成A") || !strings.Contains(plain, "◐ 正在B") {
		t.Fatalf("unfinished todo list should remain visible across follow-up prompt:\n%s", plain)
	}

	// /new 边界强制清空清单
	eng.records = append(eng.records, todoSlashRecord(t, "/new"))
	_, _ = tu.composeView(tu.pull)
	if tu.pull.todo != "" {
		t.Fatalf("/new must reset todo bar, got %q", ansi.Strip(tu.pull.todo))
	}
}

func TestRenderTodoBarCapsItemsAndFitsWidth(t *testing.T) {
	items := []todoItem{
		{Content: "d1", ActiveForm: "d1", Status: todoStatusCompleted},
		{Content: "d2", ActiveForm: "d2", Status: todoStatusCompleted},
		{Content: "d3", ActiveForm: "d3", Status: todoStatusCompleted},
		{Content: "active " + strings.Repeat("x", 80), ActiveForm: "active " + strings.Repeat("x", 80), Status: todoStatusInProgress},
		{Content: "p1", ActiveForm: "p1", Status: todoStatusPending},
		{Content: "p2", ActiveForm: "p2", Status: todoStatusPending},
		{Content: "p3", ActiveForm: "p3", Status: todoStatusPending},
		{Content: "p4", ActiveForm: "p4", Status: todoStatusPending},
		{Content: "p5", ActiveForm: "p5", Status: todoStatusPending},
		{Content: "p6", ActiveForm: "p6", Status: todoStatusPending},
	}
	out := renderTodoBar(items, 36)
	lines := strings.Split(out, "\n")
	// 1 header + 8 capped items + 1 summary = 10 lines
	if len(lines) != 10 {
		t.Fatalf("expected 10 lines (header + 8 capped items + summary), got %d:\n%s", len(lines), ansi.Strip(out))
	}
	for i, ln := range lines {
		if w := ansi.StringWidth(ln); w > 36 {
			t.Errorf("line %d overflows width 36 (%d): %q", i, w, ansi.Strip(ln))
		}
	}
	plain := ansi.Strip(out)
	for _, want := range []string{"✓ d2", "✓ d3", "◐ active", "☐ p5", "(1 more · 3 done)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in capped todo bar:\n%s", want, plain)
		}
	}
}
