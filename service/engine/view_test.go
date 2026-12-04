package engine

// view.go 的引擎侧单元测试：steer 投递的目标 run、名额预算与失败退款。
// 不用真实 runner——这里验证的是"投递到哪个 requestID、投递失败如何反馈"。

import (
	"encoding/json"
	"errors"
	"testing"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestEnqueueViewImageTargetsCurrentRequest(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)
	e.setCurRequestID("req-1")

	msg := model.NewUserMessage(ViewMarkerPrefix + "1 image")
	msg.AddImageData([]byte("png"), "auto", "png")
	if err := e.enqueueViewImage(msg); err != nil {
		t.Fatalf("enqueueViewImage: %v", err)
	}
	ids, messages := fake.steerSnapshot()
	if len(ids) != 1 || ids[0] != "req-1" {
		t.Fatalf("request ids = %v, want [req-1]", ids)
	}
	if len(messages) != 1 || !IsViewMarker(messages[0].Content) {
		t.Fatalf("queued messages = %+v, want one view marker", messages)
	}
}

func TestEnqueueViewImageRequiresActiveRun(t *testing.T) {
	e := newDirectSubmitEngine(newFakeManagedRunner())
	if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err == nil {
		t.Fatal("enqueue without an active requestID must fail")
	}
	// runner 未就绪时同样要拒绝，而不是静默丢弃。
	e.setCurRequestID("req-1")
	e.AgentRunner_p = nil
	if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err == nil {
		t.Fatal("enqueue without a runner must fail")
	}
}

func TestEnqueueViewImageRefundsBudgetOnFailure(t *testing.T) {
	fake := newFakeManagedRunner()
	fake.steerErr = errors.New("runner: request id not running")
	e := newDirectSubmitEngine(fake)
	e.setCurRequestID("req-1")

	// 失败尝试不消耗名额：连续失败 maxViewDeliveries 次后，名额仍应全部可用。
	for i := 0; i < maxViewDeliveries; i++ {
		msg := model.NewUserMessage(ViewMarkerPrefix + "1 image")
		if err := e.enqueueViewImage(msg); err == nil {
			t.Fatalf("attempt %d must surface the runner error", i)
		}
	}
	fake.steerErr = nil
	if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err != nil {
		t.Fatalf("budget must be intact after failed attempts: %v", err)
	}
}

func TestViewSteerBudgetResetsPerRequest(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)
	e.setCurRequestID("req-1")

	for i := 0; i < maxViewDeliveries; i++ {
		if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err != nil {
			t.Fatalf("delivery %d: %v", i, err)
		}
	}
	// 到顶后同一 requestID 不再投递（防模型反复看图导致无限循环）。
	if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err == nil {
		t.Fatalf("delivery beyond max %d must be refused", maxViewDeliveries)
	}

	// 新一轮 turn 用新的 requestID，计数清零。
	e.setCurRequestID("req-2")
	if err := e.enqueueViewImage(model.NewUserMessage(ViewMarkerPrefix + "1 image")); err != nil {
		t.Fatalf("new request must start with a fresh budget: %v", err)
	}
	ids, _ := fake.steerSnapshot()
	if last := ids[len(ids)-1]; last != "req-2" {
		t.Fatalf("last request id = %q, want req-2", last)
	}
}

func viewMarkerMessage() model.Message {
	msg := model.NewUserMessage(ViewMarkerPrefix + "1 image")
	msg.AddImageData([]byte("secret-png-bytes"), "auto", "png")
	return msg
}

func TestEmitChoiceDropsViewMarkerMessage(t *testing.T) {
	// 引擎经 steer 队列插入的图片消息会以 user 事件回流：它不是用户说的话，
	// 整条不进消息日志（否则 TUI 会画出一个假 user 块；图片字节还会撑爆 records）。
	e := newDirectSubmitEngine(newFakeManagedRunner())
	e.AgentRunner_p.Stream = true
	e.config.replace(&config.Config{Model: config.Model{ShowReasoning: true}})

	e.emitChoice(model.Choice{Index: 0, Message: viewMarkerMessage()}, false)

	if records := e.Records(); len(records) != 0 {
		t.Fatalf("records = %v, want the view marker to be dropped", records)
	}
}

func TestReplayEventDropsViewMarkerMessage(t *testing.T) {
	// /resume 重放是同一条判定的第二处入口：重开含看图的会话不应凭空多出一条
	// 用户消息。
	e := newDirectSubmitEngine(newFakeManagedRunner())

	e.replayEvent(&event.Event{
		Author: "user",
		Response: &model.Response{Choices: []model.Choice{{
			Index:   0,
			Message: viewMarkerMessage(),
		}}},
	})
	if records := e.Records(); len(records) != 0 {
		t.Fatalf("replay records = %v, want the view marker to be dropped", records)
	}

	// 真正的用户输入照常回显（过滤不能把普通文本一起吞掉）。
	e.replayEvent(&event.Event{
		Author: "user",
		Response: &model.Response{Choices: []model.Choice{{
			Index:   0,
			Message: model.NewUserMessage("看一下这张图"),
		}}},
	})
	records := e.Records()
	if len(records) != 1 {
		t.Fatalf("records = %d, want the ordinary user message replayed", len(records))
	}
	var rec struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(records[0]), &rec); err != nil {
		t.Fatalf("record json: %v", err)
	}
	if rec.Type != RecUser || rec.Text != "看一下这张图" {
		t.Fatalf("record = %+v, want the user text replayed verbatim", rec)
	}
}

func TestIsHiddenUserRecordOnlyMatchesInjectedUserMessages(t *testing.T) {
	// 统一判定的边界：只有「user 角色 + view 标记正文」才隐藏；assistant、tool
	// 与普通用户文本一律放行，避免过滤条件漂移成"吞消息"。
	if !isHiddenUserRecord(viewMarkerMessage()) {
		t.Fatal("view marker user message must be hidden")
	}
	marker := model.NewUserMessage(ViewMarkerPrefix + "2 image")
	if !isHiddenUserRecord(marker) {
		t.Fatal("marker without image parts must still be hidden")
	}
	for _, msg := range []model.Message{
		model.NewUserMessage("普通用户输入"),
		model.NewUserMessage("look at " + ViewMarkerPrefix + "1 image"),
		{Role: model.RoleAssistant, Content: ViewMarkerPrefix + "1 image"},
		{Role: model.RoleTool, ToolID: "call-1", Content: ViewMarkerPrefix + "1 image"},
	} {
		if isHiddenUserRecord(msg) {
			t.Fatalf("message must not be hidden: role=%q content=%q", msg.Role, msg.Content)
		}
	}
}
