package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"HackerTeam/service/engine/config"
	engtaskrun "HackerTeam/service/engine/taskrun"
	"HackerTeam/service/engine/tools"
	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/session"
)

type stubTaskRunController struct {
	mu     sync.Mutex
	runs   map[string]*taskrun.Run
	waitCh map[string]chan struct{}
}

func newStubTaskRunController() *stubTaskRunController {
	return &stubTaskRunController{
		runs:   make(map[string]*taskrun.Run),
		waitCh: make(map[string]chan struct{}),
	}
}

func (s *stubTaskRunController) addRun(r taskrun.Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := r
	s.runs[r.ID] = &cp
	if _, ok := s.waitCh[r.ID]; !ok {
		s.waitCh[r.ID] = make(chan struct{})
	}
}

func (s *stubTaskRunController) finishRun(id string, status taskrun.Status, summary string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r == nil {
		return
	}
	now := time.Now()
	r.Status = status
	r.Summary = summary
	r.FinishedAt = &now
	r.UpdatedAt = now
	if ch := s.waitCh[id]; ch != nil {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

func (s *stubTaskRunController) Spawn(context.Context, taskrun.SpawnRequest) (taskrun.Run, error) {
	return taskrun.Run{}, errors.New("not implemented")
}

func (s *stubTaskRunController) List(_ context.Context, filter taskrun.ListFilter) ([]taskrun.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []taskrun.Run
	for _, r := range s.runs {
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

func (s *stubTaskRunController) Get(_ context.Context, runID string) (*taskrun.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[runID]
	if r == nil {
		return nil, taskrun.ErrRunNotFound
	}
	cp := *r
	return &cp, nil
}

func (s *stubTaskRunController) Cancel(_ context.Context, runID string) (*taskrun.Run, bool, error) {
	s.finishRun(runID, taskrun.StatusCanceled, "canceled")
	r, err := s.Get(context.Background(), runID)
	return r, err == nil, err
}

func (s *stubTaskRunController) Wait(ctx context.Context, runID string) (*taskrun.Run, error) {
	s.mu.Lock()
	r := s.runs[runID]
	ch := s.waitCh[runID]
	s.mu.Unlock()
	if r == nil {
		return nil, taskrun.ErrRunNotFound
	}
	if r.Status.IsTerminal() {
		cp := *r
		return &cp, nil
	}
	select {
	case <-ch:
		return s.Get(ctx, runID)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestModelCallbacksGuardWaitNudgeAndDeltaCleanup(t *testing.T) {
	e := GetEngineService("HackerTeam")
	e.config.replace(&config.Config{Model: config.Model{ShowReasoning: true}})
	ctrl := newStubTaskRunController()
	now := time.Now()
	ctrl.addRun(taskrun.Run{
		ID:              "run-worker-1",
		OwnerUserID:     "u1",
		ParentSessionID: "s1",
		AgentName:       "Worker",
		Status:          taskrun.StatusRunning,
		CreatedAt:       now,
		StartedAt:       &now,
	})
	tasks, err := engtaskrun.NewWithController(ctrl, string(workerName), nil)
	if err != nil {
		t.Fatalf("NewWithController: %v", err)
	}
	e.tasks = tasks

	// 预先写入一条已定稿消息与两条流式增量预览，模拟拦截早产回复时的尾增量回滚
	e.appendRecord(wireMsg(RecMessage, model.NewAssistantMessage("prior message")))
	e.appendRecord(wireMsg(RecDelta, model.Message{Role: model.RoleAssistant, Content: "partial "}))
	e.appendRecord(wireMsg(RecDelta, model.Message{Role: model.RoleAssistant, Content: "abandon"}))

	sess := session.NewSession("HackerTeam", "u1", "s1")
	inv := agent.NewInvocation(agent.WithInvocationSession(sess))
	ctx := agent.NewInvocationContext(context.Background(), inv)

	cbs := e.modelCallbacksForSpec(agentSpec{withFlight: true})
	afterRes, err := cbs.RunAfterModel(ctx, &model.AfterModelArgs{
		Response: &model.Response{
			Done: true,
			Choices: []model.Choice{{
				Message: model.NewAssistantMessage("giving up now"),
			}},
		},
	})
	if err != nil {
		t.Fatalf("RunAfterModel: %v", err)
	}
	if afterRes == nil || afterRes.CustomResponse == nil {
		t.Fatal("AfterModel must intercept premature final response while Worker is running")
	}
	if afterRes.CustomResponse.Done || len(afterRes.CustomResponse.Choices) != 0 {
		t.Fatalf("blocked response=%+v, want Done=false and empty Choices", afterRes.CustomResponse)
	}

	recs := e.Records()
	if len(recs) != 1 || !strings.Contains(recs[0], "prior message") {
		t.Fatalf("trailing deltas must be discarded cleanly, got records=%v", recs)
	}
	var n notice
	if err := json.Unmarshal([]byte(e.NoticeJSON()), &n); err != nil {
		t.Fatalf("unmarshal notice: %v", err)
	}
	if n.Kind != NoticeWarning || n.Text != taskRunWaitingNotice {
		t.Fatalf("notice=%+v, want warning %q", n, taskRunWaitingNotice)
	}

	go func() {
		time.Sleep(30 * time.Millisecond)
		ctrl.finishRun("run-worker-1", taskrun.StatusCompleted, "found flag{ok}")
	}()

	req := &model.Request{Messages: []model.Message{model.NewUserMessage("solve challenge")}}
	start := time.Now()
	if _, err := cbs.RunBeforeModel(ctx, &model.BeforeModelArgs{Request: req}); err != nil {
		t.Fatalf("RunBeforeModel: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("BeforeModel returned too early (%v), did not wait for Worker", elapsed)
	}

	if err := json.Unmarshal([]byte(e.NoticeJSON()), &n); err != nil {
		t.Fatalf("unmarshal cleared notice: %v", err)
	}
	if n.Kind != NoticeNone {
		t.Fatalf("waiting notice must clear after BeforeModelWait, got %+v", n)
	}

	if len(req.Messages) != 3 {
		t.Fatalf("request messages=%d, want 3 (user + status system + nudge)", len(req.Messages))
	}
	if req.Messages[1].Role != model.RoleSystem || !strings.Contains(req.Messages[1].Content, "finished=1") {
		t.Fatalf("status message=%+v, want refreshed [IN-FLIGHT] finished=1", req.Messages[1])
	}
	if req.Messages[2].Role != model.RoleUser || !strings.Contains(req.Messages[2].Content, "[TASKRUN]") || !strings.Contains(req.Messages[2].Content, "found flag{ok}") {
		t.Fatalf("nudge message=%+v, want [TASKRUN] completion summary", req.Messages[2])
	}
}

func TestTaskRunParamMapperCoversWrappedFields(t *testing.T) {
	mappers := tools.GetParamMapper()
	if mappers == nil {
		t.Fatal("GetParamMapper returned nil")
	}
	byName := make(map[string]*tools.ParamMapper, len(*mappers))
	for _, m := range *mappers {
		byName[m.Name] = m
	}

	waitMapper := byName["wait_task_run"]
	if waitMapper == nil {
		t.Fatal("wait_task_run param mapper missing")
	}
	outSet := strings.Join(waitMapper.Out, ",")
	for _, field := range []string{"elapsed", "note", "status", "summary"} {
		if !strings.Contains(outSet, field) {
			t.Errorf("wait_task_run Out missing %q: %v", field, waitMapper.Out)
		}
	}
	if byName["read_task_run_transcript"] == nil {
		t.Fatal("read_task_run_transcript param mapper missing")
	}
}

func TestOperatorPromptDisablesPreloadClaimAndGuidesWait(t *testing.T) {
	e := newAgentTopologyEngine()
	got := e.assemblePrompt("prompts/agents/operator.md")
	if strings.Contains(got, "preloaded at the start of each turn") {
		t.Fatal("operator.md must not claim memories are preloaded")
	}
	if !strings.Contains(got, "[IN-FLIGHT]") || !strings.Contains(got, "wait_task_run") {
		t.Fatal("operator.md must guide waiting on active [IN-FLIGHT] runs")
	}
}
