package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"trpc.group/trpc-go/trpc-agent-go/model"

	tools "HackerTeam/service/engine/tools"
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
	withMappers(t, map[string]*tools.ParamMapper{
		"write_file": {Name: "write_file", In: []string{"path"}, Out: []string{"wrote"}},
	})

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
