package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func engineWireToolRecord(t *testing.T, typ string, m model.Message) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Type string         `json:"type"`
		Msg  *model.Message `json:"msg,omitempty"`
	}{typ, &m})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWireRecordWithMetaRendersToolBlock(t *testing.T) {
	args := `{"path":"x.go"}`
	callRec1 := engineWireToolRecord(t, "delta", model.Message{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID:       "t1",
			Function: model.FunctionDefinitionParam{Name: "write_file", Arguments: []byte(args[:4])},
		}},
	})
	callRec2 := engineWireToolRecord(t, "delta", model.Message{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID:       "t1",
			Function: model.FunctionDefinitionParam{Name: "write_file", Arguments: []byte(args[4:])},
		}},
	})
	resultRec := engineWireToolRecord(t, "message", model.Message{
		Role:    "tool",
		ToolID:  "t1",
		Content: `{"wrote":44}`,
	})

	fake := &fakeView{records: []string{callRec1, callRec2, resultRec}}
	ft := NewTui(fake)
	ft.pull.width = 120
	view, spans := ft.composeView(ft.pull)
	flat := ansi.Strip(view)
	if !strings.Contains(flat, "write_file") || !strings.Contains(flat, "x.go") {
		t.Fatalf("collapsed tool header missing name/path:\n%s", flat)
	}
	if strings.Contains(flat, "44") {
		t.Fatalf("collapsed tool block leaked result content:\n%s", flat)
	}
	if len(spans) != 1 || spans[0].id != "tool:2" {
		t.Fatalf("want one tool span with stable id, got %#v", spans)
	}
	ft.expand.toggle("tool:2")
	view, spans = ft.composeView(ft.pull)
	flat = ansi.Strip(view)
	for _, want := range []string{"write_file", "path", "x.go", "44"} {
		if !strings.Contains(flat, want) {
			t.Errorf("%q missing from expanded tool block:\n%s", want, flat)
		}
	}
	if len(spans) != 1 || spans[0].start != 0 {
		t.Fatalf("expanded block header must stay at line 0, got %#v", spans)
	}
}

func TestWireRecordDeltaAndFinalMessageDoesNotDuplicateToolArgs(t *testing.T) {
	// 贴近真实 OpenAI/Anthropic 流：只有首个增量块带 ToolCall ID，后续块仅带 Index。
	args := `{"path":"x.go"}`
	idx := 0
	mk := func(id, a string) model.Message {
		return model.Message{
			Role: "assistant",
			ToolCalls: []model.ToolCall{{
				ID:       id,
				Index:    &idx,
				Function: model.FunctionDefinitionParam{Name: "write_file", Arguments: []byte(a)},
			}},
		}
	}
	fake := &fakeView{
		records: []string{
			engineWireToolRecord(t, "delta", mk("t1", args[:4])),
			engineWireToolRecord(t, "delta", mk("", args[4:])),
			engineWireToolRecord(t, "message", mk("t1", args)),
			engineWireToolRecord(t, "message", model.Message{Role: "tool", ToolID: "t1", Content: `{"wrote":44}`}),
		},
	}
	ft := NewTui(fake)
	ft.pull.width = 120
	view, _ := ft.composeView(ft.pull)
	flat := ansi.Strip(view)
	if !strings.Contains(flat, "x.go") {
		t.Fatalf("stream + finalized message must preserve collapsed arg summary:\n%s", flat)
	}

	ft.expand.toggle("tool:3")
	view, _ = ft.composeView(ft.pull)
	flat = ansi.Strip(view)
	for _, want := range []string{"path", "x.go", "wrote", "44"} {
		if !strings.Contains(flat, want) {
			t.Errorf("%q missing from expanded block after delta+message:\n%s", want, flat)
		}
	}
	// 参数必须是单个可解析 JSON 对象：重复拼接时解码失败会退回原文字段并带出花括号。
	if strings.Contains(flat, `{"path"`) {
		t.Errorf("tool args were concatenated instead of overwritten:\n%s", flat)
	}
}

func TestParamMappersPreserveEmptyVsNilSlices(t *testing.T) {
	ft := NewTui(&fakeView{})
	todo := ft.toolRender.mapper("todo_write")
	if todo == nil || todo.In == nil || len(todo.In) != 0 {
		t.Fatalf("todo_write In must remain non-nil empty slice, got %#v", todo)
	}
	if rows := ft.toolRender.argRows("todo_write", []byte(`{"todos":[]}`)); len(rows) != 0 {
		t.Fatalf("empty In whitelist must hide all arg rows, got %#v", rows)
	}
	grep := ft.toolRender.mapper("grep")
	if grep == nil || grep.Out != nil {
		t.Fatalf("grep Out must remain nil, got %#v", grep)
	}
	keys := ft.toolRender.orderedKeys("grep", map[string]any{"10": "a", "2": "b", "0": "c"}, false)
	if strings.Join(keys, ",") != "0,2,10" {
		t.Fatalf("nil Out must keep numeric fallback order, got %v", keys)
	}
}
