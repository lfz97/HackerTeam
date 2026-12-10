package taskrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/session/inmemory"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	taskruntask "trpc.group/trpc-go/trpc-agent-go/tool/taskrun"
)

type fakeController struct {
	mu      sync.Mutex
	runs    map[string]*taskrun.Run
	waitCh  map[string]chan struct{}
	waitErr error
}

func newFakeController() *fakeController {
	return &fakeController{
		runs:   make(map[string]*taskrun.Run),
		waitCh: make(map[string]chan struct{}),
	}
}

func (f *fakeController) addRun(r taskrun.Run) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := r
	f.runs[r.ID] = &cp
	if _, ok := f.waitCh[r.ID]; !ok {
		f.waitCh[r.ID] = make(chan struct{})
	}
}

func (f *fakeController) finishRun(id string, status taskrun.Status, summary string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.runs[id]
	if r == nil {
		return
	}
	now := time.Now()
	r.Status = status
	r.Summary = summary
	r.FinishedAt = &now
	r.UpdatedAt = now
	if ch := f.waitCh[id]; ch != nil {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

func (f *fakeController) Spawn(context.Context, taskrun.SpawnRequest) (taskrun.Run, error) {
	return taskrun.Run{}, errors.New("not implemented")
}

func (f *fakeController) List(_ context.Context, filter taskrun.ListFilter) ([]taskrun.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []taskrun.Run
	for _, r := range f.runs {
		if filter.OwnerUserID != "" && r.OwnerUserID != filter.OwnerUserID {
			continue
		}
		if filter.ParentSessionID != "" && r.ParentSessionID != filter.ParentSessionID {
			continue
		}
		out = append(out, *r)
	}
	return out, nil
}

func (f *fakeController) Get(_ context.Context, runID string) (*taskrun.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.runs[runID]
	if r == nil {
		return nil, taskrun.ErrRunNotFound
	}
	cp := *r
	return &cp, nil
}

func (f *fakeController) Cancel(_ context.Context, runID string) (*taskrun.Run, bool, error) {
	f.finishRun(runID, taskrun.StatusCanceled, "canceled")
	r, err := f.Get(context.Background(), runID)
	return r, err == nil, err
}

func (f *fakeController) Wait(ctx context.Context, runID string) (*taskrun.Run, error) {
	f.mu.Lock()
	r := f.runs[runID]
	ch := f.waitCh[runID]
	waitErr := f.waitErr
	f.mu.Unlock()
	if r == nil {
		return nil, taskrun.ErrRunNotFound
	}
	if r.Status.IsTerminal() {
		cp := *r
		return &cp, nil
	}
	if waitErr != nil {
		return nil, waitErr
	}
	select {
	case <-ch:
		return f.Get(ctx, runID)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func testInvocationContext(appName, userID, sessionID string) (context.Context, *agent.Invocation) {
	sess := session.NewSession(appName, userID, sessionID)
	inv := agent.NewInvocation(agent.WithInvocationSession(sess))
	inv.AgentName = appName
	return agent.NewInvocationContext(context.Background(), inv), inv
}

func findTool(t *testing.T, tools []tool.Tool, name string) tool.CallableTool {
	t.Helper()
	for _, tl := range tools {
		if tl.Declaration() != nil && tl.Declaration().Name == name {
			ct, ok := tl.(tool.CallableTool)
			if !ok {
				t.Fatalf("tool %s is not CallableTool", name)
			}
			return ct
		}
	}
	t.Fatalf("tool %s not found", name)
	return nil
}

func mustNewManager(t *testing.T, ctrl taskrun.Controller, agentName string, sess session.Service) *Manager {
	t.Helper()
	mgr, err := NewWithController(ctrl, agentName, sess)
	if err != nil {
		t.Fatalf("NewWithController: %v", err)
	}
	return mgr
}

type stubRawTool struct {
	decl *tool.Declaration
}

func (s stubRawTool) Declaration() *tool.Declaration { return s.decl }

func TestWrapToolsFailsFastOnMalformedOrNonCallableTarget(t *testing.T) {
	ctrl := newFakeController()
	for name, raw := range map[string][]tool.Tool{
		"nil element":                {nil},
		"nil declaration":            {stubRawTool{}},
		"unnamed declaration":        {stubRawTool{decl: &tool.Declaration{}}},
		"non-callable wait_task_run": {stubRawTool{decl: &tool.Declaration{Name: waitToolName}}},
		"non-callable transcript":    {stubRawTool{decl: &tool.Declaration{Name: transcriptToolName}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := WrapTools(raw, ctrl, nil); err == nil || got != nil {
				t.Fatalf("expected error, got tools=%v err=%v", got, err)
			}
		})
	}

	// 其他满足声明要求的非 CallableTool（如声明型或流式工具）应允许保留
	valid, err := WrapTools([]tool.Tool{stubRawTool{decl: &tool.Declaration{Name: "stream_other"}}}, ctrl, nil)
	if err != nil || len(valid) != 1 || valid[0].Declaration().Name != "stream_other" {
		t.Fatalf("unexpected passthrough result: tools=%v err=%v", valid, err)
	}
}

func TestWaitTaskRunTimeoutReturnsRunningStatusInsteadOfError(t *testing.T) {
	ctrl := newFakeController()
	now := time.Now().Add(-30 * time.Second)
	ctrl.addRun(taskrun.Run{
		ID:              "run-1",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
		StartedAt:       &now,
		Progress:        &taskrun.Progress{ToolCallCount: 7},
	})

	mgr := mustNewManager(t, ctrl, "Worker", nil)
	waitTool := findTool(t, mgr.Tools(), waitToolName)
	ctx, _ := testInvocationContext("app", "u1", "s1")

	res, err := waitTool.Call(ctx, []byte(`{"id":"run-1","timeout_seconds":1}`))
	if err != nil {
		t.Fatalf("timeout should return running status, got err=%v", err)
	}
	out, ok := res.(waitTimeoutResult)
	if !ok {
		t.Fatalf("unexpected result type %T", res)
	}
	if !out.TimedOut || out.Status != taskrun.StatusRunning {
		t.Fatalf("unexpected wait result: %+v", out)
	}
	if !strings.Contains(out.Note, "NOT a failure") || !strings.Contains(out.Note, "7 tool calls") {
		t.Fatalf("note missing guidance/progress: %q", out.Note)
	}
	// 确认透传了底层工具声明描述和元数据
	if !strings.Contains(waitTool.(tool.Tool).Declaration().Description, "instead of an error") {
		t.Fatalf("wait description not updated: %q", waitTool.(tool.Tool).Declaration().Description)
	}
	_ = tool.MetadataOf(waitTool.(tool.Tool))
}

func TestWaitTaskRunParentCancelStillErrors(t *testing.T) {
	ctrl := newFakeController()
	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:          "run-cancel",
		OwnerUserID: "u1",
		Status:      taskrun.StatusRunning,
		CreatedAt:   now,
	})

	mgr := mustNewManager(t, ctrl, "Worker", nil)
	waitTool := findTool(t, mgr.Tools(), waitToolName)
	baseCtx, _ := testInvocationContext("app", "u1", "s1")
	ctx, cancel := context.WithCancel(baseCtx)
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	_, err := waitTool.Call(ctx, []byte(`{"id":"run-cancel","timeout_seconds":10}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancel must propagate context.Canceled, got %v", err)
	}
}

func TestReadTaskRunTranscriptEnrichesArgsAndTruncatesOutputs(t *testing.T) {
	ctrl := newFakeController()
	sessSvc := inmemory.NewSessionService()
	defer sessSvc.Close()

	childKey := session.Key{AppName: "app", UserID: "u1", SessionID: "child-1"}
	childSess, err := sessSvc.CreateSession(context.Background(), childKey, nil)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ev0 := event.New("inv-child", "user", event.WithResponse(&model.Response{
		Object: model.ObjectTypeChatCompletion,
		Choices: []model.Choice{{
			Message: model.NewUserMessage("solve challenge"),
		}},
	}))
	ev1 := event.New("inv-child", "Worker", event.WithResponse(&model.Response{
		Object: model.ObjectTypeChatCompletion,
		Choices: []model.Choice{{
			Message: model.Message{
				Role:             model.RoleAssistant,
				ReasoningContent: strings.Repeat("思考过程", 120),
				ToolCalls: []model.ToolCall{{
					ID: "tc-1",
					Function: model.FunctionDefinitionParam{
						Name:      "command_run",
						Arguments: []byte(`{"process":"bash","args":["-c","ls -la /tmp/rmp"]}`),
					},
				}},
			},
		}},
	}))
	ev2 := event.New("inv-child", "Worker", event.WithResponse(&model.Response{
		Object: model.ObjectTypeToolResponse,
		Choices: []model.Choice{{
			Message: model.Message{
				Role:     model.RoleTool,
				ToolID:   "tc-1",
				ToolName: "command_run",
				Content:  strings.Repeat("x", 900),
			},
		}},
	}))
	for _, ev := range []*event.Event{ev0, ev1, ev2} {
		if err := sessSvc.AppendEvent(context.Background(), childSess, ev); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}
	}

	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:              "run-t",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		ParentAppName:   "app",
		AppName:         "app",
		ChildSessionID:  "child-1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
		Progress:        &taskrun.Progress{EventCount: 2, ToolCallCount: 1},
	})

	mgr := mustNewManager(t, ctrl, "Worker", sessSvc)
	trTool := findTool(t, mgr.Tools(), transcriptToolName)
	ctx, _ := testInvocationContext("app", "u1", "s1")

	res, err := trTool.Call(ctx, []byte(`{"id":"run-t","limit":10}`))
	if err != nil {
		t.Fatalf("transcript Call: %v", err)
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var got transcriptResult
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(got.Events) != 3 {
		t.Fatalf("events=%d, want 3", len(got.Events))
	}
	if len(got.Events[1].ToolCalls) != 1 || !strings.Contains(got.Events[1].ToolCalls[0].Arguments, "/tmp/rmp") {
		t.Fatalf("expected tool call arguments in transcript, got %+v", got.Events[1].ToolCalls)
	}
	if !strings.Contains(got.Events[1].Reasoning, " ... ") {
		t.Fatalf("expected head+tail truncated reasoning, got %q", got.Events[1].Reasoning)
	}
	if !strings.HasSuffix(got.Events[2].Content, "...(truncated)") {
		t.Fatalf("expected oversized tool output to be truncated, len=%d", len([]rune(got.Events[2].Content)))
	}
}

func TestAfterModelGuardAndBeforeModelWaitFlow(t *testing.T) {
	ctrl := newFakeController()
	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:              "run-active",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
		StartedAt:       &now,
	})

	mgr := mustNewManager(t, ctrl, "Worker", nil)
	ctx, inv := testInvocationContext("app", "u1", "s1")

	// 工具调用响应和增量块均不得被拦截
	for name, rsp := range map[string]*model.Response{
		"partial": {IsPartial: true, Done: false, Choices: []model.Choice{{Delta: model.Message{Content: "hi"}}}},
		"tool_call": {
			Done: true,
			Choices: []model.Choice{{
				Message: model.Message{
					Role:      model.RoleAssistant,
					ToolCalls: []model.ToolCall{{ID: "1", Function: model.FunctionDefinitionParam{Name: "get_task_run"}}},
				},
			}},
		},
	} {
		if res, blocked := mgr.AfterModelGuard(ctx, inv, &model.AfterModelArgs{Response: rsp}); blocked || res != nil {
			t.Fatalf("%s must not be blocked", name)
		}
	}

	// 早产终态回复必须被拦截为 Done=false
	finalRsp := &model.Response{
		Done:    true,
		Choices: []model.Choice{{Message: model.Message{Role: model.RoleAssistant, Content: "未能拿到 flag"}}},
	}
	res, blocked := mgr.AfterModelGuard(ctx, inv, &model.AfterModelArgs{Response: finalRsp})
	if !blocked || res == nil || res.CustomResponse == nil {
		t.Fatalf("expected active worker to block premature final response")
	}
	if res.CustomResponse.Done || len(res.CustomResponse.Choices) != 0 || res.CustomResponse.IsFinalResponse() {
		t.Fatalf("blocked response must keep loop alive: %+v", res.CustomResponse)
	}

	// 异步完成 Worker，验证 BeforeModelWait 阻塞等到其结束后才唤醒并刷新状态栏
	go func() {
		time.Sleep(40 * time.Millisecond)
		ctrl.finishRun("run-active", taskrun.StatusCompleted, "flag written to /tmp/rmp/WORKER_RESULT.md")
	}()

	waited, err := mgr.BeforeModelWait(ctx, inv)
	if err != nil || !waited {
		t.Fatalf("BeforeModelWait waited=%v err=%v, want true nil", waited, err)
	}

	var status string
	mgr.AppendFlightStatus(ctx, &status)
	if !strings.Contains(status, "finished=1") {
		t.Fatalf("flight status after wait must show finished=1, got %q", status)
	}

	req := &model.Request{Messages: []model.Message{model.NewUserMessage("solve"), model.NewSystemMessage(status)}}
	mgr.AppendPendingNudge(inv, req)
	last := req.Messages[len(req.Messages)-1]
	if last.Role != model.RoleUser || !strings.Contains(last.Content, "WORKER_RESULT.md") {
		t.Fatalf("expected completion nudge after status, got %+v", last)
	}

	// Worker 已完成后，新的终态回复必须正常放行
	if res2, blocked2 := mgr.AfterModelGuard(ctx, inv, &model.AfterModelArgs{Response: finalRsp}); blocked2 || res2 != nil {
		t.Fatalf("finished worker must not block final response, got blocked=%v", blocked2)
	}
}

func TestBeforeModelWaitPropagatesContextCancel(t *testing.T) {
	ctrl := newFakeController()
	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:              "run-slow",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
	})

	mgr := mustNewManager(t, ctrl, "Worker", nil)
	baseCtx, inv := testInvocationContext("app", "u1", "s1")
	finalRsp := &model.Response{Done: true, Choices: []model.Choice{{Message: model.Message{Role: model.RoleAssistant, Content: "stop"}}}}
	if _, blocked := mgr.AfterModelGuard(baseCtx, inv, &model.AfterModelArgs{Response: finalRsp}); !blocked {
		t.Fatal("expected guard to block")
	}

	ctx, cancel := context.WithCancel(baseCtx)
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	waited, err := mgr.BeforeModelWait(ctx, inv)
	if !waited || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got waited=%v err=%v", waited, err)
	}
}

func TestAfterModelGuardSafetyCapPreventsInfiniteSpin(t *testing.T) {
	ctrl := newFakeController()
	ctrl.waitErr = errors.New("controller error")
	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:              "run-broken",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
	})

	mgr := mustNewManager(t, ctrl, "Worker", nil)
	ctx, inv := testInvocationContext("app", "u1", "s1")
	finalRsp := &model.Response{Done: true, Choices: []model.Choice{{Message: model.Message{Role: model.RoleAssistant, Content: "stop"}}}}

	for i := range maxZeroProgressRetries {
		if _, blocked := mgr.AfterModelGuard(ctx, inv, &model.AfterModelArgs{Response: finalRsp}); !blocked {
			t.Fatalf("attempt %d should still block", i+1)
		}
		if _, err := mgr.BeforeModelWait(ctx, inv); err != nil {
			t.Fatalf("unexpected wait err: %v", err)
		}
	}
	if _, blocked := mgr.AfterModelGuard(ctx, inv, &model.AfterModelArgs{Response: finalRsp}); blocked {
		t.Fatalf("expected safety cap (%d) to fail-open on next attempt", maxZeroProgressRetries)
	}
	_ = fmt.Sprintf("unused-check")
}

// 确保 taskruntask 在包内被实际使用（供编译检查）
var _ = taskruntask.NewTools
